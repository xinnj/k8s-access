package bootstrap

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
)

const maxResponseBytes = 1 << 20

// Connection describes the backend API endpoint used for validation.
type Connection struct {
	BaseURL    string
	CAPEM      []byte
	ServerName string
}

// Credentials are the validated bootstrap outputs. They are still plaintext here;
// callers must encrypt them before persistence.
type Credentials struct {
	CAPEM             []byte
	ProvisionerToken  []byte
	ImpersonatorToken []byte
}

// Validator checks a parsed bootstrap result against the backend API.
type Validator struct {
	baseURL string
	client  *http.Client
}

// NewValidator builds a TLS-verified client for the backend.
func NewValidator(conn Connection) (*Validator, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(conn.BaseURL), "/")
	if !strings.HasPrefix(baseURL, "https://") {
		return nil, errors.New("bootstrap validation requires an https backend URL")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("invalid backend URL %q", baseURL)
	}
	pool := x509.NewCertPool()
	if len(conn.CAPEM) == 0 || !pool.AppendCertsFromPEM(conn.CAPEM) {
		return nil, errors.New("backend CA contains no certificates")
	}
	return &Validator{
		baseURL: baseURL,
		client: &http.Client{
			Timeout: 15 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs:    pool,
					ServerName: strings.TrimSpace(conn.ServerName),
					MinVersion: tls.VersionTLS12,
				},
			},
		},
	}, nil
}

// Validate checks the result's identity, tokens, permissions and profile rules.
func (v *Validator) Validate(ctx context.Context, clusterName, expectedScriptHash string, result *Result) (*Credentials, error) {
	if result == nil {
		return nil, errors.New("bootstrap result is missing")
	}
	if result.ClusterName != clusterName {
		return nil, fmt.Errorf("bootstrap result is for cluster %q, want %q", result.ClusterName, clusterName)
	}
	if result.ScriptHash != expectedScriptHash {
		return nil, errors.New("bootstrap script hash does not match the current script")
	}

	if err := v.getVersion(ctx, result.ProvisionerToken); err != nil {
		return nil, err
	}

	if err := v.checkIdentity(ctx, result.ProvisionerToken, "system:serviceaccount:"+Namespace+":"+ProvisionerServiceAccount); err != nil {
		return nil, fmt.Errorf("provisioner token: %w", err)
	}
	if err := v.checkIdentity(ctx, result.ImpersonatorToken, "system:serviceaccount:"+Namespace+":"+ImpersonatorServiceAccount); err != nil {
		return nil, fmt.Errorf("impersonator token: %w", err)
	}

	provisionerChecks := []accessCheck{
		{verb: "list", resource: "namespaces"},
		{verb: "create", group: "rbac.authorization.k8s.io", resource: "rolebindings", namespace: Namespace},
		{verb: "delete", group: "rbac.authorization.k8s.io", resource: "clusterrolebindings"},
		{verb: "get", group: "rbac.authorization.k8s.io", resource: "clusterroles", name: "k8s-access:read"},
		{verb: "bind", group: "rbac.authorization.k8s.io", resource: "clusterroles", name: "k8s-access:read"},
		{verb: "get", group: "rbac.authorization.k8s.io", resource: "clusterroles", name: "k8s-access:log-search"},
		{verb: "bind", group: "rbac.authorization.k8s.io", resource: "clusterroles", name: "k8s-access:log-search"},
	}
	for _, check := range provisionerChecks {
		if err := v.checkAccess(ctx, result.ProvisionerToken, check); err != nil {
			return nil, fmt.Errorf("provisioner permissions: %w", err)
		}
	}
	impersonatorChecks := []accessCheck{
		{verb: "impersonate", resource: "users"},
		{verb: "impersonate", resource: "groups"},
		{verb: "impersonate", resource: "serviceaccounts"},
	}
	for _, check := range impersonatorChecks {
		if err := v.checkAccess(ctx, result.ImpersonatorToken, check); err != nil {
			return nil, fmt.Errorf("impersonator permissions: %w", err)
		}
	}

	expected := ExpectedRulesHashes()
	for name, want := range expected {
		role, err := v.getClusterRole(ctx, result.ProvisionerToken, name)
		if err != nil {
			return nil, err
		}
		if got := role.Metadata.Annotations[RulesHashAnnotation]; got != want {
			return nil, fmt.Errorf("clusterrole %s annotation hash = %q, want %q", name, got, want)
		}
		if got := RulesHash(role.Rules); got != want {
			return nil, fmt.Errorf("clusterrole %s rules hash = %q, want %q", name, got, want)
		}
	}

	return &Credentials{
		CAPEM:             []byte(result.CAPEM),
		ProvisionerToken:  []byte(result.ProvisionerToken),
		ImpersonatorToken: []byte(result.ImpersonatorToken),
	}, nil
}

// Persist encrypts and stores the validated credentials, then marks the cluster Ready.
func Persist(ctx context.Context, db *store.DB, cipher *secret.Cipher, clusterID uuid.UUID, creds *Credentials) error {
	if creds == nil {
		return errors.New("credentials are missing")
	}
	caEnc, err := cipher.Encrypt(creds.CAPEM)
	if err != nil {
		return fmt.Errorf("encrypt CA: %w", err)
	}
	provisionerEnc, err := cipher.Encrypt(creds.ProvisionerToken)
	if err != nil {
		return fmt.Errorf("encrypt provisioner token: %w", err)
	}
	impersonatorEnc, err := cipher.Encrypt(creds.ImpersonatorToken)
	if err != nil {
		return fmt.Errorf("encrypt impersonator token: %w", err)
	}
	return db.PersistBootstrapResult(ctx, clusterID, provisionerEnc, impersonatorEnc, caEnc)
}

