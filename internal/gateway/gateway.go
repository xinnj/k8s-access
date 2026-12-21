// Package gateway authenticates platform tokens, impersonates local groups and
// proxies Kubernetes API traffic to the backend cluster.
package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/transport"
)

const (
	defaultBasePath = "/k8s-access"
	defaultCacheMax = 4096
	touchInterval   = time.Minute
)

var (
	ErrUnauthorized       = errors.New("unauthorized")
	ErrClusterNotFound    = errors.New("cluster not found")
	ErrClusterDisabled    = errors.New("cluster is disabled")
	ErrClusterUnavailable = errors.New("cluster is unavailable")
)

// Config is the gateway runtime configuration.
type Config struct {
	BasePath string
	// LocalTokenFile is the projected impersonator ServiceAccount token of the
	// host cluster. When empty the local cluster is unavailable.
	LocalTokenFile string
}

// Metrics are process-local counters with no user or token labels.
type Metrics struct {
	Requests      atomic.Int64
	Unauthorized  atomic.Int64
	BackendErrors atomic.Int64
}

// Server is the gateway HTTP application.
type Server struct {
	db        *store.DB
	cipher    *secret.Cipher
	endpoints transport.EndpointProvider
	cfg       Config
	logger    *slog.Logger

	cache   *authCache
	metrics Metrics
	appName string

	touchMu  sync.Mutex
	lastUsed map[uuid.UUID]time.Time

	now func() time.Time
}

// New constructs the gateway.
func New(db *store.DB, cipher *secret.Cipher, endpoints transport.EndpointProvider, cfg Config, logger *slog.Logger) *Server {
	basePath := strings.TrimRight(strings.TrimSpace(cfg.BasePath), "/")
	if basePath == "" {
		basePath = defaultBasePath
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		db:        db,
		cipher:    cipher,
		endpoints: endpoints,
		cfg:       Config{BasePath: basePath, LocalTokenFile: strings.TrimSpace(cfg.LocalTokenFile)},
		logger:    logger,
		cache:     newAuthCache(defaultCacheMax),
		appName:   "k8s-access-gateway-" + uuid.NewString(),
		lastUsed:  make(map[uuid.UUID]time.Time),
		now:       time.Now,
	}
}

// Handler returns the gateway handler.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serveHTTP)
}

// Metrics returns the counters.
func (s *Server) Metrics() *Metrics { return &s.metrics }

// ApplicationName identifies this gateway's listener in pg_stat_activity.
func (s *Server) ApplicationName() string { return s.appName }

