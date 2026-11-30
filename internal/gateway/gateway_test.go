package gateway_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/transport"
)

func TestProxyAddsImpersonationAndStripsClientHeaders(t *testing.T) {
	g := newTestGateway(t, nil)
	headers := http.Header{}
	headers.Set("Impersonate-User", "evil")
	headers.Set("Impersonate-Group", "k8s-access:admin")
	headers.Set("X-Custom", "keep")

	resp := g.request(t, http.MethodGet, "/api/v1/pods?labelSelector=app%3Dx", nil, headers)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	captured, ok := g.recorder.last()
	if !ok {
		t.Fatal("upstream did not receive the request")
	}
	if captured.Path != "/api/v1/pods" || captured.RawQuery != "labelSelector=app%3Dx" {
		t.Fatalf("path/query = %q?%q", captured.Path, captured.RawQuery)
	}
	if got := captured.Header.Values("Impersonate-User"); len(got) != 1 || got[0] != g.user.Email {
		t.Fatalf("Impersonate-User = %v, want [%s]", got, g.user.Email)
	}
	if got := captured.Header.Values("Impersonate-Group"); len(got) != 1 || got[0] != "k8s-access:payment-team" {
		t.Fatalf("Impersonate-Group = %v", got)
	}
	if got := captured.Header.Get("Authorization"); got != "Bearer sa-token" {
		t.Fatalf("Authorization = %q, want backend SA token", got)
	}
	if got := captured.Header.Get("X-Custom"); got != "keep" {
		t.Fatalf("X-Custom = %q", got)
	}
}

