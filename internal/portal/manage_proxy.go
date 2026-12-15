package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

const (
	// managePathSuffix is the portal path segment in front of the Headlamp sidecar.
	managePathSuffix = "/headlamp"
	// manageClusterCookieName binds the browser's WebSocket multiplexer to the cluster
	// of the page it was opened from.
	manageClusterCookieName = "manage_cluster"
	// manageForcedTheme is the portal theme Headlamp is locked to in the Manage view.
	manageForcedTheme = "k8s-access"
	// manageConfigPath is Headlamp's frontend configuration endpoint.
	manageConfigPath = "/config"
	// manageMultiplexerPath is Headlamp's WebSocket multiplexer endpoint.
	manageMultiplexerPath = "/wsMultiplexer"
)

// manageConfigKey marks a /config request and carries the clusters the user may see.
// A struct key cannot collide with other context values.
type manageConfigKey struct{}

// manageWSCookieKey carries the Cookie header the multiplexer hop must send. The
// token is in the context, never in a browser-visible header or log line.
type manageWSCookieKey struct{}

// managePageScopeKey carries the namespace restriction to inject into a Headlamp page.
type managePageScopeKey struct{}

// managePageScope is the per-user namespace scope written into Headlamp's cluster
// settings before the app boots. Restricted is false when the user has a wildcard or
// cluster-admin grant and no restriction should apply.
type managePageScope struct {
	Cluster    string   `json:"cluster"`
	Restricted bool     `json:"restricted"`
	Allowed    []string `json:"allowed"`
	Scope      string   `json:"scope"`
}

var (
	// errManageConfigInvalidJSON marks a body that is not JSON at all; the brief
	// allows passing such a body through unchanged.
	errManageConfigInvalidJSON = errors.New("manage config: upstream returned invalid JSON")
	// errManageConfigShape marks valid JSON whose clusters field cannot be filtered.
	// It fails the response instead of leaking the unfiltered cluster list.
	errManageConfigShape = errors.New("manage config: clusters field has an unexpected shape")
)

// manageClusterNameSanitizer mirrors Headlamp's SanitizeClusterName.
var manageClusterNameSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// handleManageProxy is the authenticated boundary between the browser and the
// Headlamp sidecar. The portal session is the only browser credential: the portal
// cookie is dropped and the upstream Host is rewritten, because Headlamp validates
// the Host header when it binds to loopback.
//
// The proxy also mints the per-user, per-cluster token: Headlamp itself never holds
// user credentials. Cluster-scoped API calls take the cluster from the path, the
// WebSocket multiplexer takes it from a page cookie, and /config is filtered to the
// page's cluster (falling back to the clusters the session user can open when there
// is no page cluster yet) so Headlamp never shows its multi-cluster home page.
func (s *Server) handleManageProxy(w http.ResponseWriter, r *http.Request) {
	// Headlamp's backend registers port-forward and service-proxy routes even though
	// the UI hides them. They are not part of the Manage view (spec §7.8), so answer
	// 404 before any token is minted or the sidecar is contacted.
	if manageBlockedPath(s.manageProxyPath(r)) {
		s.writeManageError(w, r, http.StatusNotFound, "not found")
		return
	}
	// A WebSocket upgrade is a GET, so it must pass the same Origin gate as a
	// mutation; otherwise a foreign page could open an authenticated socket.
	if (isStateChanging(r.Method) || isWebSocketUpgrade(r)) && !s.manageMutationAllowed(r) {
		s.writeManageError(w, r, http.StatusForbidden, "cross-origin request rejected")
		return
	}
	if s.manageProxy == nil {
		s.writeManageError(w, r, http.StatusBadGateway, "the Manage service is not available")
		return
	}
	user := userFrom(r.Context())
	if user == nil {
		s.writeManageError(w, r, http.StatusUnauthorized, "authentication required")
		return
	}

	// The frontend never sees a token, and a caller-supplied Authorization header
	// must never reach the sidecar. The proxy sets its own below.
	r.Header.Del("Authorization")

	path := s.manageProxyPath(r)
	if name, ok := manageMeCluster(path); ok && r.Method == http.MethodGet {
		s.writeManageUserInfo(w, r, user, name)
		return
	}
	switch {
	case path == manageConfigPath && r.Method == http.MethodGet:
		allowed, err := s.manageAccessibleClusters(r.Context(), user.ID)
		if err != nil {
			s.logger.Error("manage config access lookup failed", "error", err)
			s.writeManageError(w, r, http.StatusInternalServerError, "could not load cluster access")
			return
		}
		allowed = scopeManageConfigToPageCluster(r, allowed)
		r = r.WithContext(context.WithValue(r.Context(), manageConfigKey{}, allowed))
	case path == manageMultiplexerPath:
		cookie, err := r.Cookie(manageClusterCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			s.writeManageError(w, r, http.StatusForbidden, "no Manage cluster is selected")
			return
		}
		token, ok := s.injectManageToken(w, r, user.ID, cookie.Value)
		if !ok {
			return
		}
		// Headlamp's multiplexer ignores Authorization and reads its per-cluster token
		// from chunked cookies. The proxy drops the browser's cookies, so put the one
		// cookie the sidecar needs on the hop.
		authCookie := manageAuthCookieHeader(cookie.Value, token)
		if authCookie == "" {
			s.writeManageError(w, r, http.StatusInternalServerError, "could not bind the Manage cluster")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), manageWSCookieKey{}, authCookie))
	default:
		if clusterName, ok := managePageCluster(path); ok {
			http.SetCookie(w, s.manageClusterCookie(clusterName))
			if r.Method == http.MethodGet {
				scope, found, err := s.managePageNamespaceScope(r.Context(), user.ID, clusterName)
				if err != nil {
					s.logger.Error("manage page scope lookup failed", "error", err)
				} else if found {
					r = r.WithContext(context.WithValue(r.Context(), managePageScopeKey{}, scope))
				}
			}
		}
		if clusterName, ok := manageAPICluster(path); ok {
			if _, ok := s.injectManageToken(w, r, user.ID, clusterName); !ok {
				return
			}
		}
	}
	s.manageProxy.ServeHTTP(w, r)
}

