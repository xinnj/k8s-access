package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/logsearch"
	"github.com/xinnj/k8s-access/internal/store"
)

// logSourceDefaultIndexPattern is used when the administrator leaves the index
// pattern blank, matching the log_sources column default.
const logSourceDefaultIndexPattern = "logstash-*"

// logSourceIndexPattern matches the adapter's accepted pattern syntax.
var logSourceIndexPattern = regexp.MustCompile(`^[A-Za-z0-9_.*,@-]+$`)

// logSourceRequest is the admin write body. The secret is write-only: it never
// appears in a response.
type logSourceRequest struct {
	Kind         string          `json:"kind"`
	AccessMode   string          `json:"access_mode"`
	URL          string          `json:"url"`
	IndexPattern string          `json:"index_pattern"`
	AuthType     string          `json:"auth_type"`
	Username     string          `json:"username"`
	Secret       string          `json:"secret"`
	ClearSecret  bool            `json:"clear_secret"`
	CAPEM        string          `json:"ca_pem"`
	FieldMap     json.RawMessage `json:"field_map"`
	Enabled      bool            `json:"enabled"`
}

// logSourceResponse is the admin view of a stored source. It carries has_secret
// and a masked hint instead of the secret itself.
type logSourceResponse struct {
	Kind              string          `json:"kind"`
	AccessMode        string          `json:"access_mode"`
	URL               string          `json:"url"`
	IndexPattern      string          `json:"index_pattern"`
	AuthType          string          `json:"auth_type"`
	Username          string          `json:"username"`
	CAPEM             string          `json:"ca_pem,omitempty"`
	FieldMap          json.RawMessage `json:"field_map"`
	Enabled           bool            `json:"enabled"`
	HasSecret         bool            `json:"has_secret"`
	SecretHint        string          `json:"secret_hint,omitempty"`
	Configured        bool            `json:"configured"`
	UpdatedAt         *time.Time      `json:"updated_at,omitempty"`
	LogReaderManifest string          `json:"log_reader_manifest,omitempty"`
}

// logSourceSecretHint masks a stored secret. An API key keeps its last four
// characters, as the design describes; any other credential shows no characters.
func logSourceSecretHint(authType, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return ""
	}
	if authType == logSourceAuthAPIKey && len(secret) >= 4 {
		return "***" + secret[len(secret)-4:]
	}
	return "***"
}

// normalizeLogSourceRequest applies the defaults and validation shared by the
// save and test endpoints. Returned errors are administrator-facing text.
func normalizeLogSourceRequest(request logSourceRequest) (logSourceRequest, error) {
	request.Kind = strings.TrimSpace(request.Kind)
	if request.Kind == "" {
		request.Kind = logsearch.KindElasticsearch
	}
	switch request.Kind {
	case logsearch.KindElasticsearch, logsearch.KindVictoriaLogs:
	default:
		return request, errors.New("kind must be elasticsearch or victorialogs")
	}

	request.AccessMode = strings.TrimSpace(request.AccessMode)
	if request.AccessMode == "" {
		request.AccessMode = logSourceAccessAPIProxy
	}
	request.AuthType = strings.TrimSpace(request.AuthType)
	if request.AuthType == "" {
		request.AuthType = logSourceAuthNone
	}
	request.URL = strings.TrimSpace(request.URL)
	request.Username = strings.TrimSpace(request.Username)

	request.IndexPattern = strings.TrimSpace(request.IndexPattern)
	if request.Kind == logsearch.KindVictoriaLogs {
		// VictoriaLogs has no index pattern concept; ignore any stored value.
		request.IndexPattern = ""
	} else {
		if request.IndexPattern == "" {
			request.IndexPattern = logSourceDefaultIndexPattern
		}
		if !logSourceIndexPattern.MatchString(request.IndexPattern) {
			return request, errors.New("index_pattern must match " + logSourceIndexPattern.String())
		}
	}
	if _, err := logsearch.ParseFieldMapForKind(request.Kind, request.FieldMap); err != nil {
		return request, err
	}

	switch request.AccessMode {
	case logSourceAccessAPIProxy:
		if request.AuthType != logSourceAuthNone {
			return request, errors.New("api_proxy log sources must use auth_type none")
		}
		if request.Username != "" || strings.TrimSpace(request.Secret) != "" {
			return request, errors.New("api_proxy log sources cannot carry credentials")
		}
		normalized, err := normalizeProxyLogSourceURL(request.URL)
		if err != nil {
			return request, err
		}
		request.URL = normalized
		request.Username = ""
		request.Secret = ""
		request.ClearSecret = false
	case logSourceAccessDirect:
		switch request.AuthType {
		case logSourceAuthNone, logSourceAuthBasic, logSourceAuthAPIKey:
		default:
			return request, errors.New("auth_type must be none, basic or api_key")
		}
		if request.AuthType == logSourceAuthBasic && request.Username == "" {
			return request, errors.New("basic auth requires a username")
		}
		if request.AuthType != logSourceAuthBasic {
			request.Username = ""
		}
		normalized, err := normalizeDirectLogSourceURL(request.URL, request.AuthType)
		if err != nil {
			return request, err
		}
		request.URL = normalized
	default:
		return request, errors.New("access_mode must be api_proxy or direct")
	}
	return request, nil
}

