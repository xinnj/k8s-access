package portal

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/xinnj/k8s-access/internal/auth"
)

// LocalLoginMode controls which local password logins are accepted.
type LocalLoginMode int

const (
	LocalLoginDisabled LocalLoginMode = iota
	LocalLoginAll
)

// Config is the portal runtime configuration.
type Config struct {
	BasePath    string
	DatabaseURL string

	SessionTTL      time.Duration
	CookieSecure    bool
	LoginRateLimit  int
	LoginRateWindow time.Duration
	PasswordParams  auth.Params

	DefaultAdminEmail    string
	DefaultAdminPassword string

	OIDCEnabled   bool
	ManageEnabled bool

	// HeadlampURL is the loopback base URL of the Manage (Headlamp) sidecar.
	HeadlampURL string
	// HeadlampKubeconfigPath is the kubeconfig file the portal writes for the sidecar.
	HeadlampKubeconfigPath string
	// ManageGatewayURL is the gateway base that the sidecar kubeconfig points at.
	ManageGatewayURL string

	EncryptionKey []byte
	PublicURL     string
	KubeconfigCA  []byte

	// AssistantGatewayURL is the internal gateway base, e.g.
	// http://k8s-access-gateway:8080/k8s-access/c. Assistant tokens point there.
	AssistantGatewayURL string
	// AssistantExecutorSocket is the unix socket of the executor sidecar.
	AssistantExecutorSocket string
	// AssistantMaxTurns caps the tool turns of one chat run; zero uses the assistant's
	// default (20, or 30 when MCP tools are offered).
	AssistantMaxTurns int

	OIDCIssuerURL             string
	OIDCClientID              string
	OIDCClientSecret          string
	OIDCPublicURL             string
	OIDCRedirectURL           string
	OIDCPostLogoutRedirectURL string
	OIDCAdminRole             string
	OIDCScopes                []string
	// OIDCCAFile is the optional private CA bundle for the identity provider.
	OIDCCAFile string

	// Local cluster support (in-cluster mode). Enabled by the chart, which also
	// mounts the projected ServiceAccount token and the kube-root-ca bundle.
	LocalClusterEnabled       bool
	LocalClusterRolePrefix    string
	LocalClusterOwner         string
	LocalClusterProvisionerSA string
	LocalClusterSANamespace   string
	LocalClusterLogReaderRole string
}

// DefaultConfig returns the unconfigured defaults.
func DefaultConfig() Config {
	return Config{
		BasePath:          "/k8s-access",
		SessionTTL:        12 * time.Hour,
		CookieSecure:      true,
		LoginRateLimit:    5,
		LoginRateWindow:   15 * time.Minute,
		PasswordParams:    auth.DefaultParams,
		DefaultAdminEmail: "admin@k8s-access.local",
		OIDCAdminRole:     "k8s-access_admin",
		OIDCScopes:        []string{"openid", "email", "profile"},
		HeadlampURL:       "http://127.0.0.1:4466",
	}
}

