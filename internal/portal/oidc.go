package portal

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
	"golang.org/x/oauth2"
)

const (
	oidcStateCookieName    = "k8s_access_oidc_state"
	oidcNonceCookieName    = "k8s_access_oidc_nonce"
	oidcVerifierCookieName = "k8s_access_oidc_verifier"
	oidcRedirectCookieName = "k8s_access_oidc_redirect"
	oidcCookieTTL          = 10 * time.Minute
	oidcMaxRedirectLength  = 2048
)

var (
	errOIDCUserDisabled = errors.New("user is disabled")
	errOIDCLinkConflict = errors.New("local user is already linked to another identity")
)

type oidcClaims struct {
	Email             string `json:"email"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
	RealmAccess       struct {
		Roles []string `json:"roles"`
	} `json:"realm_access"`
}

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.OIDCEnabled {
		http.NotFound(w, r)
		return
	}

	provider, _, err := s.getOIDCProvider(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "SSO is unavailable")
		return
	}

	state, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not start login")
		return
	}
	nonce, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not start login")
		return
	}
	verifier := oauth2.GenerateVerifier()

	s.setOIDCCookie(w, oidcStateCookieName, state)
	s.setOIDCCookie(w, oidcNonceCookieName, nonce)
	s.setOIDCCookie(w, oidcVerifierCookieName, verifier)
	// Remember where the browser was before the session expired. The value is
	// escaped because a portal URL can contain a query or fragment.
	s.setOIDCCookie(w, oidcRedirectCookieName, url.QueryEscape(s.safeOIDCRedirect(r.URL.Query().Get("redirect"))))

	authURL := s.oauth2Config(provider).AuthCodeURL(
		state,
		oauth2.S256ChallengeOption(verifier),
		oidc.Nonce(nonce),
	)
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.OIDCEnabled {
		http.NotFound(w, r)
		return
	}

	stateCookie, stateErr := r.Cookie(oidcStateCookieName)
	nonceCookie, nonceErr := r.Cookie(oidcNonceCookieName)
	verifierCookie, verifierErr := r.Cookie(oidcVerifierCookieName)
	s.clearOIDCCookies(w)
	if stateErr != nil || nonceErr != nil || verifierErr != nil {
		writeError(w, http.StatusBadRequest, "login state is missing or expired")
		return
	}
	if !auth.ConstantTimeEqual(stateCookie.Value, r.URL.Query().Get("state")) {
		writeError(w, http.StatusBadRequest, "login state does not match")
		return
	}
	if errorCode := r.URL.Query().Get("error"); errorCode != "" {
		writeError(w, http.StatusForbidden, "SSO login was not completed")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		writeError(w, http.StatusBadRequest, "authorization code is missing")
		return
	}

	provider, verifier, err := s.getOIDCProvider(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "SSO is unavailable")
		return
	}
	httpClient, err := s.oidcHTTPClient()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "SSO is unavailable")
		return
	}
	ctx := oidc.ClientContext(r.Context(), httpClient)

	token, err := s.oauth2Config(provider).Exchange(ctx, code, oauth2.VerifierOption(verifierCookie.Value))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "SSO login failed")
		return
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		writeError(w, http.StatusUnauthorized, "SSO login did not return an ID token")
		return
	}
	idToken, err := verifier.Verify(ctx, rawIDToken)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "SSO token is invalid")
		return
	}
	if !auth.ConstantTimeEqual(idToken.Nonce, nonceCookie.Value) {
		writeError(w, http.StatusUnauthorized, "SSO token nonce does not match")
		return
	}

	var claims oidcClaims
	if err := idToken.Claims(&claims); err != nil {
		writeError(w, http.StatusUnauthorized, "SSO claims are invalid")
		return
	}
	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if email == "" {
		writeError(w, http.StatusForbidden, "SSO account has no email")
		return
	}
	displayName := displayNameFromClaims(claims, email)
	roles := accessTokenRoles(token.AccessToken)
	if len(roles) == 0 {
		// Not every provider puts realm roles in the access token; fall back to the ID
		// token claims when the access token is opaque or carries none.
		roles = claims.RealmAccess.Roles
	}
	isAdmin := containsString(roles, s.cfg.OIDCAdminRole)

	user, err := s.resolveOIDCUser(r.Context(), idToken.Issuer, idToken.Subject, email, displayName)
	if err != nil {
		switch {
		case errors.Is(err, errOIDCUserDisabled):
			writeError(w, http.StatusForbidden, "user is disabled")
		case errors.Is(err, errOIDCLinkConflict):
			writeError(w, http.StatusConflict, "local user is already linked to another identity")
		default:
			writeError(w, http.StatusInternalServerError, "could not resolve SSO user")
		}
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
	session, err := s.db.CreateSession(r.Context(), user.ID, auth.HashToken(sessionToken), "oidc", expires, isAdmin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session")
		return
	}
	if err := s.db.RecordLogin(r.Context(), user.ID, s.now()); err != nil {
		_ = s.db.DeleteSession(r.Context(), session.ID)
		writeError(w, http.StatusInternalServerError, "could not record login")
		return
	}

	s.setAuthCookies(w, sessionToken, csrfToken, expires)
	redirect := s.cfg.BasePath + "/"
	if redirectCookie, err := r.Cookie(oidcRedirectCookieName); err == nil {
		if value, decodeErr := url.QueryUnescape(redirectCookie.Value); decodeErr == nil {
			redirect = s.safeOIDCRedirect(value)
		}
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func (s *Server) resolveOIDCUser(ctx context.Context, issuer, subject, email, displayName string) (*store.User, error) {
	user, err := s.db.GetUserByIdentity(ctx, issuer, subject)
	if err == nil {
		if !user.Enabled {
			return nil, errOIDCUserDisabled
		}
		if displayName != "" {
			if err := s.db.UpdateUserProfile(ctx, user.ID, user.DisplayName, &displayName); err != nil {
				return nil, err
			}
			user.IDPName = &displayName
		}
		return user, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	user, err = s.db.GetUserByEmail(ctx, email)
	switch {
	case err == nil:
		if !user.Enabled {
			return nil, errOIDCUserDisabled
		}
		if _, err := s.db.GetIdentityForUser(ctx, user.ID); err == nil {
			return nil, errOIDCLinkConflict
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if _, err := s.db.CreateIdentity(ctx, user.ID, issuer, subject); err != nil {
			if isUniqueViolation(err) {
				return nil, errOIDCLinkConflict
			}
			return nil, err
		}
		if displayName != "" {
			if err := s.db.UpdateUserProfile(ctx, user.ID, displayName, &displayName); err != nil {
				return nil, err
			}
			user.DisplayName = displayName
			user.IDPName = &displayName
		}
		return user, nil
	case errors.Is(err, store.ErrNotFound):
		created, err := s.db.CreateUser(ctx, store.CreateUserParams{
			Email:       email,
			DisplayName: displayName,
		})
		if err != nil {
			return nil, err
		}
		if _, err := s.db.CreateIdentity(ctx, created.ID, issuer, subject); err != nil {
			if isUniqueViolation(err) {
				return nil, errOIDCLinkConflict
			}
			return nil, err
		}
		if displayName != "" {
			created.IDPName = &displayName
		}
		return created, nil
	default:
		return nil, err
	}
}

// accessTokenRoles reads realm roles from the access token. Keycloak's default roles
// client scope adds realm_access.roles to the access token only, not the ID token. The
// token was received directly from the token endpoint over the authenticated TLS
// connection, so its payload is trusted without a separate signature check.
func accessTokenRoles(token string) []string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims oidcClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil
	}
	return claims.RealmAccess.Roles
}

func displayNameFromClaims(claims oidcClaims, email string) string {
	if name := strings.TrimSpace(claims.Name); name != "" {
		return name
	}
	if name := strings.TrimSpace(claims.PreferredUsername); name != "" {
		return name
	}
	if at := strings.IndexByte(email, '@'); at > 0 {
		return email[:at]
	}
	return email
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func (s *Server) getOIDCProvider(ctx context.Context) (*oidc.Provider, *oidc.IDTokenVerifier, error) {
	if !s.cfg.OIDCEnabled {
		return nil, nil, errors.New("OIDC is not enabled")
	}
	s.oidcMu.Lock()
	defer s.oidcMu.Unlock()
	if s.oidcProvider != nil {
		return s.oidcProvider, s.oidcVerifier, nil
	}

	client, err := s.oidcHTTPClient()
	if err != nil {
		return nil, nil, err
	}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, client), s.cfg.OIDCIssuerURL)
	if err != nil {
		return nil, nil, fmt.Errorf("discover OIDC provider: %w", err)
	}
	s.oidcProvider = provider
	s.oidcVerifier = provider.Verifier(&oidc.Config{ClientID: s.cfg.OIDCClientID})
	return s.oidcProvider, s.oidcVerifier, nil
}

func (s *Server) oidcHTTPClient() (*http.Client, error) {
	if s.cfg.OIDCCAFile == "" {
		return &http.Client{Timeout: 10 * time.Second}, nil
	}
	pem, err := os.ReadFile(s.cfg.OIDCCAFile)
	if err != nil {
		return nil, fmt.Errorf("read OIDC CA file: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("OIDC CA file contains no certificates")
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				MinVersion: tls.VersionTLS12,
			},
		},
	}, nil
}

func (s *Server) oauth2Config(provider *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     s.cfg.OIDCClientID,
		ClientSecret: s.cfg.OIDCClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  s.cfg.OIDCRedirectURL,
		Scopes:       s.cfg.OIDCScopes,
	}
}

func (s *Server) setOIDCCookie(w http.ResponseWriter, name, value string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     s.cfg.BasePath,
		Expires:  s.now().Add(oidcCookieTTL),
		MaxAge:   int(oidcCookieTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearOIDCCookies(w http.ResponseWriter) {
	for _, name := range []string{oidcStateCookieName, oidcNonceCookieName, oidcVerifierCookieName, oidcRedirectCookieName} {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     s.cfg.BasePath,
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   s.cfg.CookieSecure,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

// safeOIDCRedirect returns a local portal URL to resume after SSO, or the portal
// root. It rejects absolute, protocol-relative and out-of-base paths so a crafted
// login link cannot turn the callback into an open redirect.
func (s *Server) safeOIDCRedirect(value string) string {
	fallback := s.cfg.BasePath + "/"
	value = strings.TrimSpace(value)
	if value == "" || len(value) > oidcMaxRedirectLength {
		return fallback
	}
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
		return fallback
	}
	base := strings.TrimRight(s.cfg.BasePath, "/")
	if base == "" {
		return value
	}
	if value == base || strings.HasPrefix(value, base+"/") || strings.HasPrefix(value, base+"?") || strings.HasPrefix(value, base+"#") {
		return value
	}
	return fallback
}

func (s *Server) handleBrowserLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		if session, err := s.db.GetSessionByHash(r.Context(), auth.HashToken(cookie.Value)); err == nil {
			_ = s.db.DeleteSession(r.Context(), session.ID)
		}
	}
	s.clearAuthCookies(w)
	s.clearOIDCCookies(w)

	redirectTo := s.cfg.BasePath + "/"
	if !s.cfg.OIDCEnabled {
		http.Redirect(w, r, redirectTo, http.StatusSeeOther)
		return
	}
	provider, _, err := s.getOIDCProvider(r.Context())
	if err != nil {
		http.Redirect(w, r, redirectTo, http.StatusSeeOther)
		return
	}
	var claims struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
	}
	_ = provider.Claims(&claims)
	if claims.EndSessionEndpoint == "" {
		if s.cfg.OIDCPostLogoutRedirectURL != "" {
			redirectTo = s.cfg.OIDCPostLogoutRedirectURL
		}
		http.Redirect(w, r, redirectTo, http.StatusSeeOther)
		return
	}
	query := url.Values{}
	query.Set("client_id", s.cfg.OIDCClientID)
	if s.cfg.OIDCPostLogoutRedirectURL != "" {
		query.Set("post_logout_redirect_uri", s.cfg.OIDCPostLogoutRedirectURL)
	}
	http.Redirect(w, r, claims.EndSessionEndpoint+"?"+query.Encode(), http.StatusSeeOther)
}