// injectManageToken authorizes the session user for clusterName, sets the
// Authorization header on the inbound request, and returns the plaintext token so the
// WebSocket path can also build Headlamp's auth cookie. It writes the error response
// and returns false when the request must not reach the sidecar.
func (s *Server) injectManageToken(w http.ResponseWriter, r *http.Request, userID uuid.UUID, clusterName string) (string, bool) {
	cluster, ok, err := s.manageClusterGrant(r.Context(), userID, clusterName)
	if err != nil {
		s.logger.Error("manage cluster access lookup failed", "error", err)
		s.writeManageError(w, r, http.StatusInternalServerError, "could not load cluster access")
		return "", false
	}
	if !ok {
		s.writeManageError(w, r, http.StatusForbidden, "no access to this cluster")
		return "", false
	}
	token, err := s.manageToken(r.Context(), userID, cluster.ClusterID)
	if err != nil {
		s.logger.Error("manage token mint failed", "error", err)
		s.writeManageError(w, r, http.StatusInternalServerError, "could not create a Manage token")
		return "", false
	}
	// The token exists only on the portal-to-sidecar hop; never log it.
	r.Header.Set("Authorization", "Bearer "+token)
	return token, true
}

// manageAuthCookieHeader builds the single chunked cookie Headlamp's multiplexer
// reads (headlamp-auth-<sanitized-cluster>.<chunk>). A 43-character token fits in one
// chunk. The sanitization must match Headlamp's SanitizeClusterName exactly.
func manageAuthCookieHeader(clusterName, token string) string {
	sanitized := manageClusterNameSanitizer.ReplaceAllString(clusterName, "")
	if len(sanitized) > 50 {
		sanitized = sanitized[:50]
	}
	if sanitized == "" || token == "" {
		return ""
	}
	return "headlamp-auth-" + sanitized + ".0=" + token
}

// manageProxyPath strips the public prefix the same way the reverse proxy does.
func (s *Server) manageProxyPath(r *http.Request) string {
	path := strings.TrimPrefix(r.URL.Path, s.cfg.BasePath+managePathSuffix)
	if path == "" {
		return "/"
	}
	return path
}