func TestUnknownClusterIsNotFound(t *testing.T) {
	g := newTestGateway(t, nil)
	req, _ := http.NewRequest(http.MethodGet, g.http.URL+"/k8s-access/c/missing/api/v1/pods", nil)
	req.Header.Set("Authorization", "Bearer "+g.tokenText)
	resp, err := g.http.Client().Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestDisabledClusterIsUnavailable(t *testing.T) {
	g := newTestGateway(t, nil)
	if err := g.db.SetClusterDisabled(context.Background(), g.cluster.ID, true); err != nil {
		t.Fatalf("SetClusterDisabled: %v", err)
	}
	waitStatus(t, g, http.StatusServiceUnavailable)
}

func TestInvalidTokenIsUnauthorized(t *testing.T) {
	g := newTestGateway(t, nil)
	bad := *g
	bad.tokenText = "not-a-token"
	resp := bad.request(t, http.MethodGet, "/api/v1/pods", nil, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestExpiredTokenIsUnauthorized(t *testing.T) {
	g := newTestGateway(t, nil)
	expired := time.Now().Add(-time.Minute)
	plain := "expired-token"
	if _, err := g.db.CreateKubeconfig(context.Background(), store.CreateKubeconfigParams{
		UserID: g.user.ID, ClusterID: g.cluster.ID, TokenHash: auth.HashToken(plain),
		TokenEnc: sealValue(t, g.cipher, plain), Label: "expired", ExpiresAt: &expired,
	}); err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}
	copyGateway := *g
	copyGateway.tokenText = plain
	resp := copyGateway.request(t, http.MethodGet, "/api/v1/pods", nil, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func TestDeletedKubeconfigInvalidatesCache(t *testing.T) {
	g := newTestGateway(t, nil)
	resp := g.request(t, http.MethodGet, "/api/v1/pods", nil, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d", resp.StatusCode)
	}

	if err := g.db.DeleteKubeconfigForUser(context.Background(), g.kubeconfig.ID, g.user.ID); err != nil {
		t.Fatalf("DeleteKubeconfigForUser: %v", err)
	}
	waitStatus(t, g, http.StatusUnauthorized)
}

func TestKubeconfigIsBoundToOneCluster(t *testing.T) {
	g := newTestGateway(t, nil)
	createCluster(t, g.db, g.cipher, g.endpoints, g.upstream.URL, g.caPEM, "beta")

	req, err := http.NewRequest(http.MethodGet, g.http.URL+"/k8s-access/c/beta/api/v1/pods", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+g.tokenText)
	resp, err := g.http.Client().Do(req)
	if err != nil {
		t.Fatalf("request beta: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if g.recorder.count() != 0 {
		t.Fatal("mismatched kubeconfig reached the backend")
	}
}

func TestGroupRemovalInvalidatesCache(t *testing.T) {
	g := newTestGateway(t, nil)
	resp := g.request(t, http.MethodGet, "/api/v1/pods", nil, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d", resp.StatusCode)
	}
	captured, _ := g.recorder.last()
	if len(captured.Header.Values("Impersonate-Group")) != 1 {
		t.Fatalf("initial groups = %v", captured.Header.Values("Impersonate-Group"))
	}

	if err := g.db.RemoveGroupMember(context.Background(), g.group.ID, g.user.ID); err != nil {
		t.Fatalf("RemoveGroupMember: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for {
		resp := g.request(t, http.MethodGet, "/api/v1/pods", nil, nil)
		_ = resp.Body.Close()
		captured, _ := g.recorder.last()
		if len(captured.Header.Values("Impersonate-Group")) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("groups were not removed from the proxy headers: %v", captured.Header.Values("Impersonate-Group"))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestDisabledUserInvalidatesCache(t *testing.T) {
	g := newTestGateway(t, nil)
	resp := g.request(t, http.MethodGet, "/api/v1/pods", nil, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d", resp.StatusCode)
	}
	if err := g.db.SetUserEnabled(context.Background(), g.user.ID, false); err != nil {
		t.Fatalf("SetUserEnabled: %v", err)
	}
	waitStatus(t, g, http.StatusUnauthorized)
}

func TestWrongCABackendIsBadGateway(t *testing.T) {
	g := newTestGateway(t, nil)
	badCluster := createCluster(t, g.db, g.cipher, g.endpoints, g.upstream.URL, g.caPEM, "badca")
	if _, err := g.db.PutPolicy(context.Background(), store.PutPolicyParams{
		GroupID: g.group.ID, ClusterID: badCluster.ID, Profile: store.ProfileRead,
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	// Override the endpoint with a pool that does not trust the upstream.
	g.endpoints.set(badCluster.ID, transport.Endpoint{
		URL:       g.upstream.URL,
		Mode:      store.AccessModeDirect,
		TLSConfig: &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12},
	})
	badToken := "badca-token"
	if _, err := g.db.CreateKubeconfig(context.Background(), store.CreateKubeconfigParams{
		UserID: g.user.ID, ClusterID: badCluster.ID, TokenHash: auth.HashToken(badToken),
		TokenEnc: sealValue(t, g.cipher, badToken), Label: "badca",
	}); err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}

	req, _ := http.NewRequest(http.MethodGet, g.http.URL+"/k8s-access/c/badca/api/v1/pods", nil)
	req.Header.Set("Authorization", "Bearer "+badToken)
	resp, err := g.http.Client().Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
}

func TestLargeBodyIsNotBufferedOrLimited(t *testing.T) {
	g := newTestGateway(t, nil)
	body := bytes.Repeat([]byte("x"), 900*1024)
	resp := g.request(t, http.MethodPost, "/api/v1/namespaces/payment/pods", bytes.NewReader(body), nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	captured, ok := g.recorder.last()
	if !ok || len(captured.Body) != len(body) {
		t.Fatalf("upstream body length = %d, want %d", len(captured.Body), len(body))
	}
}

func TestLongIdleStreamFlushesEarly(t *testing.T) {
	g := newTestGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("upstream is not flushable")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("start"))
		flusher.Flush()
		time.Sleep(1500 * time.Millisecond)
		_, _ = w.Write([]byte("end"))
	}))

	resp := g.request(t, http.MethodGet, "/api/v1/pods?watch=true", nil, nil)
	defer resp.Body.Close()
	start := time.Now()
	first := make([]byte, 5)
	if _, err := io.ReadFull(resp.Body, first); err != nil {
		t.Fatalf("read first chunk: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("first chunk was buffered for %v", time.Since(start))
	}
	if string(first) != "start" {
		t.Fatalf("first chunk = %q", first)
	}
	rest, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read rest: %v", err)
	}
	if string(rest) != "end" {
		t.Fatalf("rest = %q", rest)
	}
}

func TestUpgrade101IsRelayed(t *testing.T) {
	g := newTestGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Error("upstream cannot hijack")
			return
		}
		conn, rw, err := hijacker.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = rw.Flush()
		_, _ = io.Copy(conn, conn)
	}))

	u, err := url.Parse(g.http.URL)
	if err != nil {
		t.Fatalf("parse gateway URL: %v", err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Fatalf("dial gateway: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	request := fmt.Sprintf("GET /k8s-access/c/alpha/api/v1/namespaces/payment/pods/p/exec HTTP/1.1\r\n"+
		"Host: %s\r\n"+
		"Authorization: Bearer %s\r\n"+
		"Connection: Upgrade\r\n"+
		"Upgrade: websocket\r\n\r\n", u.Host, g.tokenText)
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("write request: %v", err)
	}

	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read status: %v", err)
	}
	if !strings.Contains(status, "101") {
		t.Fatalf("status line = %q, want 101", status)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}

	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write tunnel data: %v", err)
	}
	echo := make([]byte, 4)
	if _, err := io.ReadFull(reader, echo); err != nil {
		t.Fatalf("read tunnel echo: %v", err)
	}
	if string(echo) != "ping" {
		t.Fatalf("echo = %q", echo)
	}
}

func waitStatus(t *testing.T, g *testGateway, want int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp := g.request(t, http.MethodGet, "/api/v1/pods", nil, nil)
		_ = resp.Body.Close()
		if resp.StatusCode == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %d, want %d", resp.StatusCode, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