// LoadConfig reads environment values and validates them.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := DefaultConfig()
	cfg.DatabaseURL = DatabaseURL(getenv)
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL or PGHOST/PGDATABASE is required")
	}

	if value := getenv("BASE_PATH"); value != "" {
		cfg.BasePath = value
	}
	if err := validateBasePath(cfg.BasePath); err != nil {
		return Config{}, err
	}

	if value := getenv("SESSION_TTL"); value != "" {
		ttl, err := time.ParseDuration(value)
		if err != nil || ttl <= 0 {
			return Config{}, fmt.Errorf("SESSION_TTL must be a positive duration: %q", value)
		}
		cfg.SessionTTL = ttl
	}
	if value := getenv("COOKIE_SECURE"); value != "" {
		secure, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("COOKIE_SECURE must be true or false: %q", value)
		}
		cfg.CookieSecure = secure
	}
	if value := getenv("LOGIN_RATE_LIMIT"); value != "" {
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 {
			return Config{}, fmt.Errorf("LOGIN_RATE_LIMIT must be a positive integer: %q", value)
		}
		cfg.LoginRateLimit = limit
	}
	if value := getenv("LOGIN_RATE_WINDOW"); value != "" {
		window, err := time.ParseDuration(value)
		if err != nil || window <= 0 {
			return Config{}, fmt.Errorf("LOGIN_RATE_WINDOW must be a positive duration: %q", value)
		}
		cfg.LoginRateWindow = window
	}
	if value := getenv("K8S_ACCESS_ENCRYPTION_KEY"); value != "" {
		key, err := base64.StdEncoding.DecodeString(value)
		if err != nil || len(key) != 32 {
			return Config{}, errors.New("K8S_ACCESS_ENCRYPTION_KEY must be base64 encoding of 32 bytes")
		}
		cfg.EncryptionKey = key
	}

	if value := getenv("DEFAULT_ADMIN_EMAIL"); value != "" {
		cfg.DefaultAdminEmail = strings.ToLower(strings.TrimSpace(value))
	}
	cfg.DefaultAdminPassword = getenv("DEFAULT_ADMIN_PASSWORD")

	if value := getenv("OIDC_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("OIDC_ENABLED must be true or false: %q", value)
		}
		cfg.OIDCEnabled = enabled
	}
	if value := getenv("MANAGE_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("MANAGE_ENABLED must be true or false: %q", value)
		}
		cfg.ManageEnabled = enabled
	}
	if value := strings.TrimSpace(getenv("HEADLAMP_URL")); value != "" {
		cfg.HeadlampURL = strings.TrimRight(value, "/")
	}
	cfg.HeadlampKubeconfigPath = strings.TrimSpace(getenv("HEADLAMP_KUBECONFIG_PATH"))
	cfg.ManageGatewayURL = strings.TrimRight(strings.TrimSpace(getenv("MANAGE_GATEWAY_URL")), "/")
	cfg.OIDCIssuerURL = strings.TrimSpace(getenv("OIDC_ISSUER_URL"))
	cfg.OIDCClientID = strings.TrimSpace(getenv("OIDC_CLIENT_ID"))
	cfg.OIDCClientSecret = getenv("OIDC_CLIENT_SECRET")
	cfg.PublicURL = strings.TrimRight(strings.TrimSpace(getenv("PUBLIC_URL")), "/")
	cfg.AssistantGatewayURL = strings.TrimRight(strings.TrimSpace(getenv("ASSISTANT_GATEWAY_URL")), "/")
	cfg.AssistantExecutorSocket = strings.TrimSpace(getenv("ASSISTANT_EXECUTOR_SOCKET"))
	if value := strings.TrimSpace(getenv("ASSISTANT_MAX_TURNS")); value != "" {
		turns, err := strconv.Atoi(value)
		if err != nil || turns < 1 {
			return Config{}, fmt.Errorf("ASSISTANT_MAX_TURNS must be a positive integer: %q", value)
		}
		cfg.AssistantMaxTurns = turns
	}
	cfg.OIDCPublicURL = cfg.PublicURL
	cfg.OIDCRedirectURL = strings.TrimSpace(getenv("OIDC_REDIRECT_URL"))
	cfg.OIDCPostLogoutRedirectURL = strings.TrimSpace(getenv("OIDC_POST_LOGOUT_REDIRECT_URL"))
	cfg.OIDCCAFile = strings.TrimSpace(getenv("OIDC_CA_FILE"))
	if file := strings.TrimSpace(getenv("KUBECONFIG_CA_FILE")); file != "" {
		content, err := os.ReadFile(file)
		if err != nil {
			return Config{}, fmt.Errorf("read KUBECONFIG_CA_FILE: %w", err)
		}
		cfg.KubeconfigCA = content
	}
	if value := strings.TrimSpace(getenv("OIDC_ADMIN_ROLE")); value != "" {
		cfg.OIDCAdminRole = value
	}
	if value := strings.TrimSpace(getenv("OIDC_SCOPES")); value != "" {
		cfg.OIDCScopes = strings.Fields(value)
	}
	if value := strings.TrimSpace(getenv("LOCAL_CLUSTER_ENABLED")); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return Config{}, fmt.Errorf("LOCAL_CLUSTER_ENABLED must be true or false: %q", value)
		}
		cfg.LocalClusterEnabled = enabled
	}
	cfg.LocalClusterRolePrefix = strings.TrimSpace(getenv("LOCAL_CLUSTER_ROLE_PREFIX"))
	cfg.LocalClusterOwner = strings.TrimSpace(getenv("LOCAL_CLUSTER_OWNER"))
	cfg.LocalClusterProvisionerSA = strings.TrimSpace(getenv("LOCAL_CLUSTER_PROVISIONER_SA"))
	cfg.LocalClusterSANamespace = strings.TrimSpace(getenv("LOCAL_CLUSTER_SA_NAMESPACE"))
	cfg.LocalClusterLogReaderRole = strings.TrimSpace(getenv("LOCAL_CLUSTER_LOG_READER_ROLE"))
	if cfg.LocalClusterEnabled {
		if cfg.LocalClusterRolePrefix == "" {
			return Config{}, errors.New("LOCAL_CLUSTER_ROLE_PREFIX is required when the local cluster is enabled")
		}
		if cfg.LocalClusterProvisionerSA == "" || cfg.LocalClusterSANamespace == "" {
			return Config{}, errors.New("LOCAL_CLUSTER_PROVISIONER_SA and LOCAL_CLUSTER_SA_NAMESPACE are required when the local cluster is enabled")
		}
		if cfg.LocalClusterLogReaderRole == "" {
			return Config{}, errors.New("LOCAL_CLUSTER_LOG_READER_ROLE is required when the local cluster is enabled")
		}
		if cfg.LocalClusterOwner == "" {
			return Config{}, errors.New("LOCAL_CLUSTER_OWNER is required when the local cluster is enabled")
		}
	}

	if cfg.OIDCEnabled {
		if cfg.OIDCIssuerURL == "" {
			return Config{}, errors.New("OIDC_ISSUER_URL is required when OIDC is enabled")
		}
		parsedIssuer, err := url.Parse(cfg.OIDCIssuerURL)
		if err != nil || parsedIssuer.Scheme == "" || parsedIssuer.Host == "" {
			return Config{}, fmt.Errorf("OIDC_ISSUER_URL is not a valid URL: %q", cfg.OIDCIssuerURL)
		}
		if cfg.OIDCClientID == "" {
			return Config{}, errors.New("OIDC_CLIENT_ID is required when OIDC is enabled")
		}
		if cfg.OIDCClientSecret == "" {
			return Config{}, errors.New("OIDC_CLIENT_SECRET is required when OIDC is enabled")
		}
		if cfg.OIDCRedirectURL == "" && cfg.OIDCPublicURL != "" {
			cfg.OIDCRedirectURL = cfg.OIDCPublicURL + cfg.BasePath + "/auth/callback"
		}
		if cfg.OIDCRedirectURL == "" {
			return Config{}, errors.New("OIDC_REDIRECT_URL or PUBLIC_URL is required when OIDC is enabled")
		}
		if cfg.OIDCPostLogoutRedirectURL == "" && cfg.OIDCPublicURL != "" {
			cfg.OIDCPostLogoutRedirectURL = cfg.OIDCPublicURL + cfg.BasePath + "/"
		}
		hasOpenID := false
		for _, scope := range cfg.OIDCScopes {
			if scope == "openid" {
				hasOpenID = true
				break
			}
		}
		if !hasOpenID {
			return Config{}, errors.New("OIDC_SCOPES must include openid")
		}
		if cfg.OIDCAdminRole == "" {
			return Config{}, errors.New("OIDC_ADMIN_ROLE must not be empty")
		}
	}

	if cfg.ManageEnabled {
		parsedHeadlamp, err := url.Parse(cfg.HeadlampURL)
		if err != nil || parsedHeadlamp.Scheme == "" || parsedHeadlamp.Host == "" {
			return Config{}, fmt.Errorf("HEADLAMP_URL is not a valid URL: %q", cfg.HeadlampURL)
		}
	}

	return cfg, nil
}

