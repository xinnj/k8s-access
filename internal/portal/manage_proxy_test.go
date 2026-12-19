package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
)

// recordedManageRequest is what the fake Headlamp upstream saw for one request.
type recordedManageRequest struct {
	Method          string
	Path            string
	RawQuery        string
	Host            string
	Cookie          string
	Authorization   string
	XForwardedProto string
	XForwardedHost  string
}

// manageUpstream is a fake Headlamp server that records the requests it receives.
type manageUpstream struct {
	server *httptest.Server
	mu     sync.Mutex
	seen   []recordedManageRequest
}

func newManageUpstream(t *testing.T, status int, body string) *manageUpstream {
	t.Helper()
	return newManageUpstreamWithContentType(t, status, "application/javascript", body)
}

func newManageHTMLUpstream(t *testing.T, body string) *manageUpstream {
	t.Helper()
	return newManageUpstreamWithContentType(t, http.StatusOK, "text/html; charset=utf-8", body)
}

func newManageUpstreamWithContentType(t *testing.T, status int, contentType, body string) *manageUpstream {
	t.Helper()
	upstream := &manageUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.mu.Lock()
		upstream.seen = append(upstream.seen, recordedManageRequest{
			Method:          r.Method,
			Path:            r.URL.Path,
			RawQuery:        r.URL.RawQuery,
			Host:            r.Host,
			Cookie:          r.Header.Get("Cookie"),
			Authorization:   r.Header.Get("Authorization"),
			XForwardedProto: r.Header.Get("X-Forwarded-Proto"),
			XForwardedHost:  r.Header.Get("X-Forwarded-Host"),
		})
		upstream.mu.Unlock()
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (u *manageUpstream) requests() []recordedManageRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]recordedManageRequest(nil), u.seen...)
}

func (u *manageUpstream) last(t *testing.T) recordedManageRequest {
	t.Helper()
	requests := u.requests()
	if len(requests) == 0 {
		t.Fatal("Headlamp upstream received no request")
	}
	return requests[len(requests)-1]
}

// newManageTestServer builds a portal with the Manage route enabled, pointed at the
// fake upstream, and an encryption cipher so Manage tokens can be minted.
func newManageTestServer(t *testing.T, upstream *manageUpstream) *testServer {
	t.Helper()
	return newAPITestServer(t, func(cfg *Config) {
		cfg.ManageEnabled = true
		cfg.HeadlampURL = upstream.server.URL
	}).testServer
}

// noRedirectClient keeps cookies but lets a test observe the redirect itself.
func noRedirectClient(ts *testServer) *http.Client {
	return &http.Client{
		Jar: ts.client.Jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func doManageRequest(t *testing.T, client *http.Client, url string, method string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, string(body)
}

// loginManageTestUser signs in as the bootstrap admin and clears the forced password
// change so the Manage route accepts the session.
func loginManageTestUser(t *testing.T, ts *testServer) {
	t.Helper()
	ts.clearMustChange(t, ts.cfg.DefaultAdminEmail)
	resp, _ := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", resp.StatusCode)
	}
}

func TestManageProxyRequiresSession(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "upstream body")
	ts := newManageTestServer(t, upstream)

	t.Run("xhr gets a JSON 401", func(t *testing.T) {
		resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/static/app.js", http.MethodGet, map[string]string{
			"Accept":           "application/json",
			"Sec-Fetch-Dest":   "empty",
			"X-Requested-With": "XMLHttpRequest",
		})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
		if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
			t.Fatalf("Content-Type = %q, want JSON", contentType)
		}
		if !strings.Contains(body, "authentication required") {
			t.Fatalf("body = %q, want an authentication error", body)
		}
	})

	t.Run("top-level document redirects to the portal login", func(t *testing.T) {
		resp, _ := doManageRequest(t, noRedirectClient(ts), ts.baseURL+"/headlamp/", http.MethodGet, map[string]string{
			"Accept":         "text/html,application/xhtml+xml",
			"Sec-Fetch-Dest": "document",
			"Sec-Fetch-Mode": "navigate",
		})
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("status = %d, want 302", resp.StatusCode)
		}
		if location := resp.Header.Get("Location"); location != ts.cfg.BasePath+"/login" {
			t.Fatalf("Location = %q, want %q", location, ts.cfg.BasePath+"/login")
		}
	})

	t.Run("iframe document gets the branded login page", func(t *testing.T) {
		resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/c/team-a/", http.MethodGet, map[string]string{
			"Accept":         "text/html,application/xhtml+xml",
			"Sec-Fetch-Dest": "iframe",
		})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
		if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/html") {
			t.Fatalf("Content-Type = %q, want HTML", contentType)
		}
		if !strings.Contains(body, "<html") || !strings.Contains(body, ts.cfg.BasePath+"/login") {
			t.Fatalf("body = %q, want a branded page linking to the portal login", body)
		}
	})

	if requests := upstream.requests(); len(requests) != 0 {
		t.Fatalf("Headlamp upstream received %d unauthenticated requests, want 0", len(requests))
	}
}