// CacheDisabled reports whether the cache is bypassed.
func (s *Server) CacheDisabled() bool { return s.cache.disabled() }

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.metrics.Requests.Add(1)

	prefix := s.cfg.BasePath + "/c/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	clusterName, target, _ := strings.Cut(rest, "/")
	clusterName = strings.ToLower(strings.TrimSpace(clusterName))
	if clusterName == "" {
		http.NotFound(w, r)
		return
	}
	targetPath := "/" + target

	token, ok := bearerToken(r)
	if !ok {
		s.metrics.Unauthorized.Add(1)
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	tokenState, err := s.loadToken(r.Context(), token)
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			s.metrics.Unauthorized.Add(1)
			// A rejected token is the hardest live failure to diagnose: kubectl reports only
			// "the server has asked for the client to provide credentials", and the reason
			// has to be recovered from the gateway. The reason carries no token material.
			s.logger.Warn("gateway rejected token", "cluster", clusterName, "path", targetPath, "reason", err.Error())
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "invalid or expired token", http.StatusUnauthorized)
			return
		}
		s.logger.Error("token lookup failed", "error", err)
		http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
		return
	}
	s.touchToken(tokenState.config.ID)

	clusterState, err := s.loadCluster(r.Context(), clusterName)
	if err != nil {
		switch {
		case errors.Is(err, ErrClusterNotFound):
			http.NotFound(w, r)
		case errors.Is(err, ErrClusterDisabled), errors.Is(err, ErrClusterUnavailable):
			http.Error(w, "cluster is unavailable", http.StatusServiceUnavailable)
		default:
			s.logger.Error("cluster lookup failed", "cluster", clusterName, "error", err)
			http.Error(w, "cluster is unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	if tokenState.config.ClusterID != clusterState.id {
		http.Error(w, "token is not valid for this cluster", http.StatusForbidden)
		return
	}

	groups := intersectGroups(tokenState.groups, clusterState.grants)
	backendToken := clusterState.token
	if clusterState.local {
		raw, err := os.ReadFile(s.cfg.LocalTokenFile)
		if err != nil {
			s.logger.Warn("local cluster token read failed", "error", err)
			http.Error(w, "cluster is unavailable", http.StatusServiceUnavailable)
			return
		}
		backendToken = strings.TrimSpace(string(raw))
	}
	proxy := &httputil.ReverseProxy{
		Transport:     clusterState.transport,
		FlushInterval: -1,
		Director: func(request *http.Request) {
			request.URL.Scheme = "https"
			request.URL.Host = clusterState.host
			request.URL.Path = targetPath
			request.URL.RawPath = ""
			request.URL.RawQuery = r.URL.RawQuery
			request.Host = clusterState.host

			stripImpersonationHeaders(request.Header)
			request.Header.Del("Authorization")
			request.Header.Set("Authorization", "Bearer "+backendToken)
			request.Header.Set("Impersonate-User", tokenState.user.Email)
			for _, group := range groups {
				request.Header.Add("Impersonate-Group", "k8s-access:"+group)
			}
		},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			s.metrics.BackendErrors.Add(1)
			s.logger.Warn("backend proxy failed", "cluster", clusterName, "method", request.Method, "path", targetPath, "error", err)
			http.Error(writer, "backend unavailable", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}

func bearerToken(r *http.Request) (string, bool) {
	header := r.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

func stripImpersonationHeaders(header http.Header) {
	for name := range header {
		if strings.HasPrefix(strings.ToLower(name), "impersonate-") {
			header.Del(name)
		}
	}
}

func intersectGroups(userGroups []string, grants map[string]struct{}) []string {
	matched := make([]string, 0, len(userGroups))
	for _, group := range userGroups {
		if _, ok := grants[group]; ok {
			matched = append(matched, group)
		}
	}
	sort.Strings(matched)
	return matched
}

func (s *Server) touchToken(id uuid.UUID) {
	now := s.now()
	s.touchMu.Lock()
	last, ok := s.lastUsed[id]
	if ok && now.Sub(last) < touchInterval {
		s.touchMu.Unlock()
		return
	}
	if len(s.lastUsed) > defaultCacheMax {
		s.lastUsed = make(map[uuid.UUID]time.Time)
	}
	s.lastUsed[id] = now
	s.touchMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.db.TouchKubeconfig(ctx, id, now); err != nil {
			s.logger.Warn("touch token failed", "token_id", id, "error", err)
		}
	}()
}

// Run keeps the cache synchronized with Postgres. Listener failures disable the
// cache and force per-request reads until a reconnect completes.
func (s *Server) Run(ctx context.Context) error {
	for {
		err := s.listenOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		s.cache.setDisabled(true)
		s.logger.Warn("gateway listener disconnected", "error", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

func (s *Server) listenOnce(ctx context.Context) error {
	conn, err := s.db.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	var schema string
	if err := conn.QueryRow(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "LISTEN k8s_access_changes"); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "SELECT set_config('application_name', $1, false)", s.appName); err != nil {
		return err
	}
	s.cache.clear()
	s.cache.setDisabled(false)

	for {
		notification, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if strings.HasPrefix(notification.Payload, schema+":") {
			s.cache.clear()
		}
	}
}

type tokenState struct {
	config *store.Kubeconfig
	user   *store.User
	groups []string
}

type clusterState struct {
	id        uuid.UUID
	name      string
	host      string
	token     string
	local     bool
	grants    map[string]struct{}
	transport *http.Transport
}

func (s *Server) loadToken(ctx context.Context, plaintext string) (*tokenState, error) {
	hash := auth.HashToken(plaintext)
	if cached, ok := s.cache.getToken(hash); ok {
		if err := validateTokenState(cached, s.now()); err != nil {
			return nil, err
		}
		return cached, nil
	}

	config, err := s.db.GetKubeconfigByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: token is not in the database", ErrUnauthorized)
		}
		return nil, err
	}
	if config.ExpiresAt != nil && !config.ExpiresAt.After(s.now()) {
		return nil, fmt.Errorf("%w: token expired at %s", ErrUnauthorized, config.ExpiresAt.Format(time.RFC3339))
	}
	user, err := s.db.GetUserByID(ctx, config.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: the token's user no longer exists", ErrUnauthorized)
		}
		return nil, err
	}
	if !user.Enabled {
		return nil, fmt.Errorf("%w: the token's user is disabled", ErrUnauthorized)
	}
	groups, err := s.db.ListUserGroups(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	state := &tokenState{config: config, user: user, groups: groups}
	s.cache.putToken(hash, state)
	return state, nil
}

func validateTokenState(state *tokenState, now time.Time) error {
	if state.config.ExpiresAt != nil && !state.config.ExpiresAt.After(now) {
		return fmt.Errorf("%w: cached token expired at %s", ErrUnauthorized, state.config.ExpiresAt.Format(time.RFC3339))
	}
	if !state.user.Enabled {
		return fmt.Errorf("%w: cached token's user is disabled", ErrUnauthorized)
	}
	return nil
}

func (s *Server) loadCluster(ctx context.Context, name string) (*clusterState, error) {
	if cached, ok := s.cache.getCluster(name); ok {
		return cached, nil
	}
	if s.cipher == nil {
		return nil, ErrClusterUnavailable
	}
	if s.endpoints == nil {
		return nil, ErrClusterUnavailable
	}

	cluster, err := s.db.GetClusterByName(ctx, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrClusterNotFound
		}
		return nil, err
	}
	if cluster.Disabled {
		return nil, ErrClusterDisabled
	}
	if cluster.ValidationState != store.ValidationReady {
		return nil, ErrClusterUnavailable
	}

	var backendToken, backendCA []byte
	if cluster.AccessMode == store.AccessModeLocal {
		// The local cluster uses the chart's projected ServiceAccount token; no
		// credential is stored in the database. The token file is read per
		// request (see serveHTTP) so kubelet rotation takes effect.
		if s.cfg.LocalTokenFile == "" {
			return nil, ErrClusterUnavailable
		}
	} else {
		creds, err := s.db.GetImpersonatorCreds(ctx, cluster.ID)
		if err != nil {
			return nil, ErrClusterUnavailable
		}
		backendToken, err = s.cipher.Decrypt(creds.TokenEnc)
		if err != nil {
			return nil, ErrClusterUnavailable
		}
		backendCA, err = s.cipher.Decrypt(creds.CAEnc)
		if err != nil {
			return nil, ErrClusterUnavailable
		}
	}
	endpoint, ok := s.endpoints.Endpoint(cluster.ID)
	if !ok {
		return nil, ErrClusterUnavailable
	}
	parsed, err := url.Parse(endpoint.URL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, ErrClusterUnavailable
	}

	tlsConfig := endpoint.TLSConfig
	if tlsConfig == nil {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(backendCA) {
			return nil, ErrClusterUnavailable
		}
		serverName := "kubernetes.default.svc"
		if cluster.TLSServerName != nil && strings.TrimSpace(*cluster.TLSServerName) != "" {
			serverName = strings.TrimSpace(*cluster.TLSServerName)
		}
		tlsConfig = &tls.Config{RootCAs: pool, ServerName: serverName, MinVersion: tls.VersionTLS12}
	} else {
		tlsConfig = tlsConfig.Clone()
	}
	tlsConfig.NextProtos = []string{"http/1.1"}

	grants, err := s.db.ListClusterGrants(ctx, cluster.ID)
	if err != nil {
		return nil, err
	}
	grantSet := make(map[string]struct{}, len(grants))
	for _, grant := range grants {
		grantSet[grant.GroupName] = struct{}{}
	}
	state := &clusterState{
		id:     cluster.ID,
		name:   cluster.Name,
		host:   parsed.Host,
		token:  string(backendToken),
		local:  cluster.AccessMode == store.AccessModeLocal,
		grants: grantSet,
		transport: &http.Transport{
			TLSClientConfig:       tlsConfig,
			ForceAttemptHTTP2:     false,
			TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
		},
	}
	s.cache.putCluster(name, state)
	return state, nil
}

type authCache struct {
	mu           sync.RWMutex
	disabledFlag bool
	tokens       map[string]*tokenState
	clusters     map[string]*clusterState
	max          int
}

func newAuthCache(max int) *authCache {
	return &authCache{
		tokens:   make(map[string]*tokenState),
		clusters: make(map[string]*clusterState),
		max:      max,
	}
}

func (c *authCache) disabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.disabledFlag
}

func (c *authCache) getToken(hash string) (*tokenState, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.disabledFlag {
		return nil, false
	}
	state, ok := c.tokens[hash]
	return state, ok
}

func (c *authCache) putToken(hash string, state *tokenState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disabledFlag {
		return
	}
	if len(c.tokens) >= c.max {
		c.tokens = make(map[string]*tokenState)
	}
	c.tokens[hash] = state
}

func (c *authCache) getCluster(name string) (*clusterState, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.disabledFlag {
		return nil, false
	}
	state, ok := c.clusters[name]
	return state, ok
}

func (c *authCache) putCluster(name string, state *clusterState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disabledFlag {
		return
	}
	if len(c.clusters) >= c.max {
		c.clusters = make(map[string]*clusterState)
	}
	c.clusters[name] = state
}

func (c *authCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tokens = make(map[string]*tokenState)
	c.clusters = make(map[string]*clusterState)
}

func (c *authCache) setDisabled(disabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.disabledFlag = disabled
	if disabled {
		c.tokens = make(map[string]*tokenState)
		c.clusters = make(map[string]*clusterState)
	}
}

func (s *Server) String() string {
	return fmt.Sprintf("gateway(%s)", s.cfg.BasePath)
}