func (v *Validator) getVersion(ctx context.Context, token string) error {
	response, err := v.request(ctx, token, http.MethodGet, "/version", nil)
	if err != nil {
		return fmt.Errorf("GET /version: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /version returned %s", response.Status)
	}
	return nil
}

func (v *Validator) checkIdentity(ctx context.Context, token, want string) error {
	body := map[string]any{
		"apiVersion": "authentication.k8s.io/v1",
		"kind":       "SelfSubjectReview",
	}
	response, err := v.request(ctx, token, http.MethodPost, "/apis/authentication.k8s.io/v1/selfsubjectreviews", body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusOK {
		return fmt.Errorf("SelfSubjectReview returned %s", response.Status)
	}
	var decoded struct {
		Status struct {
			UserInfo struct {
				Username string `json:"username"`
			} `json:"userInfo"`
		} `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxResponseBytes)).Decode(&decoded); err != nil {
		return fmt.Errorf("decode SelfSubjectReview: %w", err)
	}
	if decoded.Status.UserInfo.Username != want {
		return fmt.Errorf("authenticated as %q, want %q", decoded.Status.UserInfo.Username, want)
	}
	return nil
}

type accessCheck struct {
	namespace string
	verb      string
	group     string
	resource  string
	name      string
}

func (v *Validator) checkAccess(ctx context.Context, token string, check accessCheck) error {
	attributes := map[string]any{
		"verb":     check.verb,
		"group":    check.group,
		"resource": check.resource,
	}
	if check.namespace != "" {
		attributes["namespace"] = check.namespace
	}
	if check.name != "" {
		attributes["name"] = check.name
	}
	body := map[string]any{
		"apiVersion": "authorization.k8s.io/v1",
		"kind":       "SelfSubjectAccessReview",
		"spec": map[string]any{
			"resourceAttributes": attributes,
		},
	}
	response, err := v.request(ctx, token, http.MethodPost, "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusOK {
		return fmt.Errorf("SelfSubjectAccessReview returned %s", response.Status)
	}
	var decoded struct {
		Status struct {
			Allowed bool   `json:"allowed"`
			Reason  string `json:"reason"`
		} `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxResponseBytes)).Decode(&decoded); err != nil {
		return fmt.Errorf("decode SelfSubjectAccessReview: %w", err)
	}
	if !decoded.Status.Allowed {
		return fmt.Errorf("access denied for %s %s %s/%s: %s", check.verb, check.group, check.resource, check.name, decoded.Status.Reason)
	}
	return nil
}

type clusterRoleResponse struct {
	Metadata struct {
		Annotations map[string]string `json:"annotations"`
	} `json:"metadata"`
	Rules []PolicyRule `json:"rules"`
}

func (v *Validator) getClusterRole(ctx context.Context, token, name string) (*clusterRoleResponse, error) {
	path := "/apis/rbac.authorization.k8s.io/v1/clusterroles/" + url.PathEscape(name)
	response, err := v.request(ctx, token, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("get clusterrole %s: %w", name, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("get clusterrole %s returned %s", name, response.Status)
	}
	var role clusterRoleResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, maxResponseBytes)).Decode(&role); err != nil {
		return nil, fmt.Errorf("decode clusterrole %s: %w", name, err)
	}
	return &role, nil
}

// tlsVerificationHint turns a certificate hostname mismatch into an actionable
// message. Direct mode never skips TLS verification, so a certificate whose
// names do not include the URL host must be matched through the optional TLS
// server name instead.
func tlsVerificationHint(err error) error {
	var hostnameErr x509.HostnameError
	if !errors.As(err, &hostnameErr) {
		return err
	}
	names := certificateServerNames(hostnameErr.Certificate)
	if len(names) == 0 {
		return fmt.Errorf("the API server certificate does not match %q; edit the cluster connection and set the \"TLS server name\" to a name in the certificate, then validate again", hostnameErr.Host)
	}
	return fmt.Errorf("the API server certificate does not match %q. The certificate is valid for: %s. Edit the cluster connection and set the \"TLS server name\" to one of those names, then validate again", hostnameErr.Host, strings.Join(names, ", "))
}

// certificateServerNames lists the certificate names that are valid values for
// the TLS server name setting. Wildcards are omitted because the setting accepts
// only concrete DNS names or IP addresses.
func certificateServerNames(cert *x509.Certificate) []string {
	if cert == nil {
		return nil
	}
	names := make([]string, 0, len(cert.DNSNames)+len(cert.IPAddresses))
	seen := make(map[string]struct{})
	add := func(name string) {
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		if _, err := NormalizeTLSServerName(name); err != nil {
			return
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	for _, name := range cert.DNSNames {
		add(name)
	}
	for _, ip := range cert.IPAddresses {
		add(ip.String())
	}
	return names
}

func (v *Validator) request(ctx context.Context, token, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, v.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := v.client.Do(request)
	if err != nil {
		return nil, tlsVerificationHint(err)
	}
	return response, nil
}
