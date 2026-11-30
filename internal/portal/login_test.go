package portal

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoginAndMe(t *testing.T) {
	ts := newTestServer(t, nil)
	ts.clearMustChange(t, ts.cfg.DefaultAdminEmail)

	resp, login := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", resp.StatusCode)
	}
	if login.User.Email != ts.cfg.DefaultAdminEmail || !login.User.IsAdmin {
		t.Fatalf("login user = %+v", login.User)
	}
	if login.CSRFToken == "" {
		t.Fatal("login returned no CSRF token")
	}

	meResp := ts.doJSON(t, http.MethodGet, "/api/v1/me", nil, "")
	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("me status = %d, want 200", meResp.StatusCode)
	}
	var me meResponse
	decodeJSON(t, meResp, &me)
	if me.User.ID != login.User.ID {
		t.Fatalf("me user = %+v, login user = %+v", me.User, login.User)
	}
	if len(me.Groups) != 0 {
		t.Fatalf("me groups = %v, want empty", me.Groups)
	}

	// A fresh client has no session cookie.
	jar, _ := cookiejar.New(nil)
	fresh := *ts.client
	fresh.Jar = jar
	req, _ := http.NewRequest(http.MethodGet, ts.baseURL+"/api/v1/me", nil)
	resp2, err := fresh.Do(req)
	if err != nil {
		t.Fatalf("fresh me: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("fresh me status = %d, want 401", resp2.StatusCode)
	}
}

func TestLoginWrongPasswordAndRateLimit(t *testing.T) {
	ts := newTestServer(t, nil)
	ts.clearMustChange(t, ts.cfg.DefaultAdminEmail)

	for i := 0; i < ts.cfg.LoginRateLimit; i++ {
		resp, _ := ts.login(t, ts.cfg.DefaultAdminEmail, "wrong-password")
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}

	resp, _ := ts.login(t, ts.cfg.DefaultAdminEmail, "wrong-password")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("blocked attempt status = %d, want 429", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// Even the correct password is blocked during the window.
	resp, _ = ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("correct password during block status = %d, want 429", resp.StatusCode)
	}
	_ = resp.Body.Close()
}

func TestCSRFRequired(t *testing.T) {
	ts := newTestServer(t, nil)
	ts.clearMustChange(t, ts.cfg.DefaultAdminEmail)
	resp, login := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	without := ts.doJSON(t, http.MethodPost, "/api/v1/admin/groups", map[string]string{"name": "payment"}, "")
	if without.StatusCode != http.StatusForbidden {
		t.Fatalf("group create without CSRF status = %d, want 403", without.StatusCode)
	}
	_ = without.Body.Close()

	with := ts.doJSON(t, http.MethodPost, "/api/v1/admin/groups", map[string]string{"name": "payment"}, login.CSRFToken)
	if with.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(with.Body)
		t.Fatalf("group create with CSRF status = %d, body = %s", with.StatusCode, body)
	}
	_ = with.Body.Close()
}

func TestLogout(t *testing.T) {
	ts := newTestServer(t, nil)
	ts.clearMustChange(t, ts.cfg.DefaultAdminEmail)
	resp, login := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	logout := ts.doJSON(t, http.MethodPost, "/auth/logout", nil, login.CSRFToken)
	if logout.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", logout.StatusCode)
	}
	_ = logout.Body.Close()

	me := ts.doJSON(t, http.MethodGet, "/api/v1/me", nil, "")
	if me.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me after logout status = %d, want 401", me.StatusCode)
	}
	_ = me.Body.Close()
}