// normalizeProxyLogSourceURL requires the in-cluster Service reference the
// kube-apiserver proxy needs: http://<service>.<namespace>.svc:<port>, with no
// path, query, fragment or userinfo.
func normalizeProxyLogSourceURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	// url.Parse drops a bare trailing "#", so the empty Fragment below would miss it.
	if strings.HasSuffix(raw, "#") {
		return "", errors.New("api_proxy url must not include a path, query, fragment or userinfo")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" {
		return "", errors.New("api_proxy url must be http://<service>.<namespace>.svc:<port>")
	}
	if parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", errors.New("api_proxy url must not include a path, query, fragment or userinfo")
	}
	parts := strings.Split(parsed.Hostname(), ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] != "svc" {
		return "", errors.New("api_proxy url host must be <service>.<namespace>.svc")
	}
	if parsed.Port() == "" {
		return "", errors.New("api_proxy url must include the Service port")
	}
	return raw, nil
}

// normalizeDirectLogSourceURL accepts an http(s) URL the portal can reach. A
// credential must not cross plaintext, so basic and api_key require https.
func normalizeDirectLogSourceURL(raw, authType string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	// url.Parse drops a bare trailing "#", so the empty Fragment below would miss it.
	if strings.HasSuffix(raw, "#") {
		return "", errors.New("direct url must not include userinfo, a path, query or fragment")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("direct url must be an http or https URL with a host")
	}
	if parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", errors.New("direct url must not include userinfo, a path, query or fragment")
	}
	if authType != logSourceAuthNone && parsed.Scheme != "https" {
		return "", errors.New("basic or api_key auth requires an https URL")
	}
	return raw, nil
}

// encryptedLogSourceSecret resolves the stored ciphertext for a save. A non-empty
// secret is encrypted; a blank one keeps the stored value. A basic or API-key
// source cannot have its secret cleared: the auth type requires a credential.
func (s *Server) encryptedLogSourceSecret(request logSourceRequest, existing *store.LogSource) (string, error) {
	if request.AuthType != logSourceAuthBasic && request.AuthType != logSourceAuthAPIKey {
		return "", nil
	}
	if request.ClearSecret {
		return "", errors.New("clear_secret is not allowed with basic or api_key auth; supply a new secret or switch auth_type to none")
	}
	secret := strings.TrimSpace(request.Secret)
	switch {
	case secret != "":
		if s.cipher == nil {
			return "", errors.New("encryption is not configured")
		}
		encrypted, err := s.cipher.Encrypt([]byte(secret))
		if err != nil {
			return "", errors.New("could not encrypt the secret")
		}
		return encrypted, nil
	case existing != nil && existing.SecretEnc != "":
		return existing.SecretEnc, nil
	default:
		return "", errors.New("secret is required for basic or api_key auth")
	}
}

// clusterForLogSource resolves the cluster in the route and writes 404 when it
// does not exist, so a missing cluster is never confused with a missing source.
func (s *Server) clusterForLogSource(w http.ResponseWriter, r *http.Request) (*store.Cluster, bool) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return nil, false
	}
	cluster, err := s.db.GetCluster(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return nil, false
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return nil, false
	}
	return cluster, true
}

