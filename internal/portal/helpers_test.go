package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

type testServer struct {
	server  *Server
	http    *httptest.Server
	client  *http.Client
	db      *store.DB
	cfg     Config
	baseURL string
}

func testConfig() Config {
	cfg := DefaultConfig()
	cfg.BasePath = "/k8s-access"
	cfg.PublicURL = "https://platform.example"
	cfg.DatabaseURL = "postgres://test"
	cfg.CookieSecure = false
	cfg.SessionTTL = time.Hour
	cfg.LoginRateLimit = 3
	cfg.LoginRateWindow = time.Minute
	cfg.PasswordParams = auth.Params{
		Memory:      8 * 1024,
		Iterations:  1,
		Parallelism: 1,
		SaltLength:  16,
		KeyLength:   32,
	}
	cfg.DefaultAdminEmail = "admin@example.com"
	cfg.DefaultAdminPassword = "initial-password-123"
	return cfg
}

func newTestServer(t *testing.T, mutate func(*Config)) *testServer {
	t.Helper()

	db := testdb.New(t)
	cfg := testConfig()
	if mutate != nil {
		mutate(&cfg)
	}

	server := New(db, cfg)
	if err := server.BootstrapDefaultAdmin(context.Background()); err != nil {
		t.Fatalf("BootstrapDefaultAdmin: %v", err)
	}

	ts := httptest.NewServer(server.Handler())
	t.Cleanup(ts.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	client := ts.Client()
	client.Jar = jar

	return &testServer{
		server:  server,
		http:    ts,
		client:  client,
		db:      db,
		cfg:     cfg,
		baseURL: ts.URL + cfg.BasePath,
	}
}

// clearMustChange keeps the existing password but clears the forced-change flag.
func (ts *testServer) clearMustChange(t *testing.T, email string) {
	t.Helper()
	user, err := ts.db.GetUserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("GetUserByEmail(%s): %v", email, err)
	}
	if user.PasswordHash == nil {
		t.Fatalf("user %s has no password hash", email)
	}
	if err := ts.db.SetUserPasswordHash(context.Background(), user.ID, user.PasswordHash, false); err != nil {
		t.Fatalf("clear MustChangePassword: %v", err)
	}
}

func (ts *testServer) doJSON(t *testing.T, method, path string, body any, csrf string) *http.Response {
	t.Helper()

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode request: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequest(method, ts.baseURL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set(csrfHeaderName, csrf)
	}

	resp, err := ts.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func (ts *testServer) login(t *testing.T, email, password string) (*http.Response, loginResponse) {
	t.Helper()

	resp := ts.doJSON(t, http.MethodPost, "/auth/login", loginRequest{
		Email:    email,
		Password: password,
	}, "")
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read login response: %v", err)
	}
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))

	var result loginResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatalf("decode login response %q: %v", body, err)
		}
	}
	return resp, result
}

func decodeJSON(t *testing.T, resp *http.Response, target any) {
	t.Helper()
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		t.Fatalf("decode response: %v", err)
	}
}

func newOIDCTestServer(t *testing.T, fake *fakeOIDC, caFile string, mutate func(*Config)) *testServer {
	t.Helper()

	db := testdb.New(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	portalURL := "http://" + listener.Addr().String()

	cfg := testConfig()
	cfg.OIDCEnabled = true
	cfg.OIDCIssuerURL = fake.server.URL
	cfg.OIDCClientID = fake.clientID
	cfg.OIDCClientSecret = "client-secret"
	cfg.OIDCRedirectURL = portalURL + cfg.BasePath + "/auth/callback"
	cfg.OIDCPostLogoutRedirectURL = portalURL + cfg.BasePath + "/"
	cfg.OIDCCAFile = caFile
	cfg.OIDCAdminRole = "k8s-access_admin"
	cfg.CookieSecure = false
	if mutate != nil {
		mutate(&cfg)
	}

	server := New(db, cfg)
	if err := server.BootstrapDefaultAdmin(context.Background()); err != nil {
		t.Fatalf("BootstrapDefaultAdmin: %v", err)
	}

	ts := &httptest.Server{
		Listener: listener,
		Config:   &http.Server{Handler: server.Handler()},
	}
	ts.Start()
	t.Cleanup(ts.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	client := fake.server.Client()
	client.Jar = jar

	return &testServer{
		server:  server,
		http:    ts,
		client:  client,
		db:      db,
		cfg:     cfg,
		baseURL: portalURL + cfg.BasePath,
	}
}

func (ts *testServer) oidcLogin(t *testing.T) *http.Response {
	t.Helper()
	resp, err := ts.client.Get(ts.baseURL + "/auth/oidc/start")
	if err != nil {
		t.Fatalf("OIDC login: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read OIDC login response: %v", err)
	}
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp
}

func (ts *testServer) csrfToken(t *testing.T) string {
	t.Helper()
	u, err := url.Parse(ts.baseURL)
	if err != nil {
		t.Fatalf("parse base URL: %v", err)
	}
	for _, cookie := range ts.client.Jar.Cookies(u) {
		if cookie.Name == csrfCookieName {
			return cookie.Value
		}
	}
	return ""
}
