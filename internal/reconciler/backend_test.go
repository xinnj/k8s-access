package reconciler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
	"github.com/xinnj/k8s-access/internal/transport"
)

func TestClientCreateUsesRBACJSONAndMapsConflict(t *testing.T) {
	var created map[string]any
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rolebindings"):
			if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
				t.Errorf("decode create: %v", err)
			}
			w.WriteHeader(http.StatusConflict)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &Client{baseURL: server.URL, token: "token", http: server.Client()}
	err := client.Create(context.Background(), Object{
		Kind:      "RoleBinding",
		Namespace: "payment",
		Name:      "k8s-access-test-read",
		Labels:    map[string]string{managedByLabel: "k8s-access"},
		RoleRef: RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     "k8s-access:read",
		},
		Subjects: []Subject{{
			Kind:     "Group",
			APIGroup: "rbac.authorization.k8s.io",
			Name:     "k8s-access:payment-team",
		}},
	})
	if err != ErrConflict {
		t.Fatalf("Create error = %v, want ErrConflict", err)
	}
	roleRef, ok := created["roleRef"].(map[string]any)
	if !ok || roleRef["apiGroup"] != "rbac.authorization.k8s.io" || roleRef["name"] != "k8s-access:read" {
		t.Fatalf("roleRef JSON = %#v", created["roleRef"])
	}
	subjects, ok := created["subjects"].([]any)
	if !ok || len(subjects) != 1 {
		t.Fatalf("subjects JSON = %#v", created["subjects"])
	}
	subject := subjects[0].(map[string]any)
	if subject["kind"] != "Group" || subject["name"] != "k8s-access:payment-team" {
		t.Fatalf("subject JSON = %#v", subject)
	}
}

func TestClientListManagedAndUpdate(t *testing.T) {
	var put map[string]any
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/rolebindings"):
			// Kubernetes list responses omit apiVersion and kind on each item.
			writeTestJSON(w, map[string]any{"items": []any{map[string]any{
				"metadata": map[string]any{
					"name": "k8s-access-test-read", "namespace": "payment",
					"labels": map[string]string{managedByLabel: "k8s-access"},
				},
				"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": "k8s-access:read"},
				"subjects": []any{map[string]any{"kind": "Group", "apiGroup": "rbac.authorization.k8s.io", "name": "k8s-access:payment-team"}},
			}}})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/clusterrolebindings"):
			writeTestJSON(w, map[string]any{"items": []any{map[string]any{
				"metadata": map[string]any{
					"name":   "k8s-access-test-cluster-admin",
					"labels": map[string]string{managedByLabel: "k8s-access"},
				},
				"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": "k8s-access:cluster-admin"},
				"subjects": []any{map[string]any{"kind": "Group", "apiGroup": "rbac.authorization.k8s.io", "name": "k8s-access:platform-admins"}},
			}}})
		case r.Method == http.MethodGet:
			writeTestJSON(w, map[string]any{"metadata": map[string]any{"resourceVersion": "7"}})
		case r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&put); err != nil {
				t.Errorf("decode put: %v", err)
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &Client{baseURL: server.URL, token: "token", http: server.Client()}
	objects, err := client.ListManaged(context.Background())
	if err != nil {
		t.Fatalf("ListManaged: %v", err)
	}
	if len(objects) != 2 {
		t.Fatalf("objects = %+v, want 2", objects)
	}
	if objects[0].Kind != "RoleBinding" || objects[0].Namespace != "payment" {
		t.Fatalf("rolebinding = %+v", objects[0])
	}
	if objects[1].Kind != "ClusterRoleBinding" || objects[1].Namespace != "" ||
		objects[1].Name != "k8s-access-test-cluster-admin" {
		t.Fatalf("clusterrolebinding = %+v", objects[1])
	}

	if err := client.Update(context.Background(), objects[0]); err != nil {
		t.Fatalf("Update: %v", err)
	}
	metadata, ok := put["metadata"].(map[string]any)
	if !ok || metadata["resourceVersion"] != "7" {
		t.Fatalf("PUT metadata = %#v", put["metadata"])
	}
}

