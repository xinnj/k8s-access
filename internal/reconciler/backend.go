package reconciler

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
	"os"
	"strings"
	"time"

	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/transport"
)

const maxBackendResponse = 1 << 20

// Factory builds provisioner-backed clients for clusters.
type Factory struct {
	db        *store.DB
	cipher    *secret.Cipher
	endpoints transport.EndpointProvider

	// localTokenFile is the projected ServiceAccount token of the local cluster.
	// Empty means the local cluster is not configured.
	localTokenFile string
	// local names the local installation's RBAC objects.
	local LocalNaming
}

// NewBackendFactory constructs the production backend factory.
func NewBackendFactory(db *store.DB, cipher *secret.Cipher, endpoints transport.EndpointProvider) *Factory {
	return &Factory{db: db, cipher: cipher, endpoints: endpoints}
}

// ConfigureLocal enables the local cluster: tokenFile is the projected
// provisioner token the chart mounts, and naming identifies this installation's
// RBAC objects host-side. Call before clusters are reconciled.
func (f *Factory) ConfigureLocal(tokenFile string, naming LocalNaming) {
	f.localTokenFile = tokenFile
	f.local = naming
}

// ForCluster implements BackendFactory.
func (f *Factory) ForCluster(ctx context.Context, cluster *store.Cluster) (Backend, error) {
	return f.newClient(ctx, cluster)
}

// APIClientForCluster returns a provisioner-authenticated HTTP client and the
// kube-api base URL for a cluster. The client is for platform-internal calls only,
// such as the kube-apiserver service proxy; it must never be handed to a user or
// the executor.
func (f *Factory) APIClientForCluster(ctx context.Context, cluster *store.Cluster) (*http.Client, string, error) {
	client, err := f.newClient(ctx, cluster)
	if err != nil {
		return nil, "", err
	}
	return client.APIClient(), client.BaseURL(), nil
}

// newClient builds the shared provisioner client for both the reconciler and the
// platform's internal API calls.
func (f *Factory) newClient(ctx context.Context, cluster *store.Cluster) (*Client, error) {
	if f.cipher == nil {
		return nil, errors.New("encryption key is not configured")
	}
	if f.endpoints == nil {
		return nil, errors.New("transport manager is not configured")
	}
	if cluster.AccessMode == store.AccessModeLocal {
		return f.newLocalClient(cluster)
	}
	creds, err := f.db.GetProvisionerCreds(ctx, cluster.ID)
	if err != nil {
		return nil, fmt.Errorf("provisioner credentials: %w", err)
	}
	token, err := f.cipher.Decrypt(creds.TokenEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypt provisioner token: %w", err)
	}
	caPEM, err := f.cipher.Decrypt(creds.CAEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypt provisioner CA: %w", err)
	}
	endpoint, ok := f.endpoints.Endpoint(cluster.ID)
	if !ok {
		return nil, ErrClusterTransportUnavailable
	}
	baseURL := strings.TrimRight(endpoint.URL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, errors.New("backend endpoint must be an https URL")
	}

	tlsConfig := endpoint.TLSConfig
	if tlsConfig == nil {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, errors.New("provisioner CA contains no certificates")
		}
		serverName := "kubernetes.default.svc"
		if cluster.TLSServerName != nil && strings.TrimSpace(*cluster.TLSServerName) != "" {
			serverName = strings.TrimSpace(*cluster.TLSServerName)
		}
		tlsConfig = &tls.Config{RootCAs: pool, ServerName: serverName, MinVersion: tls.VersionTLS12}
	} else {
		tlsConfig = tlsConfig.Clone()
	}
	tlsConfig.NextProtos = []string{"http/1.1"}

	return &Client{
		baseURL: baseURL,
		token:   string(token),
		http: &http.Client{
			Timeout: 20 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig:       tlsConfig,
				ForceAttemptHTTP2:     false,
				TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
				MaxIdleConns:          20,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ExpectContinueTimeout: time.Second,
			},
		},
	}, nil
}

// newLocalClient builds the provisioner client for the host cluster. The token is
// read from the projected ServiceAccount token file on every request, so kubelet
// rotation takes effect without a restart, and no long-lived credential is
// stored in the database. The endpoint and TLS config come from the transport
// manager's local entry.
func (f *Factory) newLocalClient(cluster *store.Cluster) (*Client, error) {
	if f.localTokenFile == "" {
		return nil, errors.New("local cluster token file is not configured")
	}
	if _, err := os.ReadFile(f.localTokenFile); err != nil {
		return nil, fmt.Errorf("read local cluster token: %w", err)
	}
	endpoint, ok := f.endpoints.Endpoint(cluster.ID)
	if !ok {
		return nil, ErrClusterTransportUnavailable
	}
	if endpoint.TLSConfig == nil {
		return nil, errors.New("local cluster endpoint has no TLS config")
	}
	baseURL := strings.TrimRight(endpoint.URL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, errors.New("backend endpoint must be an https URL")
	}
	tlsConfig := endpoint.TLSConfig.Clone()
	tlsConfig.NextProtos = []string{"http/1.1"}
	return &Client{
		baseURL: baseURL,
		tokenSource: func() (string, error) {
			raw, err := os.ReadFile(f.localTokenFile)
			if err != nil {
				return "", fmt.Errorf("read local cluster token: %w", err)
			}
			return strings.TrimSpace(string(raw)), nil
		},
		http: &http.Client{
			Timeout: 20 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig:       tlsConfig,
				ForceAttemptHTTP2:     false,
				TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
				MaxIdleConns:          20,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ExpectContinueTimeout: time.Second,
			},
		},
		local: &localClientNaming{
			rolePrefix:      f.local.RolePrefix,
			bindingPrefix:   f.local.BindingPrefix,
			managedSelector: f.local.LocalSelector(),
		},
	}, nil
}