func (s *Server) logSourceToResponse(cluster *store.Cluster, source *store.LogSource) logSourceResponse {
	response := logSourceResponse{
		Kind:         source.Kind,
		AccessMode:   source.AccessMode,
		URL:          source.URL,
		IndexPattern: source.IndexPattern,
		AuthType:     source.AuthType,
		Username:     source.Username,
		CAPEM:        source.CAPEM,
		FieldMap:     source.FieldMap,
		Enabled:      source.Enabled,
		HasSecret:    source.SecretEnc != "",
		Configured:   true,
		UpdatedAt:    &source.UpdatedAt,
	}
	if len(response.FieldMap) == 0 {
		response.FieldMap = json.RawMessage(`{}`)
	}
	if response.HasSecret && s.cipher != nil {
		if secret, err := s.cipher.Decrypt(source.SecretEnc); err == nil {
			response.SecretHint = logSourceSecretHint(source.AuthType, string(secret))
		}
	}
	if source.AccessMode == logSourceAccessAPIProxy {
		manifest, err := logReaderManifestFor(source.URL, s.logReaderIdentity(cluster))
		if err != nil {
			s.logger.Warn("could not build the log-reader manifest", "cluster", source.ClusterID, "error", err)
		} else {
			response.LogReaderManifest = manifest
		}
	}
	return response
}

// logReaderIdentity returns the subject, role name and labels the generated
// log-reader manifest uses for a cluster. Local clusters use the chart-managed
// provisioner ServiceAccount, the prefixed role name and the local labels, so the
// manifest never collides with another k8s-access platform on the host cluster.
func (s *Server) logReaderIdentity(cluster *store.Cluster) logReaderIdentity {
	if cluster.AccessMode == store.AccessModeLocal {
		return logReaderIdentity{
			roleName:    s.cfg.LocalClusterLogReaderRole,
			saName:      s.cfg.LocalClusterProvisionerSA,
			saNamespace: s.cfg.LocalClusterSANamespace,
			labels: map[string]string{
				"app.kubernetes.io/managed-by": bootstrap.LocalManagedBy,
				bootstrap.LocalOwnerLabel:      s.cfg.LocalClusterOwner,
				bootstrap.LocalNamespaceLabel:  s.cfg.LocalClusterSANamespace,
			},
		}
	}
	return logReaderIdentity{
		roleName:    bootstrap.LogReaderRole,
		saName:      bootstrap.ProvisionerServiceAccount,
		saNamespace: bootstrap.Namespace,
		labels:      map[string]string{"app.kubernetes.io/managed-by": "k8s-access"},
	}
}

type logReaderIdentity struct {
	roleName    string
	saName      string
	saNamespace string
	labels      map[string]string
}

func (s *Server) handleGetLogSource(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.clusterForLogSource(w, r)
	if !ok {
		return
	}
	source, err := s.db.GetLogSource(r.Context(), cluster.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// A new source starts enabled, matching the log_sources column default.
			writeJSON(w, http.StatusOK, logSourceResponse{Configured: false, Enabled: true})
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load log source")
		return
	}
	writeJSON(w, http.StatusOK, s.logSourceToResponse(cluster, source))
}

func (s *Server) handlePutLogSource(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.clusterForLogSource(w, r)
	if !ok {
		return
	}
	if s.cipher == nil {
		writeError(w, http.StatusServiceUnavailable, "encryption is not configured")
		return
	}
	var request logSourceRequest
	if !readJSON(w, r, &request) {
		return
	}
	normalized, err := normalizeLogSourceRequest(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, err := s.db.GetLogSource(r.Context(), cluster.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "could not load log source")
		return
	}
	encrypted, err := s.encryptedLogSourceSecret(normalized, existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fieldMap := normalized.FieldMap
	if len(fieldMap) == 0 {
		fieldMap = json.RawMessage(`{}`)
	}
	source := store.LogSource{
		ClusterID:    cluster.ID,
		Kind:         normalized.Kind,
		AccessMode:   normalized.AccessMode,
		URL:          normalized.URL,
		IndexPattern: normalized.IndexPattern,
		AuthType:     normalized.AuthType,
		Username:     normalized.Username,
		SecretEnc:    encrypted,
		CAPEM:        normalized.CAPEM,
		FieldMap:     fieldMap,
		Enabled:      normalized.Enabled,
	}
	if err := s.db.SaveLogSource(r.Context(), source); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save log source")
		return
	}
	s.audit(r.Context(), "log_source.update", "cluster", cluster.ID.String(), map[string]any{
		"cluster":     cluster.Name,
		"access_mode": source.AccessMode,
		"auth_type":   source.AuthType,
		"enabled":     source.Enabled,
	})
	s.handleGetLogSource(w, r)
}

func (s *Server) handleDeleteLogSource(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.clusterForLogSource(w, r)
	if !ok {
		return
	}
	source, err := s.db.GetLogSource(r.Context(), cluster.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "log source not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load log source")
		return
	}
	if err := s.db.DeleteLogSource(r.Context(), cluster.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "log source not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not delete log source")
		return
	}
	s.audit(r.Context(), "log_source.delete", "cluster", cluster.ID.String(), map[string]any{
		"cluster":     cluster.Name,
		"access_mode": source.AccessMode,
		"auth_type":   source.AuthType,
		"enabled":     source.Enabled,
	})
	w.WriteHeader(http.StatusNoContent)
}

