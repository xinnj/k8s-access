package portal

import (
	"context"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestMintChatTokenStoresHashAndDummyCiphertext(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
	})
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "token-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	plaintext, err := ts.server.mintChatToken(ctx, admin.ID, cluster.ID)
	if err != nil || plaintext == "" {
		t.Fatalf("mintChatToken: %q, %v", plaintext, err)
	}
	stored, err := ts.db.GetKubeconfigByHash(ctx, auth.HashToken(plaintext))
	if err != nil || stored.ClusterID != cluster.ID {
		t.Fatalf("stored = %+v, err = %v", stored, err)
	}
	listed, err := ts.db.ListKubeconfigsForUser(ctx, admin.ID)
	if err != nil || len(listed) != 0 {
		t.Fatalf("assistant token leaked into the user list: %+v, %v", listed, err)
	}
	kubeconfig, err := ts.server.executorKubeconfig("token-cluster", admin.Email, plaintext)
	if err != nil || !strings.Contains(string(kubeconfig), plaintext) {
		t.Fatalf("kubeconfig = %s, err = %v", kubeconfig, err)
	}
	if !strings.Contains(string(kubeconfig), "http://gateway.test/k8s-access/c/token-cluster") {
		t.Fatalf("kubeconfig does not point at the gateway: %s", kubeconfig)
	}
}

func TestMintChatTokenReplacesExpiredAssistantRows(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
	})
	ctx := context.Background()
	admin, _ := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "token-cleanup", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if _, err := ts.server.mintChatToken(ctx, admin.ID, cluster.ID); err != nil {
		t.Fatalf("mintChatToken first: %v", err)
	}
	// Expire the first token, then mint again.
	if _, err := ts.db.Pool.Exec(ctx,
		`UPDATE kubeconfigs SET expires_at = now() - interval '1 minute' WHERE source = 'assistant'`); err != nil {
		t.Fatalf("expire: %v", err)
	}
	if _, err := ts.server.mintChatToken(ctx, admin.ID, cluster.ID); err != nil {
		t.Fatalf("mintChatToken second: %v", err)
	}
	var count int
	if err := ts.db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM kubeconfigs WHERE source = 'assistant'`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 1 {
		t.Fatalf("assistant tokens = %d, want 1", count)
	}
}