// manageBlockedPath reports whether the Headlamp path targets a backend capability the
// portal must not expose: the server-side port-forward listeners and the HTTP service
// proxy. It matches every method and both the exact route and any deeper path.
func manageBlockedPath(path string) bool {
	// Headlamp registers no top-level /portforward route, but blocking the prefix
	// keeps any future or shorthand form hidden too.
	if path == "/portforward" || strings.HasPrefix(path, "/portforward/") {
		return true
	}
	rest, ok := strings.CutPrefix(path, "/clusters/")
	if !ok {
		return false
	}
	_, rest, ok = strings.Cut(rest, "/")
	if !ok {
		return false
	}
	for _, blocked := range []string{"portforward", "serviceproxy"} {
		if rest == blocked || strings.HasPrefix(rest, blocked+"/") {
			return true
		}
	}
	return false
}

// manageAPICluster extracts the cluster from a Headlamp API path
// (/clusters/<name>/...). The page path is handled by managePageCluster.
func manageAPICluster(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/clusters/")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, "/")
	if name == "" {
		return "", false
	}
	return name, true
}

// manageMeCluster extracts the cluster from Headlamp's own /me endpoint. The
// endpoint is not a Kubernetes API call: Headlamp parses its token as a JWT, and the
// portal's Manage token is deliberately opaque, so the proxy answers it directly.
func manageMeCluster(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/clusters/")
	if !ok {
		return "", false
	}
	name, tail, ok := strings.Cut(rest, "/")
	if !ok || name == "" || tail != "me" {
		return "", false
	}
	return name, true
}

// managePageCluster extracts the cluster from a Headlamp page path (/c/<name>/...).
func managePageCluster(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/c/")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, "/")
	if name == "" {
		return "", false
	}
	return name, true
}

// manageClusterGrant resolves a cluster name against the session user's grants and
// requires the cluster to be Ready and enabled and a grant that includes read access.
// A log-search-only grant gets the Console, not Manage. An unknown or unauthorized
// name is a not-ok result, which callers turn into an early 403 before any token is
// minted.
func (s *Server) manageClusterGrant(ctx context.Context, userID uuid.UUID, name string) (store.UserClusterGrant, bool, error) {
	grants, err := s.db.ListUserClusterGrants(ctx, userID)
	if err != nil {
		return store.UserClusterGrant{}, false, err
	}
	for _, grant := range grants {
		if grant.ClusterName != name {
			continue
		}
		if grant.ClusterDisabled || grant.ValidationState != store.ValidationReady {
			return store.UserClusterGrant{}, false, nil
		}
		// Keep looking: the same user may hold log-search and read grants on this
		// cluster in different groups.
		if !grant.Profile.IncludesRead() {
			continue
		}
		return grant, true, nil
	}
	return store.UserClusterGrant{}, false, nil
}

// writeManageUserInfo answers Headlamp's /clusters/<name>/me without minting a token.
// The account menu is hidden in the portal, but Headlamp still fetches this endpoint;
// returning the portal identity keeps the follow-up SelfSubjectReview (and its 40x
// console noise) out of the request path.
func (s *Server) writeManageUserInfo(w http.ResponseWriter, r *http.Request, user *store.User, clusterName string) {
	if _, ok, err := s.manageClusterGrant(r.Context(), user.ID, clusterName); err != nil {
		s.logger.Error("manage user info access lookup failed", "error", err)
		s.writeManageError(w, r, http.StatusInternalServerError, "could not load cluster access")
		return
	} else if !ok {
		s.writeManageError(w, r, http.StatusForbidden, "no access to this cluster")
		return
	}
	groups := []string{}
	if names, err := s.db.ListUserGroups(r.Context(), user.ID); err == nil {
		groups = names
	} else {
		s.logger.Error("manage user info group lookup failed", "error", err)
	}
	username := strings.TrimSpace(user.DisplayName)
	if username == "" {
		username = user.Email
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"username": username,
		"email":    user.Email,
		"groups":   groups,
	})
}

// manageAccessibleClusters returns the names of the Ready, enabled clusters the user
// may open with read access. /config is filtered to this set.
func (s *Server) manageAccessibleClusters(ctx context.Context, userID uuid.UUID) (map[string]struct{}, error) {
	grants, err := s.db.ListUserClusterGrants(ctx, userID)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]struct{})
	for _, grant := range grants {
		if grant.ClusterDisabled || grant.ValidationState != store.ValidationReady {
			continue
		}
		if !grant.Profile.IncludesRead() {
			continue
		}
		allowed[grant.ClusterName] = struct{}{}
	}
	return allowed, nil
}