// ErrClusterTransportUnavailable means the transport manager has no endpoint.
var ErrClusterTransportUnavailable = errors.New("cluster transport is not ready")

// localClientNaming carries the local installation's object names into the client.
type localClientNaming struct {
	rolePrefix      string
	bindingPrefix   string
	managedSelector string
}

// Client is a minimal provisioner-authenticated Kubernetes client.
type Client struct {
	baseURL string
	token   string
	// tokenSource, when set, supplies the bearer token per request (local cluster).
	tokenSource func() (string, error)
	http        *http.Client
	local       *localClientNaming
}

func (c *Client) bearerToken() (string, error) {
	if c.tokenSource != nil {
		return c.tokenSource()
	}
	return c.token, nil
}

// BaseURL returns the kube-api base URL.
func (c *Client) BaseURL() string { return c.baseURL }

// APIClient returns a copy of the client's HTTP client that adds the provisioner
// token to every request. It is for platform-internal calls only; never give it to
// a user or the executor. For the local cluster the token is read from its file on
// every request. Log searches through the kube-apiserver service proxy can take up
// to the adapters' 25 s budget, so the API client allows 30 s as a backstop
// (design D107).
func (c *Client) APIClient() *http.Client {
	clone := *c.http
	clone.Timeout = apiClientTimeout
	if c.tokenSource != nil {
		clone.Transport = &bearerTransport{base: c.http.Transport, tokenSource: c.tokenSource}
	} else {
		clone.Transport = &bearerTransport{base: c.http.Transport, token: c.token}
	}
	return &clone
}

// apiClientTimeout bounds one provisioner API call, including log-store queries
// through the kube-apiserver service proxy.
const apiClientTimeout = 30 * time.Second

// bearerTransport authenticates each request with the provisioner token.
type bearerTransport struct {
	base        http.RoundTripper
	token       string
	tokenSource func() (string, error)
}

func (t *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	token := t.token
	if t.tokenSource != nil {
		var err error
		token, err = t.tokenSource()
		if err != nil {
			return nil, err
		}
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+token)
	return t.base.RoundTrip(clone)
}

type rbacMetadata struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace,omitempty"`
	Labels          map[string]string `json:"labels,omitempty"`
	ResourceVersion string            `json:"resourceVersion,omitempty"`
	Annotations     map[string]string `json:"annotations,omitempty"`
}

type rbacObject struct {
	APIVersion string       `json:"apiVersion"`
	Kind       string       `json:"kind"`
	Metadata   rbacMetadata `json:"metadata"`
	RoleRef    RoleRef      `json:"roleRef"`
	Subjects   []Subject    `json:"subjects"`
}

type rbacList struct {
	Items []rbacObject `json:"items"`
}

func (c *Client) VerifyProfiles(ctx context.Context) error {
	if c.local != nil {
		// Local roles are rendered by the chart with the install's own prefix and
		// no rules-hash annotation; the prefix is per release, so compare rules
		// directly against the prefixed rule set.
		for name, want := range bootstrap.ProfileRulesFor(c.local.rolePrefix) {
			var role struct {
				Metadata rbacMetadata           `json:"metadata"`
				Rules    []bootstrap.PolicyRule `json:"rules"`
			}
			if err := c.do(ctx, http.MethodGet, "/apis/rbac.authorization.k8s.io/v1/clusterroles/"+url.PathEscape(name), nil, &role); err != nil {
				return fmt.Errorf("get clusterrole %s: %w", name, err)
			}
			if got := bootstrap.RulesHash(role.Rules); got != bootstrap.RulesHash(want) {
				return fmt.Errorf("clusterrole %s rules hash = %q, want %q", name, got, bootstrap.RulesHash(want))
			}
		}
		return nil
	}
	expected := bootstrap.ExpectedRulesHashes()
	for name, want := range expected {
		var role struct {
			Metadata rbacMetadata           `json:"metadata"`
			Rules    []bootstrap.PolicyRule `json:"rules"`
		}
		if err := c.do(ctx, http.MethodGet, "/apis/rbac.authorization.k8s.io/v1/clusterroles/"+url.PathEscape(name), nil, &role); err != nil {
			return fmt.Errorf("get clusterrole %s: %w", name, err)
		}
		if got := role.Metadata.Annotations[bootstrap.RulesHashAnnotation]; got != want {
			return fmt.Errorf("clusterrole %s annotation hash = %q, want %q", name, got, want)
		}
		if got := bootstrap.RulesHash(role.Rules); got != want {
			return fmt.Errorf("clusterrole %s rules hash = %q, want %q", name, got, want)
		}
	}
	return nil
}