func TestManageProxyRejectsCrossOriginMutation(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "ok")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "team-a", store.ValidationReady, false)
	target := ts.baseURL + "/headlamp/clusters/team-a/api/v1/pods"

	t.Run("foreign origin is rejected", func(t *testing.T) {
		resp, body := doManageRequest(t, ts.client, target, http.MethodPost, map[string]string{
			"Origin":         "https://evil.example",
			"Sec-Fetch-Site": "cross-site",
		})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
		if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
			t.Fatalf("Content-Type = %q, want JSON", contentType)
		}
		if !strings.Contains(body, "cross-origin") {
			t.Fatalf("body = %q, want a cross-origin error", body)
		}
	})

	t.Run("cross-site fetch metadata is rejected even for a matching origin", func(t *testing.T) {
		resp, _ := doManageRequest(t, ts.client, target, http.MethodDelete, map[string]string{
			"Origin":         ts.http.URL,
			"Sec-Fetch-Site": "cross-site",
		})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
	})

	t.Run("document mutation gets the branded HTML page", func(t *testing.T) {
		resp, body := doManageRequest(t, ts.client, target, http.MethodPut, map[string]string{
			"Origin":         "https://evil.example",
			"Sec-Fetch-Site": "cross-site",
			"Sec-Fetch-Dest": "document",
			"Accept":         "text/html",
		})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
		if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/html") {
			t.Fatalf("Content-Type = %q, want HTML", contentType)
		}
		if !strings.Contains(body, "k8s-access") {
			t.Fatalf("body = %q, want the branded page", body)
		}
	})

	if requests := upstream.requests(); len(requests) != 0 {
		t.Fatalf("Headlamp upstream received %d rejected requests, want 0", len(requests))
	}

	t.Run("same-origin mutation is forwarded", func(t *testing.T) {
		resp, _ := doManageRequest(t, ts.client, target, http.MethodPost, map[string]string{
			"Origin":         ts.http.URL,
			"Sec-Fetch-Site": "same-origin",
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
	})

	t.Run("same-site mutation is forwarded", func(t *testing.T) {
		resp, _ := doManageRequest(t, ts.client, target, http.MethodPost, map[string]string{
			"Origin":         ts.http.URL,
			"Sec-Fetch-Site": "same-site",
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
	})

	if requests := upstream.requests(); len(requests) != 2 {
		t.Fatalf("Headlamp upstream received %d allowed requests, want 2", len(requests))
	}
}

func TestManageProxyForwardsStaticPath(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "console.log('app')")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/static/app.js?cache=1", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if body != "console.log('app')" {
		t.Fatalf("body = %q, want the upstream body", body)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/javascript") {
		t.Fatalf("Content-Type = %q, want the upstream type", contentType)
	}

	recorded := upstream.last(t)
	if recorded.Method != http.MethodGet {
		t.Fatalf("upstream method = %q, want GET", recorded.Method)
	}
	if recorded.Path != "/static/app.js" {
		t.Fatalf("upstream path = %q, want /static/app.js", recorded.Path)
	}
	if recorded.RawQuery != "cache=1" {
		t.Fatalf("upstream query = %q, want cache=1", recorded.RawQuery)
	}
	upstreamHost := strings.TrimPrefix(upstream.server.URL, "http://")
	if recorded.Host != upstreamHost {
		t.Fatalf("upstream Host = %q, want %q", recorded.Host, upstreamHost)
	}
	if recorded.Cookie != "" {
		t.Fatalf("upstream received portal cookies: %q", recorded.Cookie)
	}
	if recorded.XForwardedProto != "http" {
		t.Fatalf("X-Forwarded-Proto = %q, want http", recorded.XForwardedProto)
	}
	portalHost := strings.TrimPrefix(ts.http.URL, "http://")
	if recorded.XForwardedHost != portalHost {
		t.Fatalf("X-Forwarded-Host = %q, want %q", recorded.XForwardedHost, portalHost)
	}
}

// TestManageProxyForwardsUnderConfiguredBasePath proves the upstream URL's path is
// preserved on the portal-to-sidecar hop. The chart points HEADLAMP_URL at
// <loopback><basePath>/headlamp so Headlamp builds browser-absolute asset URLs and
// scopes its router to the public prefix, while the portal still parses cluster and
// config paths after stripping its own prefix.
func TestManageProxyForwardsUnderConfiguredBasePath(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "ok")
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.ManageEnabled = true
		cfg.HeadlampURL = upstream.server.URL + "/k8s-access/headlamp"
	}).testServer
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)

	resp, _ := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/c/c1/", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("page status = %d, want 200", resp.StatusCode)
	}
	if got, want := upstream.last(t).Path, "/k8s-access/headlamp/c/c1/"; got != want {
		t.Fatalf("upstream page path = %q, want %q", got, want)
	}

	resp, _ = doManageRequest(t, ts.client, ts.baseURL+"/headlamp/clusters/c1/api/v1/pods", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("api status = %d, want 200", resp.StatusCode)
	}
	recorded := upstream.last(t)
	if got, want := recorded.Path, "/k8s-access/headlamp/clusters/c1/api/v1/pods"; got != want {
		t.Fatalf("upstream api path = %q, want %q", got, want)
	}
	// The token is still injected for the cluster parsed from the portal path.
	bearerToken(t, recorded.Authorization)
}

func TestManageProxyRouteRequiresManageEnabled(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "upstream body")
	ts := newTestServer(t, func(cfg *Config) {
		cfg.ManageEnabled = false
		cfg.HeadlampURL = upstream.server.URL
	})

	resp, _ := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/static/app.js", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want the SPA fallback", resp.StatusCode)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/html") {
		t.Fatalf("Content-Type = %q, want the SPA HTML", contentType)
	}
	if requests := upstream.requests(); len(requests) != 0 {
		t.Fatalf("Headlamp upstream received %d requests on a disabled deployment, want 0", len(requests))
	}
}

