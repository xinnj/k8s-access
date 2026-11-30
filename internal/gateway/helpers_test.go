package gateway_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/gateway"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
	"github.com/xinnj/k8s-access/internal/transport"
)

type capturedRequest struct {
	Method   string
	Path     string
	RawQuery string
	Header   http.Header
	Body     []byte
}

type recorder struct {
	mu    sync.Mutex
	items []capturedRequest
}

func (r *recorder) serveHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	item := capturedRequest{
		Method:   req.Method,
		Path:     req.URL.Path,
		RawQuery: req.URL.RawQuery,
		Header:   req.Header.Clone(),
		Body:     body,
	}
	r.mu.Lock()
	r.items = append(r.items, item)
	r.mu.Unlock()
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (r *recorder) last() (capturedRequest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.items) == 0 {
		return capturedRequest{}, false
	}
	return r.items[len(r.items)-1], true
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.items)
}

type fakeEndpoints struct {
	mu        sync.Mutex
	endpoints map[uuid.UUID]transport.Endpoint
}

func newFakeEndpoints() *fakeEndpoints {
	return &fakeEndpoints{endpoints: make(map[uuid.UUID]transport.Endpoint)}
}

func (f *fakeEndpoints) set(id uuid.UUID, endpoint transport.Endpoint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.endpoints[id] = endpoint
}

func (f *fakeEndpoints) Endpoint(id uuid.UUID) (transport.Endpoint, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	endpoint, ok := f.endpoints[id]
	return endpoint, ok
}

type testGateway struct {
	server    *gateway.Server
	http      *httptest.Server
	db        *store.DB
	cipher    *secret.Cipher
	endpoints *fakeEndpoints
	recorder  *recorder
	upstream  *httptest.Server
	caPEM     []byte

	user       *store.User
	group      *store.Group
	cluster    *store.Cluster
	kubeconfig *store.Kubeconfig
	tokenText  string
	baseURL    string
}

func newTestGateway(t *testing.T, upstreamHandler http.Handler) *testGateway {
	t.Helper()

	db := testdb.New(t)
	cipher := testCipher(t)
	rec := &recorder{}
	if upstreamHandler == nil {
		upstreamHandler = http.HandlerFunc(rec.serveHTTP)
	}
	upstream := httptest.NewUnstartedServer(upstreamHandler)
	upstream.Config.ErrorLog = log.New(io.Discard, "", 0)
	upstream.StartTLS()
	t.Cleanup(func() {
		upstream.CloseClientConnections()
		upstream.Close()
	})
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})

	endpoints := newFakeEndpoints()
	server := gateway.New(db, cipher, endpoints, gateway.Config{BasePath: "/k8s-access"}, discardLogger())

	user, err := db.CreateUser(context.Background(), store.CreateUserParams{Email: "gateway-user@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	group, err := db.CreateGroup(context.Background(), "payment-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := db.AddGroupMember(context.Background(), group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}

	cluster := createCluster(t, db, cipher, endpoints, upstream.URL, caPEM, "alpha")
	if _, err := db.PutPolicy(context.Background(), store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.ProfileRead,
		Namespaces: []string{"payment"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	tokenText := "platform-token"
	kubeconfig, err := db.CreateKubeconfig(context.Background(), store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: cluster.ID, TokenHash: auth.HashToken(tokenText),
		TokenEnc: sealValue(t, cipher, tokenText), Label: "test",
	})
	if err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}

	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		httpServer.CloseClientConnections()
		httpServer.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = server.Run(ctx) }()
	waitGatewayListener(t, db, server.ApplicationName())

	return &testGateway{
		server:    server,
		http:      httpServer,
		db:        db,
		cipher:    cipher,
		endpoints: endpoints,
		recorder:  rec,
		upstream:  upstream,
		caPEM:     caPEM,
		user:       user,
		group:      group,
		cluster:    cluster,
		kubeconfig: kubeconfig,
		tokenText:  tokenText,
		baseURL:    httpServer.URL + "/k8s-access/c/alpha",
	}
}

func createCluster(t *testing.T, db *store.DB, cipher *secret.Cipher, endpoints *fakeEndpoints, upstreamURL string, caPEM []byte, name string) *store.Cluster {
	t.Helper()
	cluster, err := db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name:        name,
		AccessMode:  store.AccessModeDirect,
		DirectURL:   strptr(upstreamURL),
		DirectCAEnc: seal(t, cipher, string(caPEM)),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("upstream CA is invalid")
	}
	endpoints.set(cluster.ID, transport.Endpoint{
		URL:       upstreamURL,
		Mode:      store.AccessModeDirect,
		TLSConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	})
	if err := db.PutImpersonatorCreds(context.Background(), cluster.ID,
		sealValue(t, cipher, "sa-token"), sealValue(t, cipher, string(caPEM)),
	); err != nil {
		t.Fatalf("PutImpersonatorCreds: %v", err)
	}
	if err := db.SetClusterValidationState(context.Background(), cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	return cluster
}

func (g *testGateway) request(t *testing.T, method, path string, body io.Reader, headers http.Header) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, g.baseURL+path, body)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+g.tokenText)
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	resp, err := g.http.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func waitGatewayListener(t *testing.T, db *store.DB, appName string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var count int
		if err := db.Pool.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE application_name = $1`, appName).Scan(&count); err != nil {
			t.Fatalf("count gateway listener: %v", err)
		}
		if count > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("gateway listener did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testCipher(t *testing.T) *secret.Cipher {
	t.Helper()
	cipher, err := secret.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	return cipher
}

func seal(t *testing.T, cipher *secret.Cipher, value string) *string {
	t.Helper()
	encrypted, err := cipher.Encrypt([]byte(value))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	return &encrypted
}

func sealValue(t *testing.T, cipher *secret.Cipher, value string) string {
	t.Helper()
	encrypted, err := cipher.Encrypt([]byte(value))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	return encrypted
}

func strptr(value string) *string { return &value }
