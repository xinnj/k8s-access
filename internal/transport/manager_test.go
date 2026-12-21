package transport_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
	"github.com/xinnj/k8s-access/internal/transport"
)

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

func strptr(value string) *string { return &value }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestDirectEndpointVerifiesTLSAndServerName(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx := context.Background()

	upstream, caPEM := newTestTLSServer(t, "api.test")
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:          "direct-good",
		AccessMode:    store.AccessModeDirect,
		DirectURL:     strptr(upstream.URL),
		DirectCAEnc:   seal(t, cipher, string(caPEM)),
		TLSServerName: strptr("api.test"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	manager := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger()})
	t.Cleanup(manager.Close)
	if err := manager.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	endpoint, ok := manager.Endpoint(cluster.ID)
	if !ok {
		t.Fatal("direct endpoint is missing")
	}
	if endpoint.Mode != store.AccessModeDirect || endpoint.TLSConfig == nil {
		t.Fatalf("endpoint = %+v", endpoint)
	}
	if endpoint.TLSConfig.InsecureSkipVerify {
		t.Fatal("direct endpoint disables TLS verification")
	}
	if endpoint.TLSConfig.ServerName != "api.test" {
		t.Fatalf("ServerName = %q", endpoint.TLSConfig.ServerName)
	}

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: endpoint.TLSConfig}}
	resp, err := client.Get(upstream.URL)
	if err != nil {
		t.Fatalf("GET with verified TLS: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	wrongName := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger()})
	t.Cleanup(wrongName.Close)
	wrongCluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:          "direct-wrong-name",
		AccessMode:    store.AccessModeDirect,
		DirectURL:     strptr(upstream.URL),
		DirectCAEnc:   seal(t, cipher, string(caPEM)),
		TLSServerName: strptr("wrong.invalid"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := wrongName.ReconcileAll(ctx); err != nil {
		t.Fatalf("wrongName ReconcileAll: %v", err)
	}
	wrongEndpoint, ok := wrongName.Endpoint(wrongCluster.ID)
	if !ok {
		t.Fatal("wrong-name endpoint is missing")
	}
	wrongClient := &http.Client{Transport: &http.Transport{TLSClientConfig: wrongEndpoint.TLSConfig}}
	if resp, err := wrongClient.Get(upstream.URL); err == nil {
		_ = resp.Body.Close()
		t.Fatal("TLS request with the wrong server name succeeded")
	}
}

func TestDirectEndpointRejectsUntrustedCA(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx := context.Background()

	upstream, _ := newTestTLSServer(t, "api.test")
	_, otherCA := newTestTLSServer(t, "other.test")
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:          "direct-wrong-ca",
		AccessMode:    store.AccessModeDirect,
		DirectURL:     strptr(upstream.URL),
		DirectCAEnc:   seal(t, cipher, string(otherCA)),
		TLSServerName: strptr("api.test"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	manager := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger()})
	t.Cleanup(manager.Close)
	if err := manager.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	endpoint, ok := manager.Endpoint(cluster.ID)
	if !ok {
		t.Fatal("endpoint is missing")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: endpoint.TLSConfig}}
	if resp, err := client.Get(upstream.URL); err == nil {
		_ = resp.Body.Close()
		t.Fatal("TLS request with the wrong CA succeeded")
	}
}