func TestManageProxyEnforcesPasswordChange(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "upstream body")
	ts := newManageTestServer(t, upstream)

	// The bootstrap admin still has must_change_password set.
	resp, _ := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", resp.StatusCode)
	}

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/static/app.js", http.MethodGet, map[string]string{
		"Accept":         "application/json",
		"Sec-Fetch-Dest": "empty",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if !strings.Contains(body, "password change required") {
		t.Fatalf("body = %q, want the password change error", body)
	}
	if requests := upstream.requests(); len(requests) != 0 {
		t.Fatalf("Headlamp upstream received %d requests before the password change, want 0", len(requests))
	}
}

// TestManageProxyRequiresReadPermission proves a log-search-only grant cannot open
// Manage: the tab is hidden in the SPA, and the proxy must reject a direct URL too.
func TestManageProxyRequiresReadPermission(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "upstream body")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	admin, group := manageAdminAndGroup(t, ts)
	grantManageClusterWithProfile(t, ts, group.ID, "logs-only", store.ValidationReady, false, store.ProfileLogSearch)

	target := ts.baseURL + "/headlamp/clusters/logs-only/api/v1/pods"
	resp, body := doManageRequest(t, ts.client, target, http.MethodGet, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if !strings.Contains(body, "no access") {
		t.Fatalf("body = %q, want a no-access error", body)
	}
	if requests := upstream.requests(); len(requests) != 0 {
		t.Fatalf("Headlamp upstream received %d requests, want 0", len(requests))
	}
	if got := countManageTokenRows(t, ts.db, admin.ID); got != 0 {
		t.Fatalf("manage rows = %d after a rejected request, want 0", got)
	}

	// A read grant in another group still counts, even when the log-search grant is
	// returned first.
	cluster := grantManageClusterWithProfile(t, ts, group.ID, "logs-and-read", store.ValidationReady, false, store.ProfileLogSearch)
	if _, err := ts.db.PutPolicy(context.Background(), store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.ProfileRead, Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy read: %v", err)
	}
	resp, _ = doManageRequest(t, ts.client, ts.baseURL+"/headlamp/clusters/logs-and-read/api/v1/pods", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 when a read grant exists", resp.StatusCode)
	}
}

// TestManageProxyServesMeWithoutToken proves Headlamp's /me endpoint is answered by
// the portal. Headlamp parses its bearer token as a JWT, but the Manage token is opaque,
// so forwarding /me produced a 401 and a console error on every Manage page load.
func TestManageProxyServesMeWithoutToken(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "upstream body")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	admin, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "team-a", store.ValidationReady, false)

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/clusters/team-a/me", http.MethodGet, map[string]string{
		"Accept": "application/json",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %q", resp.StatusCode, body)
	}
	var info struct {
		Username string   `json:"username"`
		Email    string   `json:"email"`
		Groups   []string `json:"groups"`
	}
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		t.Fatalf("decode /me %q: %v", body, err)
	}
	if info.Username == "" || info.Email != admin.Email {
		t.Fatalf("user info = %+v, want the session user", info)
	}
	if len(info.Groups) != 1 || info.Groups[0] != group.Name {
		t.Fatalf("groups = %v, want [%s]", info.Groups, group.Name)
	}
	if requests := upstream.requests(); len(requests) != 0 {
		t.Fatalf("upstream received %d requests for /me, want 0", len(requests))
	}
	if got := countManageTokenRows(t, ts.db, admin.ID); got != 0 {
		t.Fatalf("manage rows = %d after /me, want 0", got)
	}

	// A cluster the user cannot open is still rejected before any upstream contact.
	resp, _ = doManageRequest(t, ts.client, ts.baseURL+"/headlamp/clusters/team-b/me", http.MethodGet, map[string]string{
		"Accept": "application/json",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("no-access /me status = %d, want 403", resp.StatusCode)
	}
}

// TestManageProxyBlocksHiddenBackendCapabilities proves Headlamp's port-forward and
// service-proxy backend routes stay hidden even though the sidecar registers them:
// every method and path form gets 404 before a token is minted or the sidecar is called.
func TestManageProxyBlocksHiddenBackendCapabilities(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "ok")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	admin, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)

	paths := []string{
		"/headlamp/clusters/c1/portforward",
		"/headlamp/clusters/c1/portforward/",
		"/headlamp/clusters/c1/portforward/list",
		"/headlamp/clusters/c1/portforward/list/",
		"/headlamp/clusters/c1/portforward/0123456789",
		"/headlamp/portforward",
		"/headlamp/portforward/",
		"/headlamp/portforward/list",
		"/headlamp/clusters/c1/serviceproxy",
		"/headlamp/clusters/c1/serviceproxy/",
		"/headlamp/clusters/c1/serviceproxy/default/web",
		"/headlamp/clusters/c1/serviceproxy/default/web/deeper/path",
	}
	methods := []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions,
	}
	for _, path := range paths {
		for _, method := range methods {
			t.Run(method+" "+path, func(t *testing.T) {
				resp, _ := doManageRequest(t, ts.client, ts.baseURL+path, method, nil)
				if resp.StatusCode != http.StatusNotFound {
					t.Fatalf("status = %d, want 404", resp.StatusCode)
				}
			})
		}
	}

	if requests := upstream.requests(); len(requests) != 0 {
		t.Fatalf("Headlamp upstream received %d blocked requests, want 0", len(requests))
	}
	if got := countManageTokenRows(t, ts.db, admin.ID); got != 0 {
		t.Fatalf("manage rows = %d after blocked requests, want 0", got)
	}

	// The legitimate Kubernetes API path under the same cluster is unaffected.
	resp, _ := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/clusters/c1/api/v1/pods", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legitimate API status = %d, want 200", resp.StatusCode)
	}
	if requests := upstream.requests(); len(requests) != 1 {
		t.Fatalf("Headlamp upstream received %d requests, want 1", len(requests))
	}
	if got := countManageTokenRows(t, ts.db, admin.ID); got != 1 {
		t.Fatalf("manage rows = %d after the legitimate call, want 1", got)
	}
}

