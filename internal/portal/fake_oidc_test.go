package portal

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// fakeOIDC is a small OIDC issuer for tests. It serves discovery, a JWKS, an
// authorization endpoint and a token endpoint, and signs RS256 ID tokens.
type fakeOIDC struct {
	server   *httptest.Server
	clientID string
	signer   jose.Signer
	jwk      jose.JSONWebKey

	mu        sync.Mutex
	sub       string
	email     string
	name      string
	username  string
	roles     []string
	nonce     string
	challenge string
	code      string
	badNonce  bool
}

func newFakeOIDC(t *testing.T, clientID string) (*fakeOIDC, string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	jwk := jose.JSONWebKey{
		Key:       key,
		KeyID:     "test-key",
		Algorithm: string(jose.RS256),
		Use:       "sig",
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: jwk},
		(&jose.SignerOptions{}).WithHeader("kid", "test-key").WithType("JWT"),
	)
	if err != nil {
		t.Fatalf("create signer: %v", err)
	}

	fake := &fakeOIDC{clientID: clientID, signer: signer, jwk: jwk}
	fake.server = httptest.NewTLSServer(http.HandlerFunc(fake.handle))
	t.Cleanup(fake.server.Close)

	caFile := filepath.Join(t.TempDir(), "oidc-ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: fake.server.Certificate().Raw,
	})
	if err := os.WriteFile(caFile, certPEM, 0o600); err != nil {
		t.Fatalf("write fake OIDC CA: %v", err)
	}
	return fake, caFile
}

func (f *fakeOIDC) setIdentity(sub, email, name, username string, roles []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sub = sub
	f.email = email
	f.name = name
	f.username = username
	f.roles = append([]string(nil), roles...)
}

func (f *fakeOIDC) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		writeFakeJSON(w, map[string]any{
			"issuer":                                f.server.URL,
			"authorization_endpoint":                f.server.URL + "/auth",
			"token_endpoint":                        f.server.URL + "/token",
			"jwks_uri":                              f.server.URL + "/jwks",
			"end_session_endpoint":                  f.server.URL + "/logout",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	case "/jwks":
		writeFakeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{f.jwk.Public()}})
	case "/auth":
		f.authorize(w, r)
	case "/token":
		f.token(w, r)
	case "/logout":
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeOIDC) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if query.Get("client_id") != f.clientID {
		http.Error(w, "wrong client_id", http.StatusBadRequest)
		return
	}
	redirectURI := query.Get("redirect_uri")
	if redirectURI == "" {
		http.Error(w, "missing redirect_uri", http.StatusBadRequest)
		return
	}
	nonce := query.Get("nonce")
	challenge := query.Get("code_challenge")
	if query.Get("code_challenge_method") != "S256" || challenge == "" {
		http.Error(w, "PKCE S256 is required", http.StatusBadRequest)
		return
	}
	code, err := randomCode()
	if err != nil {
		http.Error(w, "could not create code", http.StatusInternalServerError)
		return
	}

	f.mu.Lock()
	f.nonce = nonce
	f.challenge = challenge
	f.code = code
	f.mu.Unlock()

	u, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	q := u.Query()
	q.Set("code", code)
	q.Set("state", query.Get("state"))
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (f *fakeOIDC) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	code := r.Form.Get("code")
	verifier := r.Form.Get("code_verifier")

	f.mu.Lock()
	wantCode := f.code
	challenge := f.challenge
	nonce := f.nonce
	sub := f.sub
	email := f.email
	name := f.name
	username := f.username
	roles := append([]string(nil), f.roles...)
	badNonce := f.badNonce
	f.mu.Unlock()

	if badNonce {
		nonce = "wrong-nonce"
	}

	if code == "" || code != wantCode {
		http.Error(w, "invalid code", http.StatusBadRequest)
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
		http.Error(w, "invalid code_verifier", http.StatusBadRequest)
		return
	}

	now := time.Now()
	idToken, err := f.signClaims(map[string]any{
		"iss":                f.server.URL,
		"sub":                sub,
		"aud":                f.clientID,
		"exp":                now.Add(time.Hour).Unix(),
		"iat":                now.Unix(),
		"nonce":              nonce,
		"email":              email,
		"name":               name,
		"preferred_username": username,
	})
	if err != nil {
		http.Error(w, "could not sign id token", http.StatusInternalServerError)
		return
	}
	// Keycloak's default roles client scope adds realm_access to the access token
	// only; the ID token does not carry it.
	accessToken, err := f.signClaims(map[string]any{
		"iss":          f.server.URL,
		"sub":          sub,
		"azp":          f.clientID,
		"exp":          now.Add(time.Hour).Unix(),
		"iat":          now.Unix(),
		"realm_access": map[string]any{"roles": roles},
	})
	if err != nil {
		http.Error(w, "could not sign access token", http.StatusInternalServerError)
		return
	}

	writeFakeJSON(w, map[string]any{
		"access_token": accessToken,
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     idToken,
	})
}

func (f *fakeOIDC) signClaims(claims map[string]any) (string, error) {
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	object, err := f.signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return object.CompactSerialize()
}

func writeFakeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func randomCode() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (f *fakeOIDC) serverURLHost() string {
	u, err := url.Parse(f.server.URL)
	if err != nil {
		return ""
	}
	return u.Host
}