func TestTunnelLifecycleAndConfigChange(t *testing.T) {
	wstunnel := findWstunnel(t)
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:              "tunnel-alpha",
		AccessMode:        store.AccessModeTunnel,
		TunnelHost:        strptr("127.0.0.1:1"),
		TunnelPrefixEnc:   seal(t, cipher, "test-prefix"),
		TunnelUser:        strptr("tunnel"),
		TunnelPasswordEnc: seal(t, cipher, "test-password"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	manager := transport.NewManager(db, cipher, transport.Options{
		WstunnelPath: wstunnel,
		ReadyTimeout: 10 * time.Second,
		Logger:       slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	t.Cleanup(manager.Close)
	if err := manager.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}

	first, ok := manager.Endpoint(cluster.ID)
	if !ok {
		t.Fatal("tunnel endpoint is missing")
	}
	firstPort := endpointPort(t, first.URL)
	waitPort(t, firstPort, true)

	if _, err := db.Pool.Exec(ctx, `UPDATE clusters SET tunnel_host = $2 WHERE id = $1`, cluster.ID, "127.0.0.1:2"); err != nil {
		t.Fatalf("update tunnel host: %v", err)
	}
	if err := manager.ReconcileAll(ctx); err != nil {
		t.Fatalf("second ReconcileAll: %v", err)
	}
	second, ok := manager.Endpoint(cluster.ID)
	if !ok {
		t.Fatal("tunnel endpoint after config change is missing")
	}
	secondPort := endpointPort(t, second.URL)
	if firstPort == secondPort {
		t.Fatalf("tunnel port did not change: %d", firstPort)
	}
	waitPort(t, secondPort, true)
	waitPort(t, firstPort, false)

	manager.Close()
	waitPort(t, secondPort, false)
}

func TestRunReconcilesOnClusterNotifications(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "notify-direct",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://127.0.0.1:6443"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	manager := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger()})
	t.Cleanup(manager.Close)
	go func() {
		_ = manager.Run(ctx)
	}()

	waitEndpoint(t, manager, cluster.ID, true)
	waitTransportListener(t, db, manager.ApplicationName())

	if err := db.SetClusterDisabled(ctx, cluster.ID, true); err != nil {
		t.Fatalf("disable cluster: %v", err)
	}
	waitEndpoint(t, manager, cluster.ID, false)

	if err := db.SetClusterDisabled(ctx, cluster.ID, false); err != nil {
		t.Fatalf("enable cluster: %v", err)
	}
	waitEndpoint(t, manager, cluster.ID, true)

	// Duplicate notifications are harmless.
	if err := db.SetClusterDisabled(ctx, cluster.ID, false); err != nil {
		t.Fatalf("duplicate enable: %v", err)
	}
	waitEndpoint(t, manager, cluster.ID, true)
}

func waitEndpoint(t *testing.T, manager *transport.Manager, id uuid.UUID, want bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		_, ok := manager.Endpoint(id)
		if ok == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("endpoint present = %v, want %v", ok, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func findWstunnel(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("WSTUNNEL_PATH"); path != "" {
		return path
	}
	if path, err := exec.LookPath("wstunnel"); err == nil {
		return path
	}
	home, err := os.UserHomeDir()
	if err == nil {
		path := filepath.Join(home, ".local", "bin", "wstunnel")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	t.Skip("wstunnel binary not found; set WSTUNNEL_PATH")
	return ""
}

func endpointPort(t *testing.T, endpoint string) int {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(endpoint, "https://"))
	if err != nil {
		t.Fatalf("parse endpoint %q: %v", endpoint, err)
	}
	var value int
	if _, err := fmt.Sscanf(port, "%d", &value); err != nil {
		t.Fatalf("parse port %q: %v", port, err)
	}
	return value
}

func waitPort(t *testing.T, port int, want bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
		}
		if (err == nil) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("port %d reachable = %v, want %v", port, err == nil, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func newTestTLSServer(t *testing.T, dnsName string) (*httptest.Server, []byte) {
	t.Helper()

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "k8s-access test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(leafKey),
	})
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("parse TLS key pair: %v", err)
	}

	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, caPEM
}

func TestRunReconnectsAndFullReconciles(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	first, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "reconnect-first",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://127.0.0.1:6443"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	manager := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger()})
	t.Cleanup(manager.Close)
	go func() {
		_ = manager.Run(ctx)
	}()

	waitEndpoint(t, manager, first.ID, true)
	waitListener(t, db, manager.ApplicationName(), true)

	if _, err := db.Pool.Exec(ctx, `
		SELECT pg_terminate_backend(pid)
		FROM pg_stat_activity
		WHERE application_name = $1 AND pid <> pg_backend_pid()`,
		manager.ApplicationName()); err != nil {
		t.Fatalf("terminate listener: %v", err)
	}

	// The listener is down, so this notification may be missed. The manager's
	// reconnect must do a full reconcile and discover the new row.
	second, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "reconnect-second",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://127.0.0.1:6444"),
	})
	if err != nil {
		t.Fatalf("CreateCluster second: %v", err)
	}
	waitEndpoint(t, manager, second.ID, true)
}

