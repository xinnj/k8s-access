package portal

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func oidcMe(t *testing.T, ts *testServer) meResponse {
	t.Helper()
	resp := ts.doJSON(t, http.MethodGet, "/api/v1/me", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me status = %d", resp.StatusCode)
	}
	var me meResponse
	decodeJSON(t, resp, &me)
	return me
}

func TestOIDCFirstLoginCreatesUserAndAdminSession(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("sub-1", "alice@example.com", "Alice Example", "alice", []string{"k8s-access_admin"})
	ts := newOIDCTestServer(t, fake, caFile, nil)

	resp := ts.oidcLogin(t)
	_ = resp.Body.Close()
	if ts.csrfToken(t) == "" {
		t.Fatal("OIDC login did not set session cookies")
	}

	me := oidcMe(t, ts)
	if me.User.Email != "alice@example.com" || me.User.DisplayName != "Alice Example" {
		t.Fatalf("me user = %+v", me.User)
	}
	if me.AuthMethod != "oidc" {
		t.Fatalf("auth method = %q, want oidc", me.AuthMethod)
	}
	if !me.User.IsAdmin {
		t.Fatal("OIDC admin role did not produce an admin session")
	}

	admin := ts.doJSON(t, http.MethodGet, "/api/v1/admin/users", nil, "")
	if admin.StatusCode != http.StatusOK {
		t.Fatalf("admin users status = %d, want 200", admin.StatusCode)
	}
	_ = admin.Body.Close()

	user, err := ts.db.GetUserByEmail(context.Background(), "alice@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if user.IsAdmin {
		t.Fatal("OIDC login wrote the local admin flag")
	}
	identity, err := ts.db.GetIdentityForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("GetIdentityForUser: %v", err)
	}
	if identity.Issuer != fake.server.URL || identity.Subject != "sub-1" {
		t.Fatalf("identity = %+v", identity)
	}
}

func TestOIDCDisplayNameChangesOnlyAtLink(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("sub-2", "bob@example.com", "Bob One", "bob", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	resp := ts.oidcLogin(t)
	_ = resp.Body.Close()
	me := oidcMe(t, ts)
	if me.User.DisplayName != "Bob One" {
		t.Fatalf("first display name = %q", me.User.DisplayName)
	}

	fake.setIdentity("sub-2", "bob@example.com", "Bob Two", "bob", nil)
	resp = ts.oidcLogin(t)
	_ = resp.Body.Close()
	me = oidcMe(t, ts)
	if me.User.DisplayName != "Bob One" {
		t.Fatalf("display name changed on later login: %q", me.User.DisplayName)
	}

	user, err := ts.db.GetUserByEmail(context.Background(), "bob@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if user.IDPName == nil || *user.IDPName != "Bob Two" {
		t.Fatalf("idp_name = %v, want Bob Two", user.IDPName)
	}
}

func TestOIDCPreCreatedUserIsLinked(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("sub-3", "pre@example.com", "IdP Name", "pre", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	if _, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email:       "pre@example.com",
		DisplayName: "Local Name",
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	resp := ts.oidcLogin(t)
	_ = resp.Body.Close()
	me := oidcMe(t, ts)
	if me.User.DisplayName != "IdP Name" {
		t.Fatalf("display name = %q, want IdP Name", me.User.DisplayName)
	}

	user, err := ts.db.GetUserByEmail(context.Background(), "pre@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if _, err := ts.db.GetIdentityForUser(context.Background(), user.ID); err != nil {
		t.Fatalf("pre-created user was not linked: %v", err)
	}
}

func TestOIDCLinkConflictIsRejected(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("new-sub", "conflict@example.com", "Conflict User", "conflict", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	user, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email: "conflict@example.com",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := ts.db.CreateIdentity(context.Background(), user.ID, fake.server.URL, "old-sub"); err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}

	resp := ts.oidcLogin(t)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("link conflict status = %d, want 409", resp.StatusCode)
	}
	if ts.csrfToken(t) != "" {
		t.Fatal("link conflict created a session")
	}
}

func TestOIDCDisabledUserIsRejected(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("disabled-sub", "disabled@example.com", "Disabled User", "disabled", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	user, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email: "disabled@example.com",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := ts.db.CreateIdentity(context.Background(), user.ID, fake.server.URL, "disabled-sub"); err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}
	if err := ts.db.SetUserEnabled(context.Background(), user.ID, false); err != nil {
		t.Fatalf("SetUserEnabled: %v", err)
	}

	resp := ts.oidcLogin(t)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled user status = %d, want 403", resp.StatusCode)
	}
	if ts.csrfToken(t) != "" {
		t.Fatal("disabled user login created a session")
	}
}

func TestOIDCAdminRoleComesFromConfig(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("admin-sub", "admin@example.com", "Admin User", "admin", []string{"platform-admins"})
	ts := newOIDCTestServer(t, fake, caFile, func(cfg *Config) {
		cfg.OIDCAdminRole = "platform-admins"
	})

	resp := ts.oidcLogin(t)
	_ = resp.Body.Close()
	me := oidcMe(t, ts)
	if !me.User.IsAdmin {
		t.Fatal("configured admin role did not produce an admin session")
	}
	admin := ts.doJSON(t, http.MethodGet, "/api/v1/admin/users", nil, "")
	if admin.StatusCode != http.StatusOK {
		t.Fatalf("admin users status = %d, want 200", admin.StatusCode)
	}
	_ = admin.Body.Close()

	// The default role name must not grant admin when it is not configured.
	fake.setIdentity("admin-sub", "admin@example.com", "Admin User", "admin", []string{"k8s-access_admin"})
	resp = ts.oidcLogin(t)
	_ = resp.Body.Close()
	me = oidcMe(t, ts)
	if me.User.IsAdmin {
		t.Fatal("unconfigured k8s-access_admin role produced an admin session")
	}
	admin = ts.doJSON(t, http.MethodGet, "/api/v1/admin/users", nil, "")
	if admin.StatusCode != http.StatusForbidden {
		t.Fatalf("admin users with unconfigured role status = %d, want 403", admin.StatusCode)
	}
	_ = admin.Body.Close()
}