// testableLogSource resolves the configuration to test: the request body when one
// was sent, otherwise the stored row. A blank secret keeps the stored one, the
// same rule the save endpoint uses. The returned error text is administrator-facing.
func (s *Server) testableLogSource(w http.ResponseWriter, r *http.Request, cluster *store.Cluster) (*store.LogSource, string) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		return nil, "could not read the request"
	}
	existing, err := s.db.GetLogSource(r.Context(), cluster.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, "could not load the log source"
	}
	if len(bytes.TrimSpace(body)) == 0 {
		if existing == nil {
			return nil, "log source is not configured"
		}
		return existing, ""
	}

	var request logSourceRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return nil, "invalid request body"
	}
	normalized, err := normalizeLogSourceRequest(request)
	if err != nil {
		return nil, err.Error()
	}
	encrypted, err := s.encryptedLogSourceSecret(normalized, existing)
	if err != nil {
		return nil, err.Error()
	}
	fieldMap := normalized.FieldMap
	if len(fieldMap) == 0 {
		fieldMap = json.RawMessage(`{}`)
	}
	return &store.LogSource{
		ClusterID:    cluster.ID,
		Kind:         normalized.Kind,
		AccessMode:   normalized.AccessMode,
		URL:          normalized.URL,
		IndexPattern: normalized.IndexPattern,
		AuthType:     normalized.AuthType,
		Username:     normalized.Username,
		SecretEnc:    encrypted,
		CAPEM:        normalized.CAPEM,
		FieldMap:     fieldMap,
		Enabled:      normalized.Enabled,
	}, ""
}

func (s *Server) handleTestLogSource(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.clusterForLogSource(w, r)
	if !ok {
		return
	}
	source, errText := s.testableLogSource(w, r, cluster)
	if errText != "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": errText})
		return
	}
	searcher, err := s.sourceFor(r.Context(), cluster, *source)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	info, err := searcher.Check(ctx)
	if err != nil {
		message := err.Error()
		// Only the service-proxy path is authorized by the provisioner's Role; a
		// direct log store's 403 is the store's own answer.
		if source.AccessMode == logSourceAccessAPIProxy && strings.Contains(message, "status 403 Forbidden") {
			roleName := s.logReaderIdentity(cluster).roleName
			message = "the provisioner cannot use the service proxy; apply the " + roleName + " Role and RoleBinding (services/proxy get and create) in the log store namespace"
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": message})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"product": info.Product,
		"version": info.Version,
		"status":  info.Status,
		"indices": info.Indices,
	})
}

// logReaderManifest renders the Role and RoleBinding an existing cluster needs so
// the provisioner may reach the source through services/proxy. The namespace and
// Service come from the api_proxy URL.
func logReaderManifestFor(logSourceURL string, identity logReaderIdentity) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(logSourceURL))
	if err != nil {
		return "", fmt.Errorf("log source URL: %w", err)
	}
	parts := strings.Split(parsed.Hostname(), ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] != "svc" {
		return "", errors.New("log source URL host must be <service>.<namespace>.svc")
	}
	service, namespace := parts[0], parts[1]
	port := parsed.Port()
	if port == "" {
		return "", errors.New("log source URL must include the Service port")
	}

	metadata := map[string]any{
		"name":      identity.roleName,
		"namespace": namespace,
		"labels":    identity.labels,
	}
	role := map[string]any{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "Role",
		"metadata":   metadata,
		"rules": []map[string]any{{
			"apiGroups":     []string{""},
			"resources":     []string{"services/proxy"},
			"resourceNames": []string{service + ":" + port},
			"verbs":         []string{"get", "create"},
		}},
	}
	binding := map[string]any{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "RoleBinding",
		"metadata":   metadata,
		"roleRef": map[string]any{
			"apiGroup": "rbac.authorization.k8s.io",
			"kind":     "Role",
			"name":     identity.roleName,
		},
		"subjects": []map[string]any{{
			"kind":      "ServiceAccount",
			"name":      identity.saName,
			"namespace": identity.saNamespace,
		}},
	}

	roleYAML, err := yaml.Marshal(role)
	if err != nil {
		return "", err
	}
	bindingYAML, err := yaml.Marshal(binding)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(roleYAML), "\n") + "\n---\n" +
		strings.TrimRight(string(bindingYAML), "\n") + "\n", nil
}