// TestManageProxySetsFrameAncestors proves proxied responses carry the spec's frame
// policy, so only the portal origin may embed the Manage app.
func TestManageProxySetsFrameAncestors(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "<html>app</html>")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)

	for _, path := range []string{
		"/headlamp/c/c1/",
		"/headlamp/static/app.js",
	} {
		resp, _ := doManageRequest(t, ts.client, ts.baseURL+path, http.MethodGet, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", path, resp.StatusCode)
		}
		if got, want := resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'"; got != want {
			t.Fatalf("%s: Content-Security-Policy = %q, want %q", path, got, want)
		}
	}
}

const manageTestPage = `<!doctype html><html><head><title>Headlamp</title></head><body><div id="root">app</div></body></html>`

func putManagePolicy(t *testing.T, ts *testServer, groupID, clusterID uuid.UUID, profile store.Profile, namespaces ...string) {
	t.Helper()
	if _, err := ts.db.PutPolicy(context.Background(), store.PutPolicyParams{
		GroupID: groupID, ClusterID: clusterID, Profile: profile, Namespaces: namespaces,
	}); err != nil {
		t.Fatalf("PutPolicy(%s): %v", profile, err)
	}
}

func TestManageProxyInjectsAllowedNamespacesIntoPage(t *testing.T) {
	upstream := newManageHTMLUpstream(t, manageTestPage)
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	cluster := grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)
	// Replace the wildcard read grant from the helper with namespace-scoped grants.
	putManagePolicy(t, ts, group.ID, cluster.ID, store.ProfileRead, "payment")
	putManagePolicy(t, ts, group.ID, cluster.ID, store.ProfileWrite, "checkout")
	// A log-search grant does not contribute namespaces to Manage.
	putManagePolicy(t, ts, group.ID, cluster.ID, store.ProfileLogSearch, "logs-only")

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/c/c1/", http.MethodGet, map[string]string{
		"Accept": "text/html,application/xhtml+xml",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if cache := resp.Header.Get("Cache-Control"); !strings.Contains(cache, "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", cache)
	}
	scriptAt := strings.Index(body, `<script>(function(){try{var p=`)
	headEnd := strings.Index(body, "</head>")
	if scriptAt < 0 || headEnd < 0 || scriptAt > headEnd {
		t.Fatalf("namespace script is not before </head>: %s", body)
	}
	for _, want := range []string{
		`"cluster":"c1"`,
		`"restricted":true`,
		`"allowed":["checkout","payment"]`,
		`delete s.allowedNamespacesSelector`,
		`cluster_allowed_namespaces_selector_cache.`,
		`headlamp-selected-namespace_`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page body missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "logs-only") {
		t.Fatalf("log-search namespace leaked into allowed namespaces:\n%s", body)
	}
	if !strings.Contains(body, `<div id="root">app</div>`) {
		t.Fatalf("page body was not preserved:\n%s", body)
	}
}

func TestManageProxyClearsNamespaceRestrictionForFullAccess(t *testing.T) {
	for _, tc := range []struct {
		name       string
		profile    store.Profile
		namespaces []string
	}{
		{name: "wildcard read", profile: store.ProfileRead, namespaces: []string{"*"}},
		{name: "cluster-admin", profile: store.ProfileClusterAdmin, namespaces: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := newManageHTMLUpstream(t, manageTestPage)
			ts := newManageTestServer(t, upstream)
			loginManageTestUser(t, ts)
			_, group := manageAdminAndGroup(t, ts)
			cluster, err := ts.db.CreateCluster(context.Background(), store.CreateClusterParams{
				Name: "c1", AccessMode: store.AccessModeDirect,
			})
			if err != nil {
				t.Fatalf("CreateCluster: %v", err)
			}
			if err := ts.db.SetClusterValidationState(context.Background(), cluster.ID, store.ValidationReady); err != nil {
				t.Fatalf("SetClusterValidationState: %v", err)
			}
			putManagePolicy(t, ts, group.ID, cluster.ID, tc.profile, tc.namespaces...)

			resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/c/c1/", http.MethodGet, map[string]string{
				"Accept": "text/html,application/xhtml+xml",
			})
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			for _, want := range []string{
				`"restricted":false`,
				`"allowed":null`,
				`"scope":"*"`,
				`delete s.allowedNamespaces;`,
				`delete s.allowedNamespacesSelector`,
			} {
				if !strings.Contains(body, want) {
					t.Fatalf("page body missing %q:\n%s", want, body)
				}
			}
		})
	}
}

func TestManageProxyDoesNotInjectWithoutReadGrant(t *testing.T) {
	upstream := newManageHTMLUpstream(t, manageTestPage)
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	cluster, err := ts.db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name: "c1", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := ts.db.SetClusterValidationState(context.Background(), cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	putManagePolicy(t, ts, group.ID, cluster.ID, store.ProfileLogSearch, "payment")

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/c/c1/", http.MethodGet, map[string]string{
		"Accept": "text/html,application/xhtml+xml",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if body != manageTestPage {
		t.Fatalf("a user without a read grant got an injected page:\n%s", body)
	}
}

func TestManageProxyLeavesNonHTMLPageUntouched(t *testing.T) {
	const asset = "document.body.dataset.ready='1'"
	upstream := newManageUpstream(t, http.StatusOK, asset)
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/c/c1/", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if body != asset {
		t.Fatalf("non-HTML page was modified: %q", body)
	}
}

