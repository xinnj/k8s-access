package portal

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// manageHealthUpstream is a fake Headlamp sidecar for the status endpoint. Its result
// can change between calls so the 5-second cache can be observed.
type manageHealthUpstream struct {
	server *httptest.Server
	mu     sync.Mutex
	status int
	calls  int
	paths  []string
	auth   []string
}

func newManageHealthUpstream(t *testing.T, status int) *manageHealthUpstream {
	t.Helper()
	upstream := &manageHealthUpstream{status: status}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.mu.Lock()
		upstream.calls++
		upstream.paths = append(upstream.paths, r.URL.Path)
		upstream.auth = append(upstream.auth, r.Header.Get("Authorization"))
		status := upstream.status
		upstream.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (u *manageHealthUpstream) setStatus(status int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.status = status
}

func (u *manageHealthUpstream) callCount() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls
}

func (u *manageHealthUpstream) last(t *testing.T) (path, authorization string) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.paths) == 0 {
		t.Fatal("the health upstream received no request")
	}
	return u.paths[len(u.paths)-1], u.auth[len(u.auth)-1]
}

// manageStatusBody mirrors the status response; it is deliberately local so the test
// fails on behavior (a missing route) rather than on a missing type.
type manageStatusBody struct {
	Enabled   bool `json:"enabled"`
	Available bool `json:"available"`
}

func decodeManageStatus(t *testing.T, body string) manageStatusBody {
	t.Helper()
	var status manageStatusBody
	if err := json.Unmarshal([]byte(body), &status); err != nil {
		t.Fatalf("decode status %q: %v", body, err)
	}
	return status
}

func TestManageStatusDisabled(t *testing.T) {
	upstream := newManageHealthUpstream(t, http.StatusOK)
	ts := newTestServer(t, func(cfg *Config) {
		cfg.ManageEnabled = false
		cfg.HeadlampURL = upstream.server.URL
	})
	statusURL := ts.baseURL + "/api/v1/me/manage/status"

	t.Run("requires a session", func(t *testing.T) {
		resp, _ := doManageRequest(t, ts.client, statusURL, http.MethodGet, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
	})

	loginManageTestUser(t, ts)
	resp, body := doManageRequest(t, ts.client, statusURL, http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", contentType)
	}
	if cache := resp.Header.Get("Cache-Control"); !strings.Contains(cache, "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", cache)
	}
	status := decodeManageStatus(t, body)
	if status.Enabled || status.Available {
		t.Fatalf("status = %+v, want enabled=false available=false", status)
	}
	// A disabled deployment must not probe the sidecar at all.
	if calls := upstream.callCount(); calls != 0 {
		t.Fatalf("health upstream received %d requests on a disabled deployment, want 0", calls)
	}
}

func TestManageStatusChecksHealth(t *testing.T) {
	upstream := newManageHealthUpstream(t, http.StatusOK)
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.ManageEnabled = true
		cfg.HeadlampURL = upstream.server.URL
	}).testServer
	loginManageTestUser(t, ts)
	statusURL := ts.baseURL + "/api/v1/me/manage/status"

	resp, body := doManageRequest(t, ts.client, statusURL, http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	status := decodeManageStatus(t, body)
	if !status.Enabled || !status.Available {
		t.Fatalf("status = %+v, want enabled=true available=true", status)
	}
	if calls := upstream.callCount(); calls != 1 {
		t.Fatalf("health upstream calls = %d, want 1", calls)
	}
	path, authorization := upstream.last(t)
	if path != "/healthz" {
		t.Fatalf("health request path = %q, want /healthz", path)
	}
	if authorization != "" {
		t.Fatalf("health request carried Authorization: %q", authorization)
	}

	// A second request inside the cache window must reuse the cached result.
	resp, body = doManageRequest(t, ts.client, statusURL, http.MethodGet, nil)
	status = decodeManageStatus(t, body)
	if !status.Available {
		t.Fatalf("cached status = %+v, want available=true", status)
	}
	if calls := upstream.callCount(); calls != 1 {
		t.Fatalf("health upstream calls after a cached read = %d, want 1", calls)
	}

	// Past the 5-second TTL the check runs again and reports the new state, still with
	// HTTP 200 so the SPA can render its fallback instead of an error.
	base := time.Now()
	ts.server.now = func() time.Time { return base.Add(6 * time.Second) }
	upstream.setStatus(http.StatusServiceUnavailable)
	resp, body = doManageRequest(t, ts.client, statusURL, http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unhealthy status code = %d, want 200", resp.StatusCode)
	}
	status = decodeManageStatus(t, body)
	if !status.Enabled || status.Available {
		t.Fatalf("unhealthy status = %+v, want enabled=true available=false", status)
	}
	if calls := upstream.callCount(); calls != 2 {
		t.Fatalf("health upstream calls after the TTL = %d, want 2", calls)
	}
}

func TestManageStatusReportsUnhealthySidecar(t *testing.T) {
	upstream := newManageHealthUpstream(t, http.StatusInternalServerError)
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.ManageEnabled = true
		cfg.HeadlampURL = upstream.server.URL
	}).testServer
	loginManageTestUser(t, ts)

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/api/v1/me/manage/status", http.MethodGet, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 even when the sidecar is unhealthy", resp.StatusCode)
	}
	status := decodeManageStatus(t, body)
	if !status.Enabled || status.Available {
		t.Fatalf("status = %+v, want enabled=true available=false", status)
	}
}

func TestManageStatusTimesOutSlowHealthCheck(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) }) // registered last, so it runs before server.Close

	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.ManageEnabled = true
		cfg.HeadlampURL = server.URL
	}).testServer
	loginManageTestUser(t, ts)

	started := time.Now()
	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/api/v1/me/manage/status", http.MethodGet, nil)
	elapsed := time.Since(started)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	status := decodeManageStatus(t, body)
	if !status.Enabled || status.Available {
		t.Fatalf("status = %+v, want enabled=true available=false after the timeout", status)
	}
	if elapsed < 2*time.Second {
		t.Fatalf("health check returned after %s, want at least the 2s timeout", elapsed)
	}
}