// scopeManageConfigToPageCluster narrows /config to the cluster of the Manage page
// that requested it. With exactly one cluster in the config Headlamp hides its Home
// item and renders the cluster overview; with more than one it shows an All Clusters
// chooser even though the portal has already scoped the iframe to one cluster.
func scopeManageConfigToPageCluster(r *http.Request, accessible map[string]struct{}) map[string]struct{} {
	cookie, err := r.Cookie(manageClusterCookieName)
	if err != nil {
		return accessible
	}
	clusterName := strings.TrimSpace(cookie.Value)
	if clusterName == "" {
		return accessible
	}
	if _, ok := accessible[clusterName]; !ok {
		return map[string]struct{}{}
	}
	return map[string]struct{}{clusterName: {}}
}

// managePageNamespaceScope computes the namespace restriction for a Manage page. Only
// read-capable grants on an enabled Ready cluster count; log-search grants do not open
// Manage. A cluster-admin profile or a wildcard namespace removes the restriction.
func (s *Server) managePageNamespaceScope(ctx context.Context, userID uuid.UUID, clusterName string) (managePageScope, bool, error) {
	grants, err := s.db.ListUserClusterGrants(ctx, userID)
	if err != nil {
		return managePageScope{}, false, err
	}
	found := false
	unrestricted := false
	allowed := make(map[string]struct{})
	for _, grant := range grants {
		if grant.ClusterName != clusterName || grant.ClusterDisabled || grant.ValidationState != store.ValidationReady {
			continue
		}
		if !grant.Profile.IncludesRead() {
			continue
		}
		found = true
		if grant.Profile == store.ProfileClusterAdmin {
			unrestricted = true
			continue
		}
		for _, namespace := range grant.Namespaces {
			if namespace == "*" {
				unrestricted = true
				continue
			}
			if namespace != "" {
				allowed[namespace] = struct{}{}
			}
		}
	}
	if !found {
		return managePageScope{}, false, nil
	}
	if unrestricted {
		return managePageScope{Cluster: clusterName, Restricted: false, Scope: "*"}, true, nil
	}
	names := make([]string, 0, len(allowed))
	for namespace := range allowed {
		names = append(names, namespace)
	}
	sort.Strings(names)
	scopeJSON, err := json.Marshal(names)
	if err != nil {
		return managePageScope{}, false, err
	}
	return managePageScope{
		Cluster: clusterName, Restricted: true, Allowed: names, Scope: string(scopeJSON),
	}, true, nil
}

// injectManagePageScope writes Headlamp's cluster settings before the app boots so a
// namespace-scoped user sees only the namespaces their grants allow. The response is
// per-user, so it is never cached.
func injectManagePageScope(resp *http.Response, scope managePageScope) error {
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "text/html") {
		return nil
	}
	if encoding := strings.TrimSpace(resp.Header.Get("Content-Encoding")); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read manage page: %w", err)
	}
	_ = resp.Body.Close()
	html := string(body)
	lower := strings.ToLower(html)
	pos := strings.Index(lower, "</head>")
	if pos < 0 {
		// No safe pre-boot insertion point; restore the body unchanged.
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return nil
	}
	script, err := managePageScopeScript(scope)
	if err != nil {
		return err
	}
	html = html[:pos] + script + html[pos:]
	resp.Body = io.NopCloser(strings.NewReader(html))
	resp.ContentLength = int64(len(html))
	resp.Header.Set("Content-Length", strconv.Itoa(len(html)))
	resp.Header.Set("Cache-Control", "no-store")
	resp.Header.Del("ETag")
	resp.Header.Del("Last-Modified")
	return nil
}