func TestMustChangePasswordFlow(t *testing.T) {
	ts := newTestServer(t, nil)
	// The bootstrap admin starts with must_change_password = true.

	resp, login := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if !login.User.MustChangePassword {
		t.Fatal("login user does not require a password change")
	}

	me := ts.doJSON(t, http.MethodGet, "/api/v1/me", nil, "")
	if me.StatusCode != http.StatusOK {
		t.Fatalf("me status = %d, want 200", me.StatusCode)
	}
	_ = me.Body.Close()

	blocked := ts.doJSON(t, http.MethodGet, "/api/v1/admin/users", nil, "")
	if blocked.StatusCode != http.StatusForbidden {
		t.Fatalf("admin users before password change status = %d, want 403", blocked.StatusCode)
	}
	_ = blocked.Body.Close()

	const newPassword = "new-password-123456"
	change := ts.doJSON(t, http.MethodPost, "/api/v1/me/password", map[string]string{
		"current_password": ts.cfg.DefaultAdminPassword,
		"new_password":     newPassword,
	}, login.CSRFToken)
	if change.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(change.Body)
		t.Fatalf("password change status = %d, body = %s", change.StatusCode, body)
	}
	_ = change.Body.Close()

	// The password change deletes all sessions.
	afterChange := ts.doJSON(t, http.MethodGet, "/api/v1/me", nil, "")
	if afterChange.StatusCode != http.StatusUnauthorized {
		t.Fatalf("me after password change status = %d, want 401", afterChange.StatusCode)
	}
	_ = afterChange.Body.Close()

	resp, login = ts.login(t, ts.cfg.DefaultAdminEmail, newPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login with new password status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	if login.User.MustChangePassword {
		t.Fatal("new login still requires a password change")
	}

	users := ts.doJSON(t, http.MethodGet, "/api/v1/admin/users", nil, "")
	if users.StatusCode != http.StatusOK {
		t.Fatalf("admin users after password change status = %d", users.StatusCode)
	}
	_ = users.Body.Close()
}

func TestLocalLoginDisabledWhenOIDCEnabled(t *testing.T) {
	ts := newTestServer(t, func(cfg *Config) {
		cfg.OIDCEnabled = true
	})

	resp, _ := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("login with local auth disabled status = %d, want 403", resp.StatusCode)
	}
	_ = resp.Body.Close()

	user, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("default admin was not created: %v", err)
	}
	if !user.IsAdmin {
		t.Fatal("dormant default admin is not an admin")
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	ts := newTestServer(t, func(cfg *Config) {
		cfg.CookieSecure = true
	})
	ts.clearMustChange(t, ts.cfg.DefaultAdminEmail)

	body := strings.NewReader(`{"email":"` + ts.cfg.DefaultAdminEmail + `","password":"` + ts.cfg.DefaultAdminPassword + `"}`)
	req := httptest.NewRequest(http.MethodPost, ts.cfg.BasePath+"/auth/login", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	var session, csrf *http.Cookie
	for _, cookie := range cookies {
		switch cookie.Name {
		case sessionCookieName:
			session = cookie
		case csrfCookieName:
			csrf = cookie
		}
	}
	if session == nil || csrf == nil {
		t.Fatalf("cookies = %+v, want session and csrf", cookies)
	}
	if !session.HttpOnly || !session.Secure || session.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie = %+v", session)
	}
	if session.Path != ts.cfg.BasePath {
		t.Fatalf("session cookie path = %q, want %q", session.Path, ts.cfg.BasePath)
	}
	if csrf.HttpOnly || !csrf.Secure || csrf.SameSite != http.SameSiteLaxMode {
		t.Fatalf("csrf cookie = %+v", csrf)
	}
	if csrf.Path != ts.cfg.BasePath {
		t.Fatalf("csrf cookie path = %q, want %q", csrf.Path, ts.cfg.BasePath)
	}
}

func TestExpiredSessionIsRejected(t *testing.T) {
	ts := newTestServer(t, nil)
	ts.clearMustChange(t, ts.cfg.DefaultAdminEmail)

	resp, _ := ts.login(t, ts.cfg.DefaultAdminEmail, ts.cfg.DefaultAdminPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	ts.server.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	me := ts.doJSON(t, http.MethodGet, "/api/v1/me", nil, "")
	if me.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired session status = %d, want 401", me.StatusCode)
	}
	_ = me.Body.Close()
}