// manageAdminAndGroup returns the bootstrap admin and a fresh group containing it.
func manageAdminAndGroup(t *testing.T, ts *testServer) (*store.User, *store.Group) {
	t.Helper()
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	group, err := ts.db.CreateGroup(ctx, "manage-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, admin.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	return admin, group
}

// grantManageCluster registers a cluster and grants groupID read access to it.
func grantManageCluster(t *testing.T, ts *testServer, groupID uuid.UUID, name string, state store.ValidationState, disabled bool) *store.Cluster {
	t.Helper()
	return grantManageClusterWithProfile(t, ts, groupID, name, state, disabled, store.ProfileRead)
}

// grantManageClusterWithProfile registers a cluster and grants groupID the given
// profile on it.
func grantManageClusterWithProfile(t *testing.T, ts *testServer, groupID uuid.UUID, name string, state store.ValidationState, disabled bool, profile store.Profile) *store.Cluster {
	t.Helper()
	ctx := context.Background()
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: name, AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster(%s): %v", name, err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: groupID, ClusterID: cluster.ID, Profile: profile, Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy(%s): %v", name, err)
	}
	if err := ts.db.SetClusterValidationState(ctx, cluster.ID, state); err != nil {
		t.Fatalf("SetClusterValidationState(%s): %v", name, err)
	}
	if disabled {
		if err := ts.db.SetClusterDisabled(ctx, cluster.ID, true); err != nil {
			t.Fatalf("SetClusterDisabled(%s): %v", name, err)
		}
	}
	return cluster
}

// manageTokenRowHash returns the stored hash for a user/cluster Manage token.
func manageTokenRowHash(t *testing.T, db *store.DB, userID, clusterID uuid.UUID) string {
	t.Helper()
	var hash string
	if err := db.Pool.QueryRow(context.Background(), `
		SELECT token_hash FROM kubeconfigs
		WHERE source = 'manage' AND user_id = $1 AND cluster_id = $2`,
		userID, clusterID).Scan(&hash); err != nil {
		t.Fatalf("manage token row for %s/%s: %v", userID, clusterID, err)
	}
	return hash
}

// countManageTokenRows counts every Manage token minted for a user.
func countManageTokenRows(t *testing.T, db *store.DB, userID uuid.UUID) int {
	t.Helper()
	var count int
	if err := db.Pool.QueryRow(context.Background(), `
		SELECT count(*) FROM kubeconfigs WHERE source = 'manage' AND user_id = $1`,
		userID).Scan(&count); err != nil {
		t.Fatalf("count manage rows: %v", err)
	}
	return count
}

// bearerToken pulls the plaintext out of a recorded Authorization header.
func bearerToken(t *testing.T, header string) string {
	t.Helper()
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) || len(header) == len(prefix) {
		t.Fatalf("Authorization = %q, want a Bearer token", header)
	}
	return strings.TrimPrefix(header, prefix)
}

