package portal

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/logsearch"
	"github.com/xinnj/k8s-access/internal/store"
)

// Log search source modes and auth types mirror the log_sources checks.
const (
	logSourceAccessAPIProxy = "api_proxy"
	logSourceAccessDirect   = "direct"

	logSourceAuthNone   = "none"
	logSourceAuthBasic  = "basic"
	logSourceAuthAPIKey = "api_key"
)

// logSearchesPerRun matches the tool's per-run cap (design D95).
const logSearchesPerRun = 6

// logSourceHTTPTimeout bounds one direct-mode HTTP exchange. The adapter applies a
// shorter per-search context; this is only a backstop above the VictoriaLogs 25 s
// budget (design D107).
const logSourceHTTPTimeout = 30 * time.Second

// LogBackendProvider builds a provisioner-authenticated kube-api client for a
// cluster and returns its base URL.
type LogBackendProvider interface {
	APIClientForCluster(ctx context.Context, cluster *store.Cluster) (*http.Client, string, error)
}

// logScopeFor returns the user's log-search namespaces on one cluster. Only the
// log-search and cluster-admin profiles count; a wildcard log-search grant or any
// cluster-admin grant means every collected namespace.
func (s *Server) logScopeFor(ctx context.Context, userID, clusterID uuid.UUID) ([]string, bool, error) {
	grants, err := s.db.ListUserClusterGrants(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	seen := make(map[string]bool)
	var namespaces []string
	for _, grant := range grants {
		if grant.ClusterID != clusterID {
			continue
		}
		switch grant.Profile {
		case store.ProfileClusterAdmin:
			return nil, true, nil
		case store.ProfileLogSearch:
			for _, namespace := range grant.Namespaces {
				namespace = strings.TrimSpace(namespace)
				if namespace == "*" {
					return nil, true, nil
				}
				if namespace == "" || seen[namespace] {
					continue
				}
				seen[namespace] = true
				namespaces = append(namespaces, namespace)
			}
		}
	}
	sort.Strings(namespaces)
	return namespaces, false, nil
}

// serviceProxyBase turns the administrator's in-cluster Service URL into the
// kube-apiserver service-proxy path. The portal never dials the Service itself.
func serviceProxyBase(apiBase, logSourceURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(logSourceURL))
	if err != nil {
		return "", fmt.Errorf("log source URL: %w", err)
	}
	if parsed.Scheme != "http" {
		return "", errors.New("log source URL must use http in api_proxy mode")
	}
	host := parsed.Hostname()
	parts := strings.Split(host, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] != "svc" {
		return "", errors.New("log source URL host must be <service>.<namespace>.svc")
	}
	port := parsed.Port()
	if port == "" {
		return "", errors.New("log source URL must include the Service port")
	}
	return strings.TrimRight(apiBase, "/") +
		"/api/v1/namespaces/" + url.PathEscape(parts[1]) +
		"/services/" + url.PathEscape(parts[0]) + ":" + url.PathEscape(port) +
		"/proxy", nil
}

// buildDirectClient builds the HTTP client for a directly reachable log store: the
// optional CA and the basic or API-key credential. The adapter owns the URL; this
// function only supplies the transport.
func buildDirectClient(source store.LogSource, secret string) (*http.Client, error) {
	defaultTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("default HTTP transport is not an *http.Transport")
	}
	base := defaultTransport.Clone()
	if source.CAPEM != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(source.CAPEM)) {
			return nil, errors.New("log source CA contains no certificates")
		}
		base.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	var transport http.RoundTripper = base
	switch source.AuthType {
	case "", logSourceAuthNone:
	case logSourceAuthBasic:
		transport = &basicAuthTransport{base: base, username: source.Username, password: secret}
	case logSourceAuthAPIKey:
		// Elasticsearch returns the encoded form of id:api_key. A value that still
		// contains a colon is the raw pair and is encoded here.
		key := secret
		if strings.Contains(key, ":") {
			key = base64.StdEncoding.EncodeToString([]byte(key))
		}
		transport = &apiKeyTransport{base: base, key: key}
	default:
		return nil, fmt.Errorf("unsupported log source auth type %q", source.AuthType)
	}
	return &http.Client{Timeout: logSourceHTTPTimeout, Transport: transport}, nil
}