func TestRunRetriesInitialReconcileUntilSchemaExists(t *testing.T) {
	db := testdb.NewUnmigrated(t)
	cipher := testCipher(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	manager := transport.NewManager(db, cipher, transport.Options{
		Logger:       discardLogger(),
		RestartDelay: 10 * time.Millisecond,
	})
	t.Cleanup(manager.Close)

	done := make(chan error, 1)
	go func() {
		done <- manager.Run(ctx)
	}()

	// The tables do not exist yet, as on a first install where the gateway
	// starts before the portal has migrated. Run must retry, not exit.
	select {
	case err := <-done:
		t.Fatalf("Run returned before the schema existed: %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	// The portal finishes migrating after the gateway is already up.
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	waitTransportListener(t, db, manager.ApplicationName())

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "retry-direct",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://127.0.0.1:6443"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	waitEndpoint(t, manager, cluster.ID, true)
}

func waitListener(t *testing.T, db *store.DB, appName string, want bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var count int
		if err := db.Pool.QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity WHERE application_name = $1`, appName).Scan(&count); err != nil {
			t.Fatalf("count listeners: %v", err)
		}
		if (count > 0) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("listener count > 0 = %v, want %v", count > 0, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitTransportListener(t *testing.T, db *store.DB, appName string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var count int
		if err := db.Pool.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE application_name = $1`, appName).Scan(&count); err != nil {
			t.Fatalf("count transport listener: %v", err)
		}
		if count > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("transport listener did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDirectEndpointRejectsURLWithPath(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "direct-path",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://api.example:6443/prefix"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	manager := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger()})
	t.Cleanup(manager.Close)
	if err := manager.ReconcileCluster(ctx, cluster.ID); err == nil {
		t.Fatal("ReconcileCluster accepted a direct URL with a path")
	}
}

func TestDirectEndpointUsesBootstrapResultCA(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx := context.Background()

	upstream, caPEM := newTestTLSServer(t, "api.test")
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:          "direct-bootstrap-ca",
		AccessMode:    store.AccessModeDirect,
		DirectURL:     strptr(upstream.URL),
		TLSServerName: strptr("api.test"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := bootstrap.Persist(ctx, db, cipher, cluster.ID, &bootstrap.Credentials{
		CAPEM:             caPEM,
		ProvisionerToken:  []byte("provisioner-token"),
		ImpersonatorToken: []byte("impersonator-token"),
	}); err != nil {
		t.Fatalf("Persist: %v", err)
	}

	manager := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger()})
	t.Cleanup(manager.Close)
	if err := manager.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	endpoint, ok := manager.Endpoint(cluster.ID)
	if !ok {
		t.Fatal("direct endpoint is missing")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: endpoint.TLSConfig}}
	resp, err := client.Get(upstream.URL)
	if err != nil {
		t.Fatalf("GET with bootstrap result CA: %v", err)
	}
	_ = resp.Body.Close()
}

func TestLocalEndpointUsesCAFileAndServerName(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx := context.Background()

	_, caPEM := newTestTLSServer(t, "kubernetes.default.svc")
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	cluster, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}

	manager := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger(), LocalCAFile: caFile})
	t.Cleanup(manager.Close)
	if err := manager.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	endpoint, ok := manager.Endpoint(cluster.ID)
	if !ok {
		t.Fatal("local cluster has no endpoint")
	}
	if endpoint.Mode != store.AccessModeLocal {
		t.Fatalf("mode = %q, want local", endpoint.Mode)
	}
	if endpoint.URL != "https://kubernetes.default.svc" {
		t.Fatalf("URL = %q", endpoint.URL)
	}
	if endpoint.TLSConfig == nil || endpoint.TLSConfig.ServerName != "kubernetes.default.svc" {
		t.Fatalf("TLS config = %+v", endpoint.TLSConfig)
	}
}

func TestLocalEndpointRequiresCAFile(t *testing.T) {
	db := testdb.New(t)
	cipher := testCipher(t)
	ctx := context.Background()
	cluster, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	manager := transport.NewManager(db, cipher, transport.Options{Logger: discardLogger()})
	t.Cleanup(manager.Close)
	if err := manager.ReconcileAll(ctx); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if _, ok := manager.Endpoint(cluster.ID); ok {
		t.Fatal("local cluster got an endpoint without a CA file")
	}
}