// managePageScopeScript merges the allowed namespaces into Headlamp's per-cluster
// localStorage settings and clears any stale namespace selection. The embedded JSON
// is escaped by encoding/json, so values cannot break out of the script element.
func managePageScopeScript(scope managePageScope) (string, error) {
	data, err := json.Marshal(scope)
	if err != nil {
		return "", err
	}
	return `<script>(function(){try{var p=` + string(data) +
		`;var k="cluster_settings."+p.cluster;var s={};try{var raw=localStorage.getItem(k);if(raw)s=JSON.parse(raw)||{};}catch(e){s={}}` +
		`;if(typeof s!=="object"||s===null||Array.isArray(s)){s={}}` +
		`;if(p.restricted){s.allowedNamespaces=p.allowed.slice();}else{delete s.allowedNamespaces;}` +
		`;delete s.allowedNamespacesSelector` +
		`;localStorage.setItem(k,JSON.stringify(s))` +
		`;localStorage.removeItem("cluster_allowed_namespaces_selector_cache."+p.cluster)` +
		`;var q="k8s_access_manage_scope."+p.cluster` +
		`;if(localStorage.getItem(q)!==p.scope){localStorage.removeItem("headlamp-selected-namespace_"+p.cluster);localStorage.setItem(q,p.scope);}` +
		`;if(p.restricted){try{var n="headlamp-selected-namespace_"+p.cluster;var a=JSON.parse(localStorage.getItem(n)||"[]");if(Array.isArray(a)){var f=a.filter(function(v){return p.allowed.indexOf(v)>=0;});if(f.length){localStorage.setItem(n,JSON.stringify(f));}else{localStorage.removeItem(n);}}}catch(e){}}` +
		// Headlamp reads i18nextLng at startup. Mirror the portal language so the Manage
		// tab follows the portal switch; an unset portal language falls back to the browser.
		`;var l="";try{l=localStorage.getItem("k8s_access_language")||"";}catch(e){}` +
		`;if(l===""){l=(navigator.language||"");}` +
		`;localStorage.setItem("i18nextLng",l.toLowerCase().indexOf("zh")===0?"zh":"en");` +
		`}catch(e){}})();</script>`, nil
}

// manageClusterCookie binds the multiplexer to one cluster for this browser session.
func (s *Server) manageClusterCookie(clusterName string) *http.Cookie {
	return &http.Cookie{
		Name:     manageClusterCookieName,
		Value:    clusterName,
		Path:     s.cfg.BasePath + managePathSuffix,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.cfg.CookieSecure,
	}
}

// isWebSocketUpgrade reports whether the request asks to switch to WebSocket.
func isWebSocketUpgrade(r *http.Request) bool {
	for _, token := range strings.Split(r.Header.Get("Upgrade"), ",") {
		if strings.EqualFold(strings.TrimSpace(token), "websocket") {
			return true
		}
	}
	return false
}

// newManageReverseProxy builds the loopback reverse proxy once per server. It strips
// the portal base path and Headlamp prefix, preserves the query, drops the portal
// cookie and presents the sidecar's own address as the Host header.
func (s *Server) newManageReverseProxy() (*httputil.ReverseProxy, error) {
	target, err := url.Parse(strings.TrimSpace(s.cfg.HeadlampURL))
	if err != nil {
		return nil, fmt.Errorf("parse HEADLAMP_URL: %w", err)
	}
	if target.Scheme == "" || target.Host == "" {
		return nil, fmt.Errorf("HEADLAMP_URL must be an absolute URL: %q", s.cfg.HeadlampURL)
	}
	prefix := s.cfg.BasePath + managePathSuffix
	targetPath := strings.TrimRight(target.Path, "/")

	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			// The ingress may already describe the public request; keep those values
			// while SetXForwarded replaces any spoofed X-Forwarded-* headers.
			proto := firstHeaderValue(pr.In.Header.Get("X-Forwarded-Proto"))
			forwardedHost := firstHeaderValue(pr.In.Header.Get("X-Forwarded-Host"))
			pr.SetXForwarded()
			if proto != "" {
				pr.Out.Header.Set("X-Forwarded-Proto", proto)
			}
			if forwardedHost != "" {
				pr.Out.Header.Set("X-Forwarded-Host", forwardedHost)
			}

			// The session cookie is a browser credential for the portal only. The
			// multiplexer hop, however, needs Headlamp's per-cluster auth cookie,
			// which the handler put in the request context.
			pr.Out.Header.Del("Cookie")
			if authCookie, ok := pr.In.Context().Value(manageWSCookieKey{}).(string); ok && authCookie != "" {
				pr.Out.Header.Set("Cookie", authCookie)
			}
			// The config filter and the page script injector rewrite the response,
			// so ask for an identity body the transport can decode even though
			// browsers advertise gzip.
			if _, isConfig := pr.In.Context().Value(manageConfigKey{}).(map[string]struct{}); isConfig {
				pr.Out.Header.Del("Accept-Encoding")
			}
			if _, isPage := pr.In.Context().Value(managePageScopeKey{}).(managePageScope); isPage {
				pr.Out.Header.Del("Accept-Encoding")
				// A per-user document must not be answered with a 304 from a shared
				// cache or a previous user's copy.
				pr.Out.Header.Del("If-None-Match")
				pr.Out.Header.Del("If-Modified-Since")
			}

			path := strings.TrimPrefix(pr.In.URL.Path, prefix)
			if path == "" {
				path = "/"
			}
			rawPath := ""
			if pr.In.URL.RawPath != "" {
				rawPath = strings.TrimPrefix(pr.In.URL.RawPath, prefix)
			}

			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.URL.Path = targetPath + path
			pr.Out.URL.RawPath = ""
			if rawPath != "" {
				pr.Out.URL.RawPath = targetPath + rawPath
			}
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery

			// Headlamp only accepts the host it bound to (127.0.0.1:<port>).
			pr.Out.Host = target.Host
		},
		ModifyResponse: func(resp *http.Response) error {
			// The Manage app may only be framed by the portal's own origin (spec §12).
			// Setting it on every proxied response is simpler than classifying documents
			// and costs nothing for XHR and assets.
			resp.Header.Set("Content-Security-Policy", "frame-ancestors 'self'")
			if scope, ok := resp.Request.Context().Value(managePageScopeKey{}).(managePageScope); ok {
				if err := injectManagePageScope(resp, scope); err != nil {
					return err
				}
			}
			allowed, ok := resp.Request.Context().Value(manageConfigKey{}).(map[string]struct{})
			if !ok {
				return nil
			}
			return s.filterManageConfig(resp, allowed)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			s.logger.Warn("manage proxy request failed", "method", r.Method, "path", r.URL.Path, "error", err)
			s.writeManageError(w, r, http.StatusBadGateway, "the Manage service is unavailable")
		},
	}, nil
}

