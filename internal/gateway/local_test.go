package gateway_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/gateway"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
	"github.com/xinnj/k8s-access/internal/transport"
)

func pemCert(server *httptest.Server) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
}

func TestGatewayLocalClusterReadsRotatedTokenFile(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	rec := &recorder{}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(rec.serveHTTP))
	upstream.Config.ErrorLog = log.New(io.Discard, "", 0)
	upstream.StartTLS()
	t.Cleanup(func() { upstream.CloseClientConnections(); upstream.Close() })

	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("local-sa-token-one\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemCert(upstream)) {
		t.Fatal("invalid upstream CA")
	}
	local, err := db.EnsureLocalCluster(context.Background(), store.LocalClusterName, "")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	endpoints := newFakeEndpoints()
	endpoints.set(local.ID, transport.Endpoint{
		URL: upstream.URL, Mode: store.AccessModeLocal,
		TLSConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	})

	user, err := db.CreateUser(context.Background(), store.CreateUserParams{Email: "local-user@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	group, err := db.CreateGroup(context.Background(), "local-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := db.AddGroupMember(context.Background(), group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	if _, err := db.PutPolicy(context.Background(), store.PutPolicyParams{
		GroupID: group.ID, ClusterID: local.ID, Profile: store.ProfileRead, Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	token := "local-platform-token"
	if _, err := db.CreateKubeconfig(context.Background(), store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: local.ID, TokenHash: auth.HashToken(token),
		TokenEnc: sealValue(t, cipher, token), Label: "local",
	}); err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}

	server := gateway.New(db, cipher, endpoints, gateway.Config{
		BasePath:       "/k8s-access",
		LocalTokenFile: tokenFile,
	}, discardLogger())
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() { httpServer.CloseClientConnections(); httpServer.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = server.Run(ctx) }()
	waitGatewayListener(t, db, server.ApplicationName())

	request := func() *http.Response {
		req, _ := http.NewRequest(http.MethodGet, httpServer.URL+"/k8s-access/c/local/api/v1/pods", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := httpServer.Client().Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		return resp
	}

	resp := request()
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	captured, ok := rec.last()
	if !ok {
		t.Fatal("upstream did not receive the request")
	}
	if got := captured.Header.Get("Authorization"); got != "Bearer local-sa-token-one" {
		t.Fatalf("Authorization = %q, want the first projected token", got)
	}

	if err := os.WriteFile(tokenFile, []byte("local-sa-token-two\n"), 0o600); err != nil {
		t.Fatalf("rotate token: %v", err)
	}
	resp = request()
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status after rotation = %d, want 200", resp.StatusCode)
	}
	captured, _ = rec.last()
	if got := captured.Header.Get("Authorization"); got != "Bearer local-sa-token-two" {
		t.Fatalf("Authorization after rotation = %q, want the rotated token", got)
	}
}
