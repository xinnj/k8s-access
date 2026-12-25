package portal

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"testing"
	"time"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":           "postgres://example",
		"DEFAULT_ADMIN_PASSWORD": "initial-password-123",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.BasePath != "/k8s-access" {
		t.Fatalf("BasePath = %q", cfg.BasePath)
	}
	if cfg.SessionTTL != 12*time.Hour {
		t.Fatalf("SessionTTL = %v", cfg.SessionTTL)
	}
	if !cfg.CookieSecure {
		t.Fatal("CookieSecure = false, want true")
	}
	if cfg.OIDCEnabled {
		t.Fatal("OIDCEnabled = true, want false")
	}
	if cfg.ManageEnabled {
		t.Fatal("ManageEnabled = true, want false")
	}
	if cfg.LocalLoginMode() != LocalLoginAll {
		t.Fatalf("LocalLoginMode = %v, want all", cfg.LocalLoginMode())
	}
	if cfg.LoginRateLimit != 5 || cfg.LoginRateWindow != 15*time.Minute {
		t.Fatalf("rate limit = %d/%v", cfg.LoginRateLimit, cfg.LoginRateWindow)
	}
}

func TestLoadConfigRejectsBadBasePath(t *testing.T) {
	for _, basePath := range []string{"k8s-access", "/k8s-access/", "/../k8s-access", "/"} {
		_, err := LoadConfig(env(map[string]string{
			"BASE_PATH":    basePath,
			"DATABASE_URL": "postgres://example",
		}))
		if err == nil {
			t.Errorf("LoadConfig accepted base path %q", basePath)
		}
	}
}

func TestLocalLoginMode(t *testing.T) {
	cases := []struct {
		name string
		oidc bool
		want LocalLoginMode
	}{
		{name: "local", want: LocalLoginAll},
		{name: "oidc", oidc: true, want: LocalLoginDisabled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.OIDCEnabled = tc.oidc
			if got := cfg.LocalLoginMode(); got != tc.want {
				t.Fatalf("LocalLoginMode = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadConfigOIDC(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":       "postgres://example",
		"OIDC_ENABLED":       "true",
		"OIDC_ISSUER_URL":    "https://keycloak.example/realms/main",
		"OIDC_CLIENT_ID":     "k8s-access",
		"OIDC_CLIENT_SECRET": "client-secret",
		"PUBLIC_URL":         "https://platform.example",
		"OIDC_ADMIN_ROLE":    "platform-admins",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.OIDCEnabled {
		t.Fatal("OIDCEnabled = false")
	}
	if cfg.OIDCIssuerURL != "https://keycloak.example/realms/main" {
		t.Fatalf("issuer = %q", cfg.OIDCIssuerURL)
	}
	if cfg.OIDCClientID != "k8s-access" || cfg.OIDCClientSecret != "client-secret" {
		t.Fatalf("client = %q/%q", cfg.OIDCClientID, cfg.OIDCClientSecret)
	}
	if cfg.OIDCRedirectURL != "https://platform.example/k8s-access/auth/callback" {
		t.Fatalf("redirect = %q", cfg.OIDCRedirectURL)
	}
	if cfg.OIDCPostLogoutRedirectURL != "https://platform.example/k8s-access/" {
		t.Fatalf("post logout redirect = %q", cfg.OIDCPostLogoutRedirectURL)
	}
	if cfg.OIDCAdminRole != "platform-admins" {
		t.Fatalf("admin role = %q", cfg.OIDCAdminRole)
	}
	if len(cfg.OIDCScopes) != 3 || cfg.OIDCScopes[0] != "openid" || cfg.OIDCScopes[2] != "profile" {
		t.Fatalf("scopes = %v", cfg.OIDCScopes)
	}
}

func TestLoadConfigOIDCAdminRoleDefault(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.OIDCAdminRole != "k8s-access_admin" {
		t.Fatalf("default admin role = %q, want k8s-access_admin", cfg.OIDCAdminRole)
	}
}

func TestLoadConfigOIDCRedirectOverride(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":       "postgres://example",
		"OIDC_ENABLED":       "true",
		"OIDC_ISSUER_URL":    "https://keycloak.example/realms/main",
		"OIDC_CLIENT_ID":     "k8s-access",
		"OIDC_CLIENT_SECRET": "client-secret",
		"OIDC_REDIRECT_URL":  "https://other.example/callback",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.OIDCRedirectURL != "https://other.example/callback" {
		t.Fatalf("redirect = %q", cfg.OIDCRedirectURL)
	}
}

func TestLoadConfigOIDCRequiresFields(t *testing.T) {
	base := map[string]string{
		"DATABASE_URL":       "postgres://example",
		"OIDC_ENABLED":       "true",
		"OIDC_ISSUER_URL":    "https://keycloak.example/realms/main",
		"OIDC_CLIENT_ID":     "k8s-access",
		"OIDC_CLIENT_SECRET": "client-secret",
		"PUBLIC_URL":         "https://platform.example",
	}
	for _, missing := range []string{"OIDC_ISSUER_URL", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET"} {
		values := make(map[string]string, len(base))
		for k, v := range base {
			values[k] = v
		}
		delete(values, missing)
		if _, err := LoadConfig(env(values)); err == nil {
			t.Errorf("LoadConfig accepted OIDC without %s", missing)
		}
	}
}

func TestLoadConfigEncryptionKey(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	cfg, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":              "postgres://example",
		"K8S_ACCESS_ENCRYPTION_KEY": key,
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.EncryptionKey) != 32 {
		t.Fatalf("EncryptionKey length = %d", len(cfg.EncryptionKey))
	}
	if _, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":              "postgres://example",
		"K8S_ACCESS_ENCRYPTION_KEY": "not-base64",
	})); err == nil {
		t.Fatal("LoadConfig accepted an invalid encryption key")
	}
}