// filterManageConfig keeps only the clusters the user may open and forces the portal
// theme. Invalid upstream JSON is passed through unchanged (the brief allows it); a
// valid JSON document with an unfilterable clusters field fails the response instead,
// so the browser never sees the unfiltered cluster list. The response is per-user and
// never cached.
func (s *Server) filterManageConfig(resp *http.Response, allowed map[string]struct{}) error {
	resp.Header.Set("Cache-Control", "no-store")
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return fmt.Errorf("read config response: %w", err)
	}
	filtered, err := filterManageConfigBody(body, allowed)
	switch {
	case err == nil:
		resp.Body = io.NopCloser(bytes.NewReader(filtered))
		resp.ContentLength = int64(len(filtered))
		resp.Header.Set("Content-Length", strconv.Itoa(len(filtered)))
		resp.Header.Set("Content-Type", "application/json")
		return nil
	case errors.Is(err, errManageConfigInvalidJSON):
		s.logger.Warn("manage config filter skipped: upstream returned invalid JSON",
			"path", resp.Request.URL.Path)
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return nil
	default:
		// Fail closed: returning an error makes the proxy answer 502 without the
		// upstream body.
		s.logger.Error("manage config filter rejected an unexpected config shape",
			"path", resp.Request.URL.Path, "error", err)
		return errManageConfigShape
	}
}