func TestClientGetNotFoundAndDeleteNotFound(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer server.Close()

	client := &Client{baseURL: server.URL, token: "token", http: server.Client()}
	if _, err := client.Get(context.Background(), "RoleBinding", "payment", "missing"); err != ErrNotFound {
		t.Fatalf("Get error = %v, want ErrNotFound", err)
	}
	if err := client.Delete(context.Background(), Object{Kind: "RoleBinding", Namespace: "payment", Name: "missing"}); err != nil {
		t.Fatalf("Delete missing error = %v, want nil", err)
	}
}

// fakeEndpointProvider supplies transport endpoints without a tunnel manager.
type fakeEndpointProvider struct {
	values map[uuid.UUID]transport.Endpoint
}

func (f *fakeEndpointProvider) Endpoint(id uuid.UUID) (transport.Endpoint, bool) {
	endpoint, ok := f.values[id]
	return endpoint, ok
}

func TestAPIClientForCluster(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	cipher, err := secret.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "api-client", AccessMode: store.AccessModeTunnel,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	tokenEnc, err := cipher.Encrypt([]byte("provisioner-token"))
	if err != nil {
		t.Fatalf("encrypt token: %v", err)
	}
	caEnc, err := cipher.Encrypt([]byte("unused"))
	if err != nil {
		t.Fatalf("encrypt CA: %v", err)
	}
	if err := db.PutProvisionerCreds(ctx, cluster.ID, tokenEnc, caEnc); err != nil {
		t.Fatalf("PutProvisionerCreds: %v", err)
	}

	var mu sync.Mutex
	var authorization string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authorization = r.Header.Get("Authorization")
		mu.Unlock()
		writeTestJSON(w, map[string]any{"status": "ok"})
	}))
	defer server.Close()
	clientTransport, ok := server.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("httptest client transport is not *http.Transport")
	}
	endpoints := &fakeEndpointProvider{values: map[uuid.UUID]transport.Endpoint{
		cluster.ID: {URL: server.URL + "/", TLSConfig: clientTransport.TLSClientConfig},
	}}
	factory := NewBackendFactory(db, cipher, endpoints)

	client, baseURL, err := factory.APIClientForCluster(ctx, cluster)
	if err != nil {
		t.Fatalf("APIClientForCluster: %v", err)
	}
	if baseURL != server.URL {
		t.Fatalf("base URL = %q, want %q", baseURL, server.URL)
	}
	// The API client carries log searches through the kube-apiserver service
	// proxy, where the adapter allows 25 s; its own timeout is the backstop.
	if client.Timeout < 25*time.Second {
		t.Fatalf("API client timeout = %v, want at least 25s", client.Timeout)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/version", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("request through the provisioner client: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.StatusCode)
	}
	mu.Lock()
	got := authorization
	mu.Unlock()
	if got != "Bearer provisioner-token" {
		t.Fatalf("Authorization = %q, want the provisioner token", got)
	}
}

func TestAPIClientForClusterRequiresTransport(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	cipher, err := secret.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "api-client-missing", AccessMode: store.AccessModeTunnel,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	tokenEnc, err := cipher.Encrypt([]byte("provisioner-token"))
	if err != nil {
		t.Fatalf("encrypt token: %v", err)
	}
	caEnc, err := cipher.Encrypt([]byte("unused"))
	if err != nil {
		t.Fatalf("encrypt CA: %v", err)
	}
	if err := db.PutProvisionerCreds(ctx, cluster.ID, tokenEnc, caEnc); err != nil {
		t.Fatalf("PutProvisionerCreds: %v", err)
	}

	factory := NewBackendFactory(db, cipher, nil)
	if _, _, err := factory.APIClientForCluster(ctx, cluster); err == nil {
		t.Fatal("APIClientForCluster succeeded without a transport manager")
	}

	factory = NewBackendFactory(db, cipher, &fakeEndpointProvider{values: map[uuid.UUID]transport.Endpoint{}})
	if _, _, err := factory.APIClientForCluster(ctx, cluster); !errors.Is(err, ErrClusterTransportUnavailable) {
		t.Fatalf("APIClientForCluster error = %v, want ErrClusterTransportUnavailable", err)
	}
}

func writeTestJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
