package portal

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestCreatingAConversationEnforcesTheCap(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "retention-cap")

	// Two existing conversations, the older one first.
	for i := 0; i < 2; i++ {
		conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
			UserID: admin.ID, ClusterID: cluster.ID, Title: fmt.Sprintf("old-%d", i),
		})
		if err != nil {
			t.Fatalf("CreateConversation: %v", err)
		}
		if _, err := ts.db.Pool.Exec(ctx,
			`UPDATE assistant_conversations
			 SET last_activity_at = now() - ($2 || ' hours')::interval
			 WHERE id = $1`, conversation.ID, fmt.Sprintf("%d", 2-i)); err != nil {
			t.Fatalf("backdate conversation: %v", err)
		}
	}
	if _, err := ts.db.UpdateRetentionSettings(ctx, 30, 2); err != nil {
		t.Fatalf("UpdateRetentionSettings: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations",
		map[string]any{"cluster_id": cluster.ID.String()}, login.CSRFToken)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	_ = readBody(t, resp)

	list, err := ts.db.ListConversationsForUser(ctx, admin.ID, &cluster.ID)
	if err != nil {
		t.Fatalf("ListConversationsForUser: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("conversations = %d, want 2", len(list))
	}
	// Newest first: the just-created one (empty title), then old-1. old-0 was the oldest.
	if list[0].Title != "" || list[1].Title != "old-1" {
		t.Fatalf("survivors = %q, %q; want the new one and old-1", list[0].Title, list[1].Title)
	}
}