// loginManageUser signs a separate client in so two sessions can coexist.
func loginManageUser(t *testing.T, ts *testServer, email, password string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	client := &http.Client{Jar: jar}
	payload, err := json.Marshal(loginRequest{Email: email, Password: password})
	if err != nil {
		t.Fatalf("encode login: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, ts.baseURL+"/auth/login", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("new login request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("login %s: %v", email, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login %s status = %d, want 200", email, resp.StatusCode)
	}
	return client
}

// setManageClusterCookie puts the page cluster cookie in a client's jar.
func setManageClusterCookie(t *testing.T, ts *testServer, client *http.Client, cluster string) {
	t.Helper()
	u, err := url.Parse(ts.baseURL + "/headlamp/")
	if err != nil {
		t.Fatalf("parse base URL: %v", err)
	}
	client.Jar.SetCookies(u, []*http.Cookie{{
		Name: "manage_cluster", Value: cluster, Path: ts.cfg.BasePath + "/headlamp",
	}})
}

// TestManageProxyInjectsClusterToken proves the proxy mints a token bound to the
// session user and the cluster in the path, and that no other user or cluster can
// receive that token.
func TestManageProxyInjectsClusterToken(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "ok")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	admin, group := manageAdminAndGroup(t, ts)
	c1 := grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)
	c2 := grantManageCluster(t, ts, group.ID, "c2", store.ValidationReady, false)

	// A caller-supplied Authorization header must never reach the upstream.
	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/clusters/c1/api/v1/pods", http.MethodGet, map[string]string{
		"Authorization": "Bearer spoofed-token",
	})
	if resp.StatusCode != http.StatusOK || body != "ok" {
		t.Fatalf("status = %d body = %q, want the upstream response", resp.StatusCode, body)
	}
	tokenC1 := bearerToken(t, upstream.last(t).Authorization)
	if tokenC1 == "spoofed-token" {
		t.Fatal("the proxy forwarded the caller's Authorization header")
	}
	if got, want := auth.HashToken(tokenC1), manageTokenRowHash(t, ts.db, admin.ID, c1.ID); got != want {
		t.Fatal("the injected token is not the manage token stored for the admin on c1")
	}

	resp, _ = doManageRequest(t, ts.client, ts.baseURL+"/headlamp/clusters/c2/api/v1/pods", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("c2 status = %d, want 200", resp.StatusCode)
	}
	tokenC2 := bearerToken(t, upstream.last(t).Authorization)
	if got, want := auth.HashToken(tokenC2), manageTokenRowHash(t, ts.db, admin.ID, c2.ID); got != want {
		t.Fatal("the injected token is not the manage token stored for the admin on c2")
	}
	if tokenC1 == tokenC2 {
		t.Fatal("two clusters received the same token")
	}

	// A second user with access only to c2 must get their own c2 token and must be
	// rejected on c1 before any token is minted.
	hash, err := ts.server.hasher.Hash("other-password-123")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	other, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email: "other@example.com", PasswordHash: &hash,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	otherGroup, err := ts.db.CreateGroup(context.Background(), "manage-team-other")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(context.Background(), otherGroup.ID, other.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	if _, err := ts.db.PutPolicy(context.Background(), store.PutPolicyParams{
		GroupID: otherGroup.ID, ClusterID: c2.ID, Profile: store.ProfileRead, Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy for the second user: %v", err)
	}
	otherClient := loginManageUser(t, ts, "other@example.com", "other-password-123")

	resp, _ = doManageRequest(t, otherClient, ts.baseURL+"/headlamp/clusters/c2/api/v1/pods", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("other user c2 status = %d, want 200", resp.StatusCode)
	}
	otherC2Token := bearerToken(t, upstream.last(t).Authorization)
	if otherC2Token == tokenC2 {
		t.Fatal("the second user received the admin's c2 token")
	}
	if got, want := auth.HashToken(otherC2Token), manageTokenRowHash(t, ts.db, other.ID, c2.ID); got != want {
		t.Fatal("the injected token is not the second user's manage token on c2")
	}

	before := len(upstream.requests())
	resp, body = doManageRequest(t, otherClient, ts.baseURL+"/headlamp/clusters/c1/api/v1/pods", http.MethodGet, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other user c1 status = %d, want 403", resp.StatusCode)
	}
	if !strings.Contains(body, "cluster") {
		t.Fatalf("body = %q, want a cluster access error", body)
	}
	if got := len(upstream.requests()); got != before {
		t.Fatalf("the unauthorized request reached the upstream (%d requests, want %d)", got, before)
	}
	if got := countManageTokenRows(t, ts.db, other.ID); got != 1 {
		t.Fatalf("second user manage rows = %d, want only the c2 token", got)
	}
}

func TestManageProxySetsClusterCookieForFrontend(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "<html></html>")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)

	resp, _ := doManageRequest(t, noRedirectClient(ts), ts.baseURL+"/headlamp/c/c1/", http.MethodGet, map[string]string{
		"Accept":         "text/html,application/xhtml+xml",
		"Sec-Fetch-Dest": "document",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var managed *http.Cookie
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "manage_cluster" {
			managed = cookie
		}
	}
	if managed == nil {
		t.Fatal("response has no manage_cluster cookie")
	}
	if managed.Value != "c1" {
		t.Fatalf("manage_cluster = %q, want c1", managed.Value)
	}
	if managed.Path != ts.cfg.BasePath+"/headlamp" {
		t.Fatalf("cookie path = %q, want %q", managed.Path, ts.cfg.BasePath+"/headlamp")
	}
	if !managed.HttpOnly {
		t.Fatal("manage_cluster is not HttpOnly")
	}
	if managed.SameSite != http.SameSiteLaxMode {
		t.Fatalf("manage_cluster SameSite = %v, want Lax", managed.SameSite)
	}
	if managed.Secure {
		t.Fatal("manage_cluster is Secure although COOKIE_SECURE is false")
	}
	if strings.Contains(managed.Value, "Bearer") || strings.Contains(managed.Value, "token") {
		t.Fatal("the cluster cookie carries token material")
	}

	recorded := upstream.last(t)
	if recorded.Cookie != "" {
		t.Fatalf("upstream received cookies: %q", recorded.Cookie)
	}
	if recorded.Authorization != "" {
		t.Fatalf("upstream received Authorization for the page path: %q", recorded.Authorization)
	}
}

