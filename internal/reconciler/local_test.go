package reconciler_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/reconciler"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
	"github.com/xinnj/k8s-access/internal/transport"
)

func localCipher(t *testing.T) *secret.Cipher {
	t.Helper()
	cipher, err := secret.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	return cipher
}

type localEndpoints struct {
	values map[uuid.UUID]transport.Endpoint
}

func (f *localEndpoints) Endpoint(id uuid.UUID) (transport.Endpoint, bool) {
	endpoint, ok := f.values[id]
	return endpoint, ok
}

func localNaming() reconciler.LocalNaming {
	return reconciler.LocalNaming{
		RolePrefix:    "k8s-access-local:",
		BindingPrefix: "k8s-access-local-",
		Owner:         "k8s-access",
		Namespace:     "k8s-access",
	}
}

func TestLocalReconcileUsesPrefixedNamesAndOwnerLabels(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	local, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	group, err := db.CreateGroup(ctx, "payment-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: local.ID, Profile: store.ProfileRead, Namespaces: []string{"payment"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: local.ID, Profile: store.ProfileClusterAdmin, Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy cluster-admin: %v", err)
	}

	backend := newFakeBackend()
	rec := reconciler.New(db, &fakeFactory{backend: backend}, reconciler.Options{
		RetryDelay:      10 * time.Millisecond,
		MaxRetryDelay:   100 * time.Millisecond,
		ConflictRetries: 2,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Local:           localNaming(),
	})
	if err := rec.ReconcileCluster(ctx, local.ID); err != nil {
		t.Fatalf("ReconcileCluster: %v", err)
	}
	if len(backend.creates) != 2 {
		t.Fatalf("creates = %d, want 2", len(backend.creates))
	}
	for _, object := range backend.creates {
		if !strings.HasPrefix(object.Name, "k8s-access-local-") {
			t.Fatalf("binding name = %q, want the local prefix", object.Name)
		}
		if !strings.HasPrefix(object.RoleRef.Name, "k8s-access-local:") {
			t.Fatalf("roleRef = %q, want the local role prefix", object.RoleRef.Name)
		}
		if object.Labels[managedBy] != "k8s-access-local" {
			t.Fatalf("managed-by = %q, want k8s-access-local", object.Labels[managedBy])
		}
		if object.Labels["k8s-access.io/local-owner"] != "k8s-access" ||
			object.Labels["k8s-access.io/local-namespace"] != "k8s-access" {
			t.Fatalf("owner labels = %+v", object.Labels)
		}
	}
}

func TestLocalNamingSelector(t *testing.T) {
	naming := reconciler.LocalNaming{RolePrefix: "x-local:", BindingPrefix: "x-local-", Owner: "release", Namespace: "ns"}
	want := "app.kubernetes.io/managed-by=k8s-access-local,k8s-access.io/local-owner=release,k8s-access.io/local-namespace=ns"
	if got := naming.LocalSelector(); got != want {
		t.Fatalf("selector = %q, want %q", got, want)
	}
}

type authStub struct {
	mu      sync.Mutex
	last    string
	paths   []string
	queries []string
}