func TestLoadConfigBuildsDatabaseURLFromPGEnv(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"PGHOST":     "postgres.example",
		"PGPORT":     "5432",
		"PGUSER":     "k8saccess",
		"PGPASSWORD": "p@ss:word/with?chars",
		"PGDATABASE": "k8s_access",
		"PGSSLMODE":  "disable",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	parsed, err := url.Parse(cfg.DatabaseURL)
	if err != nil {
		t.Fatalf("parse DatabaseURL: %v", err)
	}
	if parsed.Scheme != "postgres" || parsed.Host != "postgres.example:5432" || parsed.Path != "/k8s_access" {
		t.Fatalf("DatabaseURL = %q", cfg.DatabaseURL)
	}
	if parsed.User == nil || parsed.User.Username() != "k8saccess" {
		t.Fatalf("DatabaseURL user = %v", parsed.User)
	}
	password, ok := parsed.User.Password()
	if !ok || password != "p@ss:word/with?chars" {
		t.Fatalf("DatabaseURL password = %q, ok=%v", password, ok)
	}
	if parsed.Query().Get("sslmode") != "disable" {
		t.Fatalf("DatabaseURL sslmode = %q", parsed.Query().Get("sslmode"))
	}
}

func TestLoadConfigManageEnabled(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":   "postgres://example",
		"MANAGE_ENABLED": "true",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.ManageEnabled {
		t.Fatal("ManageEnabled = false, want true")
	}
}

func TestLoadConfigRejectsBadManageFlag(t *testing.T) {
	_, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":   "postgres://example",
		"MANAGE_ENABLED": "yes",
	}))
	if err == nil {
		t.Fatal("LoadConfig accepted MANAGE_ENABLED=yes")
	}
}

func TestLoadConfigManageProxy(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"DATABASE_URL": "postgres://example",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.HeadlampURL != "http://127.0.0.1:4466" {
		t.Fatalf("default HeadlampURL = %q", cfg.HeadlampURL)
	}
	if cfg.HeadlampKubeconfigPath != "" || cfg.ManageGatewayURL != "" {
		t.Fatalf("unexpected default manage paths: %q %q", cfg.HeadlampKubeconfigPath, cfg.ManageGatewayURL)
	}

	cfg, err = LoadConfig(env(map[string]string{
		"DATABASE_URL":             "postgres://example",
		"MANAGE_ENABLED":           "true",
		"HEADLAMP_URL":             "http://127.0.0.1:5000/",
		"HEADLAMP_KUBECONFIG_PATH": "/var/run/k8s-access-headlamp/kubeconfig",
		"MANAGE_GATEWAY_URL":       "http://gateway:8080/k8s-access/c/",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.HeadlampURL != "http://127.0.0.1:5000" {
		t.Fatalf("HeadlampURL = %q", cfg.HeadlampURL)
	}
	if cfg.HeadlampKubeconfigPath != "/var/run/k8s-access-headlamp/kubeconfig" {
		t.Fatalf("HeadlampKubeconfigPath = %q", cfg.HeadlampKubeconfigPath)
	}
	if cfg.ManageGatewayURL != "http://gateway:8080/k8s-access/c" {
		t.Fatalf("ManageGatewayURL = %q", cfg.ManageGatewayURL)
	}

	if _, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":   "postgres://example",
		"MANAGE_ENABLED": "true",
		"HEADLAMP_URL":   "not-a-url",
	})); err == nil {
		t.Fatal("LoadConfig accepted an invalid HEADLAMP_URL")
	}
}

func TestLoadConfigAssistantMaxTurns(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{
			"DATABASE_URL":           "postgres://example",
			"DEFAULT_ADMIN_PASSWORD": "initial-password-123",
		}
	}
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.AssistantMaxTurns != 0 {
		t.Fatalf("AssistantMaxTurns = %d, want 0 (unset uses the assistant default)", cfg.AssistantMaxTurns)
	}
	values := base()
	values["ASSISTANT_MAX_TURNS"] = "7"
	cfg, err = LoadConfig(env(values))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.AssistantMaxTurns != 7 {
		t.Fatalf("AssistantMaxTurns = %d, want 7", cfg.AssistantMaxTurns)
	}
	for _, bad := range []string{"0", "-3", "abc"} {
		values := base()
		values["ASSISTANT_MAX_TURNS"] = bad
		if _, err := LoadConfig(env(values)); err == nil {
			t.Errorf("LoadConfig accepted ASSISTANT_MAX_TURNS=%q", bad)
		}
	}
}