// TestManageMultiplexerUsesThePageCluster proves the multiplexer takes its cluster from
// the page cookie, mints for that cluster, and rejects cross-origin upgrades before
// minting anything.
func TestManageMultiplexerUsesThePageCluster(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "upgraded")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	admin, group := manageAdminAndGroup(t, ts)
	c1 := grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)
	grantManageCluster(t, ts, group.ID, "c2", store.ValidationReady, false)
	grantManageCluster(t, ts, group.ID, "c3", store.ValidationPending, false)

	wsHeaders := func(origin, fetchSite string) map[string]string {
		return map[string]string{
			"Upgrade":        "websocket",
			"Connection":     "Upgrade",
			"Origin":         origin,
			"Sec-Fetch-Site": fetchSite,
		}
	}
	target := ts.baseURL + "/headlamp/wsMultiplexer"
	var adminC1Token string

	t.Run("cross-origin upgrade is rejected without minting", func(t *testing.T) {
		resp, body := doManageRequest(t, ts.client, target, http.MethodGet, wsHeaders("https://evil.example", "cross-site"))
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
		if !strings.Contains(body, "cross-origin") {
			t.Fatalf("body = %q, want a cross-origin error", body)
		}
		if requests := upstream.requests(); len(requests) != 0 {
			t.Fatalf("upstream received %d requests, want 0", len(requests))
		}
		if got := countManageTokenRows(t, ts.db, admin.ID); got != 0 {
			t.Fatalf("manage rows = %d after a rejected upgrade, want 0", got)
		}
	})

	t.Run("missing page cookie is rejected", func(t *testing.T) {
		resp, _ := doManageRequest(t, ts.client, target, http.MethodGet, wsHeaders(ts.http.URL, "same-origin"))
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
	})

	t.Run("page cookie selects the cluster", func(t *testing.T) {
		setManageClusterCookie(t, ts, ts.client, "c1")
		resp, _ := doManageRequest(t, ts.client, target, http.MethodGet, wsHeaders(ts.http.URL, "same-origin"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		recorded := upstream.last(t)
		adminC1Token = bearerToken(t, recorded.Authorization)
		if got, want := auth.HashToken(adminC1Token), manageTokenRowHash(t, ts.db, admin.ID, c1.ID); got != want {
			t.Fatal("the multiplexer token is not the admin's manage token for c1")
		}
		// Headlamp's multiplexer ignores Authorization; it reads the token from its
		// chunked auth cookie, so the sidecar hop must carry exactly that cookie and
		// none of the browser's portal cookies.
		wantCookie := "headlamp-auth-c1.0=" + adminC1Token
		if recorded.Cookie != wantCookie {
			t.Fatalf("upstream Cookie = %q, want %q", recorded.Cookie, wantCookie)
		}
	})

	t.Run("a second user gets their own socket cookie", func(t *testing.T) {
		hash, err := ts.server.hasher.Hash("ws-other-password-123")
		if err != nil {
			t.Fatalf("hash password: %v", err)
		}
		other, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
			Email: "ws-other@example.com", PasswordHash: &hash,
		})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		otherGroup, err := ts.db.CreateGroup(context.Background(), "manage-ws-other")
		if err != nil {
			t.Fatalf("CreateGroup: %v", err)
		}
		if err := ts.db.AddGroupMember(context.Background(), otherGroup.ID, other.ID); err != nil {
			t.Fatalf("AddGroupMember: %v", err)
		}
		c2, err := ts.db.GetClusterByName(context.Background(), "c2")
		if err != nil {
			t.Fatalf("GetClusterByName(c2): %v", err)
		}
		if _, err := ts.db.PutPolicy(context.Background(), store.PutPolicyParams{
			GroupID: otherGroup.ID, ClusterID: c2.ID, Profile: store.ProfileRead, Namespaces: []string{"*"},
		}); err != nil {
			t.Fatalf("PutPolicy: %v", err)
		}
		otherClient := loginManageUser(t, ts, "ws-other@example.com", "ws-other-password-123")
		setManageClusterCookie(t, ts, otherClient, "c2")

		resp, _ := doManageRequest(t, otherClient, target, http.MethodGet, wsHeaders(ts.http.URL, "same-origin"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		recorded := upstream.last(t)
		otherToken := bearerToken(t, recorded.Authorization)
		if otherToken == adminC1Token {
			t.Fatal("the second user inherited the admin's c1 socket token")
		}
		if got, want := auth.HashToken(otherToken), manageTokenRowHash(t, ts.db, other.ID, c2.ID); got != want {
			t.Fatal("the socket token is not the second user's manage token for c2")
		}
		if want := "headlamp-auth-c2.0=" + otherToken; recorded.Cookie != want {
			t.Fatalf("upstream Cookie = %q, want %q", recorded.Cookie, want)
		}
		if strings.Contains(recorded.Cookie, adminC1Token) {
			t.Fatal("the second user's socket cookie carries the admin's token")
		}
	})

	t.Run("cookie for an inaccessible cluster is rejected without minting", func(t *testing.T) {
		setManageClusterCookie(t, ts, ts.client, "c3")
		before := len(upstream.requests())
		resp, _ := doManageRequest(t, ts.client, target, http.MethodGet, wsHeaders(ts.http.URL, "same-origin"))
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
		if got := len(upstream.requests()); got != before {
			t.Fatalf("the rejected upgrade reached the upstream (%d requests, want %d)", got, before)
		}
		// Only the c1 token from the successful subtest exists.
		if got := countManageTokenRows(t, ts.db, admin.ID); got != 1 {
			t.Fatalf("manage rows = %d, want only the c1 token", got)
		}
	})
}

// configResponse is the subset of Headlamp's /config the tests inspect.
type manageConfigResponse struct {
	Clusters                []struct{ Name string } `json:"clusters"`
	IsDynamicClusterEnabled bool                    `json:"isDynamicClusterEnabled"`
	AllowKubeconfigChanges  bool                    `json:"allowKubeconfigChanges"`
	DefaultNodeShellImage   string                  `json:"defaultNodeShellImage"`
	ForceTheme              string                  `json:"forceTheme"`
	DefaultLightTheme       string                  `json:"defaultLightTheme"`
}

func TestManageConfigFiltersToUserClusters(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, `{
		"clusters": [
			{"name": "c1", "meta_data": {"source": "kubeconfig"}},
			{"name": "c2"},
			{"name": "c3"},
			{"name": "c4"}
		],
		"isDynamicClusterEnabled": true,
		"allowKubeconfigChanges": false,
		"defaultNodeShellImage": "busybox:latest",
		"forceTheme": "stock"
	}`)
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)
	grantManageCluster(t, ts, group.ID, "c2", store.ValidationPending, false)
	// c3 is Ready but never granted; c4 is Ready but disabled.
	grantManageCluster(t, ts, group.ID, "c4", store.ValidationReady, true)
	c3, err := ts.db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name: "c3", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster(c3): %v", err)
	}
	if err := ts.db.SetClusterValidationState(context.Background(), c3.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState(c3): %v", err)
	}

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/config", http.MethodGet, map[string]string{
		"Accept": "application/json",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", contentType)
	}
	if cache := resp.Header.Get("Cache-Control"); !strings.Contains(cache, "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", cache)
	}

	var config manageConfigResponse
	if err := json.Unmarshal([]byte(body), &config); err != nil {
		t.Fatalf("decode config %q: %v", body, err)
	}
	if len(config.Clusters) != 1 || config.Clusters[0].Name != "c1" {
		t.Fatalf("clusters = %+v, want only c1", config.Clusters)
	}
	if config.ForceTheme != "k8s-access" || config.DefaultLightTheme != "k8s-access" {
		t.Fatalf("themes = %q/%q, want k8s-access/k8s-access", config.ForceTheme, config.DefaultLightTheme)
	}
	if !config.IsDynamicClusterEnabled || config.AllowKubeconfigChanges {
		t.Fatalf("other fields were not preserved: %+v", config)
	}
	if config.DefaultNodeShellImage != "busybox:latest" {
		t.Fatalf("defaultNodeShellImage = %q, want busybox:latest", config.DefaultNodeShellImage)
	}

	// The config carries no token and the filtered response is not cached.
	if recorded := upstream.last(t); recorded.Authorization != "" {
		t.Fatalf("upstream /config received Authorization: %q", recorded.Authorization)
	}
}

