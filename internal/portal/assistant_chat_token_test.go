package portal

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
	"testing"

	"github.com/xinnj/k8s-access/internal/gateway"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/transport"
)

// TestMintedChatTokenIsAcceptedByGateway pins the seam between the two components: the
// portal mints a token, the executor sends it to the gateway, and the gateway must find it.
// No test covered this crossing before, and on the ci deployment this exact step answered
// 401 even though both databases and both binaries matched.
func TestMintedChatTokenIsAcceptedByGateway(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "gw-token")

	var gotAuthorization, gotUser string
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthorization = r.Header.Get("Authorization")
		gotUser = r.Header.Get("Impersonate-User")
		w.WriteHeader(http.StatusOK)
	}))
	upstream.Config.ErrorLog = log.New(io.Discard, "", 0)
	upstream.StartTLS()
	t.Cleanup(func() {
		upstream.CloseClientConnections()
		upstream.Close()
	})
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw})
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("upstream CA is invalid")
	}
	ts.endpoints.set(cluster.ID, transport.Endpoint{
		URL:       upstream.URL,
		Mode:      store.AccessModeDirect,
		TLSConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	})
	if err := ts.db.PutImpersonatorCreds(ctx, cluster.ID,
		sealForTest(t, ts, "sa-token"), sealForTest(t, ts, string(caPEM)),
	); err != nil {
		t.Fatalf("PutImpersonatorCreds: %v", err)
	}

	token, err := ts.server.mintChatToken(ctx, admin.ID, cluster.ID)
	if err != nil {
		t.Fatalf("mintChatToken: %v", err)
	}

	gw := gateway.New(ts.db, ts.cipher, ts.endpoints,
		gateway.Config{BasePath: "/k8s-access"},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	request := httptest.NewRequest(http.MethodGet,
		"/k8s-access/c/"+cluster.Name+"/api/v1/pods", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	gw.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("gateway status = %d body = %q, want 200", recorder.Code, recorder.Body.String())
	}
	if gotUser != admin.Email {
		t.Fatalf("Impersonate-User = %q, want %q", gotUser, admin.Email)
	}
	if gotAuthorization != "Bearer sa-token" {
		t.Fatalf("backend Authorization = %q", gotAuthorization)
	}
}

func sealForTest(t *testing.T, ts *apiTestServer, value string) string {
	t.Helper()
	encrypted, err := ts.cipher.Encrypt([]byte(value))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	return encrypted
}