func (c *Client) ListManaged(ctx context.Context) ([]Object, error) {
	selectorValue := "app.kubernetes.io/managed-by=k8s-access"
	if c.local != nil {
		selectorValue = c.local.managedSelector
	}
	selector := url.QueryEscape(selectorValue)
	var roleBindings rbacList
	if err := c.do(ctx, http.MethodGet, "/apis/rbac.authorization.k8s.io/v1/rolebindings?labelSelector="+selector, nil, &roleBindings); err != nil {
		return nil, fmt.Errorf("list rolebindings: %w", err)
	}
	var clusterRoleBindings rbacList
	if err := c.do(ctx, http.MethodGet, "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings?labelSelector="+selector, nil, &clusterRoleBindings); err != nil {
		return nil, fmt.Errorf("list clusterrolebindings: %w", err)
	}
	objects := make([]Object, 0, len(roleBindings.Items)+len(clusterRoleBindings.Items))
	// Kubernetes list responses omit apiVersion and kind on each item, so the kind
	// must come from the collection that produced the item.
	for _, object := range roleBindings.Items {
		converted := fromRBACObject(object)
		converted.Kind = "RoleBinding"
		objects = append(objects, converted)
	}
	for _, object := range clusterRoleBindings.Items {
		converted := fromRBACObject(object)
		converted.Kind = "ClusterRoleBinding"
		objects = append(objects, converted)
	}
	return objects, nil
}

func (c *Client) Get(ctx context.Context, kind, namespace, name string) (*Object, error) {
	raw, err := c.get(ctx, kind, namespace, name)
	if err != nil {
		return nil, err
	}
	object := fromRBACObject(*raw)
	object.Kind = kind
	return &object, nil
}

func (c *Client) Create(ctx context.Context, object Object) error {
	raw := toRBACObject(object)
	raw.Metadata.ResourceVersion = ""
	if err := c.do(ctx, http.MethodPost, collectionPath(object.Kind, object.Namespace), raw, nil); err != nil {
		return err
	}
	return nil
}

func (c *Client) Update(ctx context.Context, object Object) error {
	current, err := c.get(ctx, object.Kind, object.Namespace, object.Name)
	if err != nil {
		return err
	}
	raw := toRBACObject(object)
	raw.Metadata.ResourceVersion = current.Metadata.ResourceVersion
	if err := c.do(ctx, http.MethodPut, itemPath(object.Kind, object.Namespace, object.Name), raw, nil); err != nil {
		return err
	}
	return nil
}

func (c *Client) Delete(ctx context.Context, object Object) error {
	err := c.do(ctx, http.MethodDelete, itemPath(object.Kind, object.Namespace, object.Name), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (c *Client) get(ctx context.Context, kind, namespace, name string) (*rbacObject, error) {
	var raw rbacObject
	if err := c.do(ctx, http.MethodGet, itemPath(kind, namespace, name), nil, &raw); err != nil {
		return nil, err
	}
	return &raw, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	token, err := c.bearerToken()
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if response.StatusCode == http.StatusConflict {
		return ErrConflict
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, maxBackendResponse))
		return fmt.Errorf("backend %s %s returned %s: %s", method, path, response.Status, strings.TrimSpace(string(message)))
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(response.Body, maxBackendResponse)).Decode(out); err != nil {
			return fmt.Errorf("decode backend response: %w", err)
		}
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxBackendResponse))
	}
	return nil
}

func collectionPath(kind, namespace string) string {
	if kind == "ClusterRoleBinding" {
		return "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings"
	}
	return "/apis/rbac.authorization.k8s.io/v1/namespaces/" + url.PathEscape(namespace) + "/rolebindings"
}

func itemPath(kind, namespace, name string) string {
	if kind == "ClusterRoleBinding" {
		return "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings/" + url.PathEscape(name)
	}
	return collectionPath(kind, namespace) + "/" + url.PathEscape(name)
}

func toRBACObject(object Object) rbacObject {
	return rbacObject{
		APIVersion: "rbac.authorization.k8s.io/v1",
		Kind:       object.Kind,
		Metadata: rbacMetadata{
			Name:      object.Name,
			Namespace: object.Namespace,
			Labels:    object.Labels,
		},
		RoleRef:  object.RoleRef,
		Subjects: object.Subjects,
	}
}

func fromRBACObject(object rbacObject) Object {
	return Object{
		Kind:      object.Kind,
		Namespace: object.Metadata.Namespace,
		Name:      object.Metadata.Name,
		Labels:    object.Metadata.Labels,
		RoleRef:   object.RoleRef,
		Subjects:  object.Subjects,
	}
}

var _ Backend = (*Client)(nil)