type basicAuthTransport struct {
	base     http.RoundTripper
	username string
	password string
}

func (t *basicAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.SetBasicAuth(t.username, t.password)
	return t.base.RoundTrip(clone)
}

type apiKeyTransport struct {
	base http.RoundTripper
	key  string
}

func (t *apiKeyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "ApiKey "+t.key)
	return t.base.RoundTrip(clone)
}

// sourceFor builds the adapter for one stored log source. In api_proxy mode the
// request goes through the kube-apiserver with the provisioner credential, and the
// apiserver strips the Authorization header before reaching the store. Direct mode
// carries the store's own credential.
func (s *Server) sourceFor(ctx context.Context, cluster *store.Cluster, source store.LogSource) (logsearch.Source, error) {
	if s.logSourceFactory != nil {
		return s.logSourceFactory(ctx, cluster, source)
	}
	fields, err := logsearch.ParseFieldMapForKind(source.Kind, source.FieldMap)
	if err != nil {
		return nil, err
	}
	switch source.AccessMode {
	case logSourceAccessAPIProxy:
		if s.logBackends == nil {
			return nil, errors.New("kube-api transport is not configured for log search")
		}
		client, apiBase, err := s.logBackends.APIClientForCluster(ctx, cluster)
		if err != nil {
			return nil, err
		}
		base, err := serviceProxyBase(apiBase, source.URL)
		if err != nil {
			return nil, err
		}
		return newLogSourceAdapter(source.Kind, base, source.IndexPattern, fields, client)
	case logSourceAccessDirect:
		secret := ""
		if source.AuthType != "" && source.AuthType != logSourceAuthNone {
			if s.cipher == nil {
				return nil, errors.New("encryption is not configured")
			}
			decrypted, err := s.cipher.Decrypt(source.SecretEnc)
			if err != nil {
				return nil, fmt.Errorf("decrypt log source secret: %w", err)
			}
			secret = string(decrypted)
		}
		client, err := buildDirectClient(source, secret)
		if err != nil {
			return nil, err
		}
		return newLogSourceAdapter(source.Kind, source.URL, source.IndexPattern, fields, client)
	default:
		return nil, fmt.Errorf("unsupported log source access mode %q", source.AccessMode)
	}
}

// newLogSourceAdapter selects the log-store implementation for one source kind.
func newLogSourceAdapter(kind, baseURL, indexPattern string, fields logsearch.FieldMap, client *http.Client) (logsearch.Source, error) {
	switch kind {
	case "", logsearch.KindElasticsearch:
		return logsearch.NewElastic(logsearch.ElasticConfig{
			BaseURL: baseURL, IndexPattern: indexPattern, Fields: fields, Client: client,
		})
	case logsearch.KindVictoriaLogs:
		return logsearch.NewVictoriaLogs(logsearch.VictoriaLogsConfig{
			BaseURL: baseURL, Fields: fields, Client: client,
		})
	default:
		return nil, fmt.Errorf("unsupported log source kind %q", kind)
	}
}