// LocalLoginMode returns the effective local password policy.
func (c Config) LocalLoginMode() LocalLoginMode {
	if c.OIDCEnabled {
		return LocalLoginDisabled
	}
	return LocalLoginAll
}

// DatabaseURL returns DATABASE_URL when set, otherwise a URL built from the
// standard PostgreSQL environment variables. The password is URL-escaped.
func DatabaseURL(getenv func(string) string) string {
	if value := strings.TrimSpace(getenv("DATABASE_URL")); value != "" {
		return value
	}
	return databaseURLFromPGEnv(getenv)
}

func databaseURLFromPGEnv(getenv func(string) string) string {
	host := strings.TrimSpace(getenv("PGHOST"))
	database := strings.TrimSpace(getenv("PGDATABASE"))
	if host == "" || database == "" {
		return ""
	}
	port := strings.TrimSpace(getenv("PGPORT"))
	if port == "" {
		port = "5432"
	}
	u := &url.URL{
		Scheme: "postgres",
		Host:   net.JoinHostPort(host, port),
		Path:   database,
	}
	if user := strings.TrimSpace(getenv("PGUSER")); user != "" {
		u.User = url.UserPassword(user, getenv("PGPASSWORD"))
	}
	if sslmode := strings.TrimSpace(getenv("PGSSLMODE")); sslmode != "" {
		query := u.Query()
		query.Set("sslmode", sslmode)
		u.RawQuery = query.Encode()
	}
	return u.String()
}

func validateBasePath(path string) error {
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("BASE_PATH must start with /: %q", path)
	}
	if path == "/" || strings.HasSuffix(path, "/") {
		return fmt.Errorf("BASE_PATH must not end with /: %q", path)
	}
	if strings.Contains(path, "..") {
		return fmt.Errorf("BASE_PATH must not contain ..: %q", path)
	}
	return nil
}