func TestManageConfigFiltersToCurrentPageCluster(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, `{
		"clusters": [
			{"name": "c1"},
			{"name": "c2"},
			{"name": "c3"}
		],
		"forceTheme": "stock"
	}`)
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)
	grantManageCluster(t, ts, group.ID, "c2", store.ValidationReady, false)

	setManageClusterCookie(t, ts, ts.client, "c2")
	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/config", http.MethodGet, map[string]string{
		"Accept": "application/json",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var config manageConfigResponse
	if err := json.Unmarshal([]byte(body), &config); err != nil {
		t.Fatalf("decode config %q: %v", body, err)
	}
	if len(config.Clusters) != 1 || config.Clusters[0].Name != "c2" {
		t.Fatalf("clusters = %+v, want only the page cluster c2", config.Clusters)
	}

	// A cookie for a cluster the user cannot open must not widen the config back
	// to every accessible cluster.
	setManageClusterCookie(t, ts, ts.client, "c3")
	resp, body = doManageRequest(t, ts.client, ts.baseURL+"/headlamp/config", http.MethodGet, map[string]string{
		"Accept": "application/json",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unauthorized cookie status = %d, want 200", resp.StatusCode)
	}
	config = manageConfigResponse{}
	if err := json.Unmarshal([]byte(body), &config); err != nil {
		t.Fatalf("decode config %q: %v", body, err)
	}
	if len(config.Clusters) != 0 {
		t.Fatalf("clusters = %+v, want none for an inaccessible page cluster", config.Clusters)
	}
}

func TestManageConfigPassesInvalidJSONThrough(t *testing.T) {
	const invalid = "this is not json"
	upstream := newManageUpstream(t, http.StatusOK, invalid)
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/config", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if body != invalid {
		t.Fatalf("body = %q, want the upstream body unchanged", body)
	}
}

// TestManageConfigRejectsMalformedClusters proves the filter fails closed: JSON that
// parses but has an unexpected clusters shape must not reach the browser, because that
// would leak the unfiltered cluster list.
func TestManageConfigRejectsMalformedClusters(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"clusters is a string", `{"clusters":"secret-cluster-name"}`},
		{"clusters entry is not an object", `{"clusters":[{"name":"c1"},42]}`},
		{"cluster name is not a string", `{"clusters":[{"name":"c1"},{"name":42}]}`},
		{"top level is null", `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := newManageUpstream(t, http.StatusOK, tc.body)
			ts := newManageTestServer(t, upstream)
			loginManageTestUser(t, ts)

			resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/config", http.MethodGet, map[string]string{
				"Accept":         "application/json",
				"Sec-Fetch-Dest": "empty",
			})
			if resp.StatusCode != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502", resp.StatusCode)
			}
			for _, leaked := range []string{"secret-cluster-name", "c1", "42"} {
				if strings.Contains(body, leaked) {
					t.Fatalf("body = %q leaks upstream config content %q", body, leaked)
				}
			}
		})
	}
}

func TestManageScopeScriptSyncsHeadlampLanguage(t *testing.T) {
	script, err := managePageScopeScript(managePageScope{Cluster: "c1", Scope: "hash"})
	if err != nil {
		t.Fatalf("managePageScopeScript: %v", err)
	}
	for _, want := range []string{
		`k8s_access_language`,
		`i18nextLng`,
		`"zh"`,
		`navigator.language`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("scope script missing %q: %s", want, script)
		}
	}
}

// TestManageProxySkillsOnlyGrantIsForbidden proves a skills-only grant gets the Console
// but not Manage.
func TestManageProxySkillsOnlyGrantIsForbidden(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, "upstream body")
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	admin, group := manageAdminAndGroup(t, ts)
	grantManageClusterWithProfile(t, ts, group.ID, "skills-only", store.ValidationReady, false, store.ProfileSkills)

	target := ts.baseURL + "/headlamp/clusters/skills-only/api/v1/pods"
	resp, body := doManageRequest(t, ts.client, target, http.MethodGet, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if !strings.Contains(body, "no access") {
		t.Fatalf("body = %q, want a no-access error", body)
	}
	if requests := upstream.requests(); len(requests) != 0 {
		t.Fatalf("Headlamp upstream received %d requests, want 0", len(requests))
	}
	if got := countManageTokenRows(t, ts.db, admin.ID); got != 0 {
		t.Fatalf("manage rows = %d after a rejected request, want 0", got)
	}
}
