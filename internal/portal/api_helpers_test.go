package portal

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
	"github.com/xinnj/k8s-access/internal/transport"
)

type fakeEndpoints struct {
	mu     sync.Mutex
	values map[uuid.UUID]transport.Endpoint
}

func newFakeEndpoints() *fakeEndpoints {
	return &fakeEndpoints{values: make(map[uuid.UUID]transport.Endpoint)}
}

func (f *fakeEndpoints) set(id uuid.UUID, endpoint transport.Endpoint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[id] = endpoint
}

func (f *fakeEndpoints) Endpoint(id uuid.UUID) (transport.Endpoint, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	endpoint, ok := f.values[id]
	return endpoint, ok
}

type fakeCleaner struct {
	mu  sync.Mutex
	ids []uuid.UUID
	err error
}

func (f *fakeCleaner) CleanupCluster(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, id)
	return f.err
}

type fakeBootstrap struct {
	creds *bootstrap.Credentials
	err   error
	calls int
}

func (f *fakeBootstrap) Validate(ctx context.Context, cluster *store.Cluster, result *bootstrap.Result) (*bootstrap.Credentials, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if f.creds != nil {
		return f.creds, nil
	}
	return &bootstrap.Credentials{
		CAPEM:             []byte(result.CAPEM),
		ProvisionerToken:  []byte(result.ProvisionerToken),
		ImpersonatorToken: []byte(result.ImpersonatorToken),
	}, nil
}

type apiTestServer struct {
	*testServer
	cipher    *secret.Cipher
	cleaner   *fakeCleaner
	bootstrap *fakeBootstrap
	endpoints *fakeEndpoints
}

func newAPITestServer(t *testing.T, mutate func(*Config)) *apiTestServer {
	t.Helper()

	db := testdb.New(t)
	cfg := testConfig()
	if mutate != nil {
		mutate(&cfg)
	}
	cipher, err := secret.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	endpoints := newFakeEndpoints()
	cleaner := &fakeCleaner{}
	boot := &fakeBootstrap{}
	server := NewWithDependencies(db, cfg, Dependencies{
		Cipher: cipher, Endpoints: endpoints, Cleaner: cleaner, Bootstrap: boot,
	})
	if err := server.BootstrapDefaultAdmin(context.Background()); err != nil {
		t.Fatalf("BootstrapDefaultAdmin: %v", err)
	}
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	jar, _ := cookiejar.New(nil)
	client := httpServer.Client()
	client.Jar = jar
	return &apiTestServer{
		testServer: &testServer{
			server: server, http: httpServer, client: client, db: db, cfg: cfg,
			baseURL: httpServer.URL + cfg.BasePath,
		},
		cipher: cipher, cleaner: cleaner, bootstrap: boot, endpoints: endpoints,
	}
}

func testCAPEM(t *testing.T) []byte {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
}

func testTLSConfig(t *testing.T, caPEM []byte) *tls.Config {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("invalid CA")
	}
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

func newAPITestServerWithDeps(t *testing.T, mutate func(*Config), deps Dependencies) *apiTestServer {
	t.Helper()

	db := testdb.New(t)
	cfg := testConfig()
	if mutate != nil {
		mutate(&cfg)
	}
	cipher, err := secret.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	endpoints := newFakeEndpoints()
	cleaner := &fakeCleaner{}
	boot := &fakeBootstrap{}
	if deps.Cipher == nil {
		deps.Cipher = cipher
	}
	deps.Endpoints = endpoints
	deps.Cleaner = cleaner
	deps.Bootstrap = boot
	server := NewWithDependencies(db, cfg, deps)
	if err := server.BootstrapDefaultAdmin(context.Background()); err != nil {
		t.Fatalf("BootstrapDefaultAdmin: %v", err)
	}
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	jar, _ := cookiejar.New(nil)
	client := httpServer.Client()
	client.Jar = jar
	return &apiTestServer{
		testServer: &testServer{
			server: server, http: httpServer, client: client, db: db, cfg: cfg,
			baseURL: httpServer.URL + cfg.BasePath,
		},
		cipher: cipher, cleaner: cleaner, bootstrap: boot, endpoints: endpoints,
	}
}