// filterManageConfigBody edits the decoded config while keeping every field it does
// not own. Cluster entries survive byte-for-byte when their name is allowed.
func filterManageConfigBody(body []byte, allowed map[string]struct{}) ([]byte, error) {
	if !json.Valid(body) {
		return nil, errManageConfigInvalidJSON
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errManageConfigShape
	}
	if payload == nil {
		return nil, errManageConfigShape
	}
	if raw, ok := payload["clusters"]; ok {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '[' {
			return nil, errManageConfigShape
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, errManageConfigShape
		}
		kept := make([]json.RawMessage, 0, len(entries))
		for _, entry := range entries {
			entry = bytes.TrimSpace(entry)
			if len(entry) == 0 || entry[0] != '{' {
				return nil, errManageConfigShape
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(entry, &fields); err != nil {
				return nil, errManageConfigShape
			}
			rawName, ok := fields["name"]
			if !ok {
				return nil, errManageConfigShape
			}
			rawName = bytes.TrimSpace(rawName)
			if len(rawName) == 0 || rawName[0] != '"' {
				return nil, errManageConfigShape
			}
			var name string
			if err := json.Unmarshal(rawName, &name); err != nil {
				return nil, errManageConfigShape
			}
			if _, ok := allowed[name]; ok {
				kept = append(kept, entry)
			}
		}
		encoded, err := json.Marshal(kept)
		if err != nil {
			return nil, err
		}
		payload["clusters"] = encoded
	}
	forced, err := json.Marshal(manageForcedTheme)
	if err != nil {
		return nil, err
	}
	payload["forceTheme"] = forced
	payload["defaultLightTheme"] = forced
	return json.Marshal(payload)
}

// writeSessionFailure renders a session failure in the shape the caller can consume.
// Portal API and XHR callers get JSON; Manage document navigations use the portal
// login or the branded error page instead of Headlamp's login screen (D122).
func (s *Server) writeSessionFailure(w http.ResponseWriter, r *http.Request, status int, message string) {
	if !s.isManageRequest(r) {
		writeError(w, status, message)
		return
	}
	document, topLevel := manageRequestKind(r)
	if !document {
		writeError(w, status, message)
		return
	}
	if topLevel {
		http.Redirect(w, r, s.cfg.BasePath+"/login", http.StatusFound)
		return
	}
	s.writeManagePage(w, status, message)
}

// writeManageError writes a proxy error in the shape the request expects.
func (s *Server) writeManageError(w http.ResponseWriter, r *http.Request, status int, message string) {
	if document, _ := manageRequestKind(r); document {
		s.writeManagePage(w, status, message)
		return
	}
	writeError(w, status, message)
}

// isManageRequest reports whether r targets the Manage proxy.
func (s *Server) isManageRequest(r *http.Request) bool {
	prefix := s.cfg.BasePath + managePathSuffix
	return r.URL.Path == prefix || strings.HasPrefix(r.URL.Path, prefix+"/")
}

// manageRequestKind classifies a request as a document navigation (top-level or
// embedded) or an XHR/fetch call using the browser's fetch metadata, falling back to
// the Accept header when Sec-Fetch-Dest is absent.
func manageRequestKind(r *http.Request) (document, topLevel bool) {
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest"))) {
	case "document":
		return true, true
	case "iframe", "frame":
		return true, false
	case "":
		return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html"), false
	default:
		return false, false
	}
}

// manageMutationAllowed enforces the /headlamp CSRF boundary (D121). A cross-site
// request is rejected outright; an Origin header, when present, must match the
// portal's own origin. Non-browser clients without either header are allowed.
func (s *Server) manageMutationAllowed(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	return s.sameOrigin(r, origin)
}

func (s *Server) sameOrigin(r *http.Request, origin string) bool {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	scheme, host := s.requestOrigin(r)
	return strings.EqualFold(parsed.Scheme, scheme) && strings.EqualFold(parsed.Host, host)
}

// requestOrigin reconstructs the origin the browser connected to, honouring the
// headers an ingress sets when TLS terminates in front of the portal.
func (s *Server) requestOrigin(r *http.Request) (scheme, host string) {
	scheme = "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := firstHeaderValue(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = strings.ToLower(proto)
	}
	host = r.Host
	if forwarded := firstHeaderValue(r.Header.Get("X-Forwarded-Host")); forwarded != "" {
		host = forwarded
	}
	return scheme, host
}

func firstHeaderValue(value string) string {
	if i := strings.Index(value, ","); i >= 0 {
		value = value[:i]
	}
	return strings.TrimSpace(value)
}

// writeManagePage writes the small branded page shown for document requests when the
// proxy itself fails, so the browser never sees Headlamp's login or an empty body.
func (s *Server) writeManagePage(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'self'")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, managePageTemplate,
		html.EscapeString(http.StatusText(status)),
		html.EscapeString(message),
		html.EscapeString(s.cfg.BasePath),
	)
}

const managePageTemplate = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>k8s-access</title>
<style>
body { margin: 0; min-height: 100vh; display: flex; align-items: center; justify-content: center; background: #f7f5fb; color: #1f1a2e; font: 16px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; }
main { max-width: 28rem; margin: 1.5rem; padding: 2rem; background: #fff; border: 1px solid #e6e0f0; border-radius: 12px; box-shadow: 0 12px 32px rgba(91, 33, 182, 0.08); }
h1 { margin: 0 0 0.5rem; font-size: 1.25rem; color: #5b21b6; }
p { margin: 0 0 1.5rem; color: #4b4560; }
a { color: #5b21b6; font-weight: 600; }
</style>
</head>
<body>
<main>
<h1>%s</h1>
<p>%s</p>
<p><a href="%s/login">Sign in to k8s-access</a></p>
</main>
</body>
</html>
`