func (s *authStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.last = r.Header.Get("Authorization")
	s.paths = append(s.paths, r.URL.Path)
	s.queries = append(s.queries, r.URL.RawQuery)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"items":[]}`))
}

func (s *authStub) lastAuthorization() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

func TestFactoryLocalClientReadsTokenFilePerRequest(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	cipher := localCipher(t)
	local, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("token-one\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	stub := &authStub{}
	server := httptest.NewTLSServer(http.HandlerFunc(stub.handler))
	defer server.Close()
	clientTransport, ok := server.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("httptest client transport is not *http.Transport")
	}
	endpoints := &localEndpoints{values: map[uuid.UUID]transport.Endpoint{
		local.ID: {URL: server.URL, Mode: store.AccessModeLocal, TLSConfig: clientTransport.TLSClientConfig},
	}}
	factory := reconciler.NewBackendFactory(db, cipher, endpoints)
	factory.ConfigureLocal(tokenFile, localNaming())

	client, _, err := factory.APIClientForCluster(ctx, local)
	if err != nil {
		t.Fatalf("APIClientForCluster: %v", err)
	}
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/version", nil)
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("first request: %v", err)
	}
	_ = response.Body.Close()
	if got := stub.lastAuthorization(); got != "Bearer token-one" {
		t.Fatalf("Authorization = %q, want token-one", got)
	}
	if err := os.WriteFile(tokenFile, []byte("token-two\n"), 0o600); err != nil {
		t.Fatalf("rotate token: %v", err)
	}
	request, _ = http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/version", nil)
	response, err = client.Do(request)
	if err != nil {
		t.Fatalf("second request: %v", err)
	}
	_ = response.Body.Close()
	if got := stub.lastAuthorization(); got != "Bearer token-two" {
		t.Fatalf("Authorization after rotation = %q, want token-two", got)
	}
}

func TestFactoryLocalListManagedUsesOwnerSelector(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	cipher := localCipher(t)
	local, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("token"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	stub := &authStub{}
	server := httptest.NewTLSServer(http.HandlerFunc(stub.handler))
	defer server.Close()
	clientTransport, ok := server.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("httptest client transport is not *http.Transport")
	}
	endpoints := &localEndpoints{values: map[uuid.UUID]transport.Endpoint{
		local.ID: {URL: server.URL, Mode: store.AccessModeLocal, TLSConfig: clientTransport.TLSClientConfig},
	}}
	factory := reconciler.NewBackendFactory(db, cipher, endpoints)
	factory.ConfigureLocal(tokenFile, localNaming())
	backend, err := factory.ForCluster(ctx, local)
	if err != nil {
		t.Fatalf("ForCluster: %v", err)
	}
	if _, err := backend.ListManaged(ctx); err != nil {
		t.Fatalf("ListManaged: %v", err)
	}
	stub.mu.Lock()
	queries := append([]string(nil), stub.queries...)
	stub.mu.Unlock()
	if len(queries) == 0 {
		t.Fatal("ListManaged made no requests")
	}
	for _, query := range queries {
		if !strings.Contains(query, "managed-by%3Dk8s-access-local") ||
			!strings.Contains(query, "local-owner%3Dk8s-access") ||
			!strings.Contains(query, "local-namespace%3Dk8s-access") {
			t.Fatalf("ListManaged selector = %q, want the local owner selector", query)
		}
	}
}

func TestRunResyncHealsStaleStatusWithoutNotification(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	local, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	backend := newFakeBackend()
	rec := reconciler.New(db, &fakeFactory{backend: backend}, reconciler.Options{
		RetryDelay:      10 * time.Millisecond,
		MaxRetryDelay:   100 * time.Millisecond,
		ConflictRetries: 2,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Local:           localNaming(),
		ResyncInterval:  50 * time.Millisecond,
	})
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = rec.Run(runCtx) }()

	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := db.GetCluster(ctx, local.ID)
		if err != nil {
			t.Fatalf("GetCluster: %v", err)
		}
		if got.RBACState == store.RBACApplied {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("RBAC state = %q, want Applied after first reconcile", got.RBACState)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A stale process (for example the old pod during a rolling update) writes a
	// Degraded status. rbac_state is not a notified column, so only the resync
	// can heal it.
	if err := db.SetClusterRBACStatus(ctx, local.ID, store.RBACDegraded, "provisioner credentials: not found"); err != nil {
		t.Fatalf("SetClusterRBACStatus: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		got, err := db.GetCluster(ctx, local.ID)
		if err != nil {
			t.Fatalf("GetCluster: %v", err)
		}
		if got.RBACState == store.RBACApplied && got.RBACMessage == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stale status was not healed: state=%q message=%q", got.RBACState, got.RBACMessage)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
