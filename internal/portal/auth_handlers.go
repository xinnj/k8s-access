package portal

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
)

type contextKey int

const (
	userContextKey contextKey = iota
	sessionContextKey
)

// requireAuth guards the portal API. Mutations must carry the double-submit
// X-CSRF-Token header.
func (s *Server) requireAuth(next http.HandlerFunc) http.Handler {
	return s.requireSession(next, true)
}

// requireManage guards the Manage proxy. Headlamp's frontend cannot send the portal
// CSRF header, so cross-origin mutations are rejected by the Origin / Sec-Fetch-Site
// checks in handleManageProxy instead (D121).
func (s *Server) requireManage(next http.HandlerFunc) http.Handler {
	return s.requireSession(next, false)
}

func (s *Server) requireSession(next http.HandlerFunc, checkCSRF bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, session, ok := s.authenticate(r)
		if !ok {
			s.writeSessionFailure(w, r, http.StatusUnauthorized, "authentication required")
			return
		}
		// must_change_password is a local-password concern. An OIDC session has no
		// local password to change, so it must not be blocked by it.
		if user.MustChangePassword && session.AuthMethod == "local" && !allowedDuringPasswordChange(r) {
			s.writeSessionFailure(w, r, http.StatusForbidden, "password change required")
			return
		}
		if checkCSRF && isStateChanging(r.Method) && !s.validCSRF(r) {
			writeError(w, http.StatusForbidden, "invalid CSRF token")
			return
		}
		ctx := context.WithValue(r.Context(), userContextKey, user)
		ctx = context.WithValue(ctx, sessionContextKey, session)
		next(w, r.WithContext(ctx))
	})
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.Handler {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		user := userFrom(r.Context())
		session := sessionFrom(r.Context())
		if user == nil || !s.effectiveAdmin(user, session) {
			writeError(w, http.StatusForbidden, "admin required")
			return
		}
		next(w, r)
	})
}

func (s *Server) effectiveAdmin(user *store.User, session *store.Session) bool {
	if session != nil && session.AuthMethod == "oidc" {
		return session.IsAdmin
	}
	return user.IsAdmin
}

func (s *Server) authenticate(r *http.Request) (*store.User, *store.Session, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil, nil, false
	}

	ctx := r.Context()
	session, err := s.db.GetSessionByHash(ctx, auth.HashToken(cookie.Value))
	if err != nil {
		return nil, nil, false
	}
	if !session.ExpiresAt.After(s.now()) {
		_ = s.db.DeleteSession(ctx, session.ID)
		return nil, nil, false
	}
	user, err := s.db.GetUserByID(ctx, session.UserID)
	if err != nil || !user.Enabled {
		return nil, nil, false
	}
	return user, session, true
}

func (s *Server) validCSRF(r *http.Request) bool {
	cookie, err := r.Cookie(csrfCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	header := r.Header.Get(csrfHeaderName)
	return header != "" && auth.ConstantTimeEqual(cookie.Value, header)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.LocalLoginMode() == LocalLoginDisabled {
		writeError(w, http.StatusForbidden, "local login is disabled")
		return
	}

	var request loginRequest
	if !readJSON(w, r, &request) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(request.Email))
	key := email + "|" + clientIP(r)
	if !s.limiter.Allow(key) {
		writeError(w, http.StatusTooManyRequests, "too many login attempts")
		return
	}

	user, err := s.db.GetUserByEmail(r.Context(), email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.limiter.Fail(key)
			writeError(w, http.StatusUnauthorized, "invalid email or password")
			return
		}
		writeError(w, http.StatusInternalServerError, "authentication unavailable")
		return
	}
	if !user.Enabled || user.PasswordHash == nil {
		s.limiter.Fail(key)
		writeError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}

	ok, err := s.hasher.Verify(request.Password, *user.PasswordHash)
	if err != nil || !ok {
		s.limiter.Fail(key)
		writeError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	sessionToken, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session")
		return
	}
	csrfToken, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session")
		return
	}

	expires := s.now().Add(s.cfg.SessionTTL)
	session, err := s.db.CreateSession(r.Context(), user.ID, auth.HashToken(sessionToken), "local", expires, user.IsAdmin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session")
		return
	}
	if err := s.db.RecordLogin(r.Context(), user.ID, s.now()); err != nil {
		_ = s.db.DeleteSession(r.Context(), session.ID)
		writeError(w, http.StatusInternalServerError, "could not record login")
		return
	}

	s.limiter.Reset(key)
	s.audit(r.Context(), "auth.login", "user", user.ID.String(), map[string]any{"method": "local"})
	s.setAuthCookies(w, sessionToken, csrfToken, expires)
	writeJSON(w, http.StatusOK, loginResponse{
		User:      userToResponse(user),
		CSRFToken: csrfToken,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if session := sessionFrom(r.Context()); session != nil {
		_ = s.db.DeleteSession(r.Context(), session.ID)
	}
	if user := userFrom(r.Context()); user != nil {
		s.audit(r.Context(), "auth.logout", "user", user.ID.String(), nil)
	}
	s.clearAuthCookies(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	session := sessionFrom(r.Context())
	groups, err := s.db.ListUserGroups(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load groups")
		return
	}
	writeJSON(w, http.StatusOK, meResponse{
		User:       userToResponseWithAdmin(user, s.effectiveAdmin(user, session)),
		Groups:     groups,
		AuthMethod: session.AuthMethod,
	})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var request struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !readJSON(w, r, &request) {
		return
	}

	user := userFrom(r.Context())
	if user.PasswordHash == nil {
		writeError(w, http.StatusBadRequest, "current password is incorrect")
		return
	}
	ok, err := s.hasher.Verify(request.CurrentPassword, *user.PasswordHash)
	if err != nil || !ok {
		writeError(w, http.StatusBadRequest, "current password is incorrect")
		return
	}

	hash, err := s.hasher.Hash(request.NewPassword)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.SetUserPasswordHash(r.Context(), user.ID, &hash, false); err != nil {
		writeError(w, http.StatusInternalServerError, "could not change password")
		return
	}
	if err := s.db.DeleteSessionsForUser(r.Context(), user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "could not clear sessions")
		return
	}
	s.audit(r.Context(), "user.password_change", "user", user.ID.String(), nil)
	s.clearAuthCookies(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setAuthCookies(w http.ResponseWriter, sessionToken, csrfToken string, expires time.Time) {
	maxAge := int(time.Until(expires).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sessionToken,
		Path:     s.cfg.BasePath,
		Expires:  expires,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    csrfToken,
		Path:     s.cfg.BasePath,
		Expires:  expires,
		MaxAge:   maxAge,
		HttpOnly: false,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearAuthCookies(w http.ResponseWriter) {
	for _, name := range []string{sessionCookieName, csrfCookieName} {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     s.cfg.BasePath,
			MaxAge:   -1,
			HttpOnly: name == sessionCookieName,
			Secure:   s.cfg.CookieSecure,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func allowedDuringPasswordChange(r *http.Request) bool {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/api/v1/me"):
		return true
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/api/v1/me/password"):
		return true
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/auth/logout"):
		return true
	default:
		return false
	}
}

func isStateChanging(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

func userFrom(ctx context.Context) *store.User {
	user, _ := ctx.Value(userContextKey).(*store.User)
	return user
}

func sessionFrom(ctx context.Context) *store.Session {
	session, _ := ctx.Value(sessionContextKey).(*store.Session)
	return session
}