// logToolFor prepares the search_logs tool for one chat run. A missing or disabled
// source, or a user without a log-search grant, simply means no tool.
func (s *Server) logToolFor(ctx context.Context, user *store.User, conversation *store.Conversation, userTimeZone string) (*assistant.LogTool, error) {
	source, err := s.db.GetLogSource(ctx, conversation.ClusterID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if !source.Enabled {
		return nil, nil
	}
	namespaces, all, err := s.logScopeFor(ctx, user.ID, conversation.ClusterID)
	if err != nil {
		return nil, err
	}
	if !all && len(namespaces) == 0 {
		return nil, nil
	}
	cluster, err := s.db.GetCluster(ctx, conversation.ClusterID)
	if err != nil {
		return nil, err
	}
	searcher, err := s.sourceFor(ctx, cluster, *source)
	if err != nil {
		s.logger.Warn("log search source unavailable", "cluster", cluster.Name, "error", err)
		return nil, err
	}
	timeZone := strings.TrimSpace(userTimeZone)
	if timeZone == "" {
		timeZone = "UTC"
	}
	return &assistant.LogTool{
		Searcher: searcher,
		Sink: &logSearchSink{
			s: s, conversationID: conversation.ID, clusterID: conversation.ClusterID,
			clusterName: conversation.ClusterName, sourceKind: source.Kind,
		},
		AllowedNamespaces: namespaces,
		AllNamespaces:     all,
		Now:               s.now(),
		UserTimeZone:      timeZone,
		MaxSearches:       logSearchesPerRun,
	}, nil
}

// logSearchSink stores a search card before it runs and finishes it afterwards,
// auditing metadata only. Log lines never reach the audit log.
type logSearchSink struct {
	s              *Server
	conversationID uuid.UUID
	clusterID      uuid.UUID
	clusterName    string
	sourceKind     string

	mu      sync.Mutex
	started map[string]time.Time
}

func (sink *logSearchSink) Record(ctx context.Context, call provider.Block, q logsearch.Query, summary string) (string, error) {
	query, err := json.Marshal(q)
	if err != nil {
		return "", err
	}
	search, err := sink.s.db.CreateLogSearch(ctx, store.NewLogSearch{
		ConversationID: sink.conversationID,
		ToolCallID:     call.ToolCallID,
		Query:          query,
		Summary:        summary,
		Mode:           string(q.Mode),
	})
	if err != nil {
		return "", err
	}
	id := search.ID.String()
	sink.mu.Lock()
	if sink.started == nil {
		sink.started = make(map[string]time.Time)
	}
	sink.started[id] = sink.s.now()
	sink.mu.Unlock()
	return id, nil
}

func (sink *logSearchSink) Finish(ctx context.Context, id, status string, q logsearch.Query, result logsearch.Result, output, reason string) error {
	searchID, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	sink.mu.Lock()
	started, ok := sink.started[id]
	delete(sink.started, id)
	sink.mu.Unlock()
	finished := sink.s.now()
	duration := int64(0)
	if ok {
		duration = finished.Sub(started).Milliseconds()
	}

	// The reason is the adapter's already-sanitized error (no URL, credentials or
	// response body). Log it with the cluster, status and duration so an operator can
	// diagnose a failed search; it stays out of the stored row, the audit detail, the
	// event and the tool result (design §7.3, §12).
	if reason != "" {
		sink.s.logger.Warn("log search did not finish",
			slog.String("search_id", id),
			slog.String("cluster_id", sink.clusterID.String()),
			slog.String("cluster", sink.clusterName),
			slog.String("kind", sink.sourceKind),
			slog.String("status", status),
			slog.Int64("duration_ms", duration),
			slog.String("error", reason),
		)
	}

	total := result.Total
	returned := len(result.Hits)
	if q.Mode == logsearch.ModeCount {
		returned = len(result.Buckets)
	}
	truncated := result.Truncated
	outputBytes := int64(len(output))
	// The run may have been cancelled; the bookkeeping must still be recorded.
	persistCtx := context.WithoutCancel(ctx)
	if err := sink.s.db.FinishLogSearch(persistCtx, searchID, store.LogSearchUpdate{
		Status: status, TotalHits: &total, ReturnedHits: &returned,
		Truncated: &truncated, Output: &output, OutputBytes: &outputBytes,
		FinishedAt: &finished,
	}); err != nil {
		return err
	}
	sink.s.audit(persistCtx, "assistant.log_search", "assistant_log_search", id, map[string]any{
		"cluster":       sink.clusterName,
		"kind":          sink.sourceKind,
		"mode":          string(q.Mode),
		"namespaces":    q.Namespaces,
		"app":           q.App,
		"level":         q.Level,
		"text_length":   utf8.RuneCountInString(q.Text),
		"phrase_length": utf8.RuneCountInString(q.Phrase),
		"start":         q.Start.UTC().Format(time.RFC3339),
		"end":           q.End.UTC().Format(time.RFC3339),
		"total_hits":    total,
		"returned_hits": returned,
		"output_bytes":  outputBytes,
		"status":        status,
		"duration_ms":   duration,
	})
	return nil
}