func TestOIDCStateMismatchIsRejected(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("state-sub", "state@example.com", "State User", "state", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	client := *ts.client
	client.Jar = jar
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}

	start := ts.baseURL + "/auth/oidc/start"
	resp, err := client.Get(start)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("start status = %d, want 302", resp.StatusCode)
	}

	callback := ts.baseURL + "/auth/callback?state=wrong&code=x"
	resp, err = client.Get(callback)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("state mismatch status = %d, want 400", resp.StatusCode)
	}
}

func TestOIDCBrowserLogoutRedirectsToProvider(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("logout-sub", "logout@example.com", "Logout User", "logout", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	resp := ts.oidcLogin(t)
	_ = resp.Body.Close()
	if ts.csrfToken(t) == "" {
		t.Fatal("OIDC login did not create a session")
	}

	logout, err := ts.client.Get(ts.baseURL + "/auth/logout")
	if err != nil {
		t.Fatalf("browser logout: %v", err)
	}
	_ = logout.Body.Close()
	if logout.Request.URL.Host != fake.serverURLHost() || logout.Request.URL.Path != "/logout" {
		t.Fatalf("logout final URL = %s, want the provider end-session endpoint", logout.Request.URL)
	}
	if got := logout.Request.URL.Query().Get("client_id"); got != "k8s-access" {
		t.Fatalf("client_id = %q, want k8s-access", got)
	}
	if got := logout.Request.URL.Query().Get("post_logout_redirect_uri"); got == "" {
		t.Fatal("post_logout_redirect_uri is missing")
	}

	me := ts.doJSON(t, http.MethodGet, "/api/v1/me", nil, "")
	if me.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me after logout status = %d, want 401", me.StatusCode)
	}
	_ = me.Body.Close()
}

func TestOIDCNonceMismatchIsRejected(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("nonce-sub", "nonce@example.com", "Nonce User", "nonce", nil)
	fake.mu.Lock()
	fake.badNonce = true
	fake.mu.Unlock()
	ts := newOIDCTestServer(t, fake, caFile, nil)

	resp := ts.oidcLogin(t)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("nonce mismatch status = %d, want 401", resp.StatusCode)
	}
	if ts.csrfToken(t) != "" {
		t.Fatal("nonce mismatch created a session")
	}
}

func TestOIDCMissingEmailIsRejected(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("no-email-sub", "", "No Email", "noemail", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	resp := ts.oidcLogin(t)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing email status = %d, want 403", resp.StatusCode)
	}
	if ts.csrfToken(t) != "" {
		t.Fatal("missing email created a session")
	}
}

func TestAccessTokenRoles(t *testing.T) {
	payload, err := json.Marshal(map[string]any{
		"realm_access": map[string]any{"roles": []string{"reader", "k8s-access_admin"}},
	})
	if err != nil {
		t.Fatalf("encode claims: %v", err)
	}
	token := "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
	roles := accessTokenRoles(token)
	if len(roles) != 2 || roles[1] != "k8s-access_admin" {
		t.Fatalf("roles = %v", roles)
	}
	if roles := accessTokenRoles("opaque-token"); roles != nil {
		t.Fatalf("opaque token roles = %v, want nil", roles)
	}
	if roles := accessTokenRoles("a.b"); roles != nil {
		t.Fatalf("malformed token roles = %v, want nil", roles)
	}
}

// oidcRedirectAfterLogin drives the start -> IdP -> callback chain without following
// the callback's final redirect, and returns the Location the portal chose.
func oidcRedirectAfterLogin(t *testing.T, ts *testServer, redirect string) string {
	t.Helper()
	client := *ts.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	start := ts.baseURL + "/auth/oidc/start"
	if redirect != "" {
		start += "?redirect=" + url.QueryEscape(redirect)
	}
	resp, err := client.Get(start)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("start status = %d, want 302", resp.StatusCode)
	}
	idp := resp.Header.Get("Location")
	resp, err = client.Get(idp)
	if err != nil {
		t.Fatalf("idp: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("idp status = %d, want 302", resp.StatusCode)
	}
	callback := resp.Header.Get("Location")
	resp, err = client.Get(callback)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("callback status = %d, want 303", resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

func TestOIDCReturnsToThePreLoginRoute(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("return-sub", "return@example.com", "Return User", "return", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	target := "/k8s-access/#/cluster/c1/manage"
	if got := oidcRedirectAfterLogin(t, ts, target); got != target {
		t.Fatalf("redirect = %q, want %q", got, target)
	}
}

func TestOIDCRejectsForeignRedirectTargets(t *testing.T) {
	fake, caFile := newFakeOIDC(t, "k8s-access")
	fake.setIdentity("safe-sub", "safe@example.com", "Safe User", "safe", nil)
	ts := newOIDCTestServer(t, fake, caFile, nil)

	for _, target := range []string{
		"https://evil.example/",
		"//evil.example/",
		"/other",
		"",
	} {
		if got := oidcRedirectAfterLogin(t, ts, target); got != "/k8s-access/" {
			t.Errorf("redirect for %q = %q, want /k8s-access/", target, got)
		}
	}
}
