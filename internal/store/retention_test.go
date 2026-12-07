package store_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

func TestRetentionSettingsDefaults(t *testing.T) {
	db := testdb.New(t)
	settings, err := db.GetRetentionSettings(context.Background())
	if err != nil {
		t.Fatalf("GetRetentionSettings: %v", err)
	}
	if settings.AuditDays != 30 || settings.ConversationLimit != 20 {
		t.Fatalf("defaults = %d days / %d conversations, want 30 / 20",
			settings.AuditDays, settings.ConversationLimit)
	}
}

func TestRetentionSettingsUpdate(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	before, err := db.GetRetentionSettings(ctx)
	if err != nil {
		t.Fatalf("GetRetentionSettings: %v", err)
	}

	updated, err := db.UpdateRetentionSettings(ctx, 7, 5)
	if err != nil {
		t.Fatalf("UpdateRetentionSettings: %v", err)
	}
	if updated.AuditDays != 7 || updated.ConversationLimit != 5 {
		t.Fatalf("updated = %d/%d, want 7/5", updated.AuditDays, updated.ConversationLimit)
	}

	read, err := db.GetRetentionSettings(ctx)
	if err != nil {
		t.Fatalf("GetRetentionSettings after update: %v", err)
	}
	if read.AuditDays != 7 || read.ConversationLimit != 5 {
		t.Fatalf("read back = %d/%d, want 7/5", read.AuditDays, read.ConversationLimit)
	}
	if updated.UpdatedAt.Before(before.UpdatedAt) {
		t.Fatalf("updated_at moved backwards: %v before %v", updated.UpdatedAt, before.UpdatedAt)
	}
}

// seedConversations creates n conversations for one user and cluster, with increasing
// last_activity_at, and returns their IDs oldest first.
func seedConversations(t *testing.T, db *store.DB, userID, clusterID uuid.UUID, n int) []uuid.UUID {
	t.Helper()
	ctx := context.Background()
	ids := make([]uuid.UUID, 0, n)
	for i := 0; i < n; i++ {
		conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
			UserID: userID, ClusterID: clusterID, Title: fmt.Sprintf("conversation-%d", i),
		})
		if err != nil {
			t.Fatalf("CreateConversation: %v", err)
		}
		if _, err := db.Pool.Exec(ctx,
			`UPDATE assistant_conversations
			 SET last_activity_at = now() + ($2 || ' hours')::interval
			 WHERE id = $1`, conversation.ID, fmt.Sprintf("%d", i)); err != nil {
			t.Fatalf("set last_activity_at: %v", err)
		}
		ids = append(ids, conversation.ID)
	}
	return ids
}

func conversationExists(t *testing.T, db *store.DB, id uuid.UUID) bool {
	t.Helper()
	var exists bool
	if err := db.Pool.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM assistant_conversations WHERE id = $1)`, id).Scan(&exists); err != nil {
		t.Fatalf("conversation exists: %v", err)
	}
	return exists
}

func TestPruneConversationsKeepsNewestPerUserAndCluster(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	userA := createStoreTestUser(t, db, "prune-a@example.com")
	userB := createStoreTestUser(t, db, "prune-b@example.com")
	cluster1 := createStoreTestCluster(t, db, "prune-1")
	cluster2 := createStoreTestCluster(t, db, "prune-2")

	a1 := seedConversations(t, db, userA.ID, cluster1.ID, 5)
	a2 := seedConversations(t, db, userA.ID, cluster2.ID, 3)
	b1 := seedConversations(t, db, userB.ID, cluster1.ID, 4)

	// Give the oldest A/cluster1 conversation a message and a run; the delete must cascade.
	if _, err := db.AppendMessage(ctx, store.NewMessage{
		ConversationID: a1[0], Role: "user",
		Content: []byte(`[{"type":"text","text":"old"}]`),
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	if _, err := db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: a1[0], ToolCallID: "old", Command: "kubectl get pods",
		Classification: "read_only", Mode: "display", Initiator: "user", Status: "finished",
	}); err != nil {
		t.Fatalf("CreateToolRun: %v", err)
	}

	deleted, err := db.PruneAllConversations(ctx, 2)
	if err != nil {
		t.Fatalf("PruneAllConversations: %v", err)
	}
	if deleted != 6 {
		t.Fatalf("deleted = %d, want 6", deleted)
	}
	for _, id := range a1[:3] {
		if conversationExists(t, db, id) {
			t.Fatalf("old conversation %s survived", id)
		}
	}
	for _, id := range append(append(a1[3:], a2[1:]...), b1[2:]...) {
		if !conversationExists(t, db, id) {
			t.Fatalf("new conversation %s was deleted", id)
		}
	}
	var messages, runs int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM assistant_messages WHERE conversation_id = $1`, a1[0]).Scan(&messages); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM assistant_tool_runs WHERE conversation_id = $1`, a1[0]).Scan(&runs); err != nil {
		t.Fatalf("count runs: %v", err)
	}
	if messages != 0 || runs != 0 {
		t.Fatalf("cascade left %d messages and %d runs", messages, runs)
	}

	// The per-user variant only touches that pair.
	deleted, err = db.PruneConversationsForUserCluster(ctx, userA.ID, cluster1.ID, 1, uuid.Nil)
	if err != nil {
		t.Fatalf("PruneConversationsForUserCluster: %v", err)
	}
	if deleted != 1 || !conversationExists(t, db, a1[4]) {
		t.Fatalf("per-user prune deleted = %d; newest survived = %v", deleted, conversationExists(t, db, a1[4]))
	}
	if !conversationExists(t, db, a2[2]) || !conversationExists(t, db, b1[3]) {
		t.Fatal("per-user prune crossed a user or cluster boundary")
	}
}

func TestPruneConversationsDisabled(t *testing.T) {
	db := testDB(t)
	user := createStoreTestUser(t, db, "prune-off@example.com")
	cluster := createStoreTestCluster(t, db, "prune-off")
	seedConversations(t, db, user.ID, cluster.ID, 3)

	for _, keep := range []int{0, -1} {
		deleted, err := db.PruneAllConversations(context.Background(), keep)
		if err != nil {
			t.Fatalf("PruneAllConversations(%d): %v", keep, err)
		}
		if deleted != 0 {
			t.Fatalf("keep=%d deleted %d, want 0", keep, deleted)
		}
	}
}

func TestPruneConversationsAlwaysKeepsTheNewConversation(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := createStoreTestUser(t, db, "prune-new@example.com")
	cluster := createStoreTestCluster(t, db, "prune-new")
	ids := seedConversations(t, db, user.ID, cluster.ID, 4)

	// Simulate a concurrent touch: the new conversation is the oldest by activity.
	newest := ids[3]
	if _, err := db.Pool.Exec(ctx,
		`UPDATE assistant_conversations SET last_activity_at = now() - interval '1 hour' WHERE id = $1`,
		newest); err != nil {
		t.Fatalf("backdate new conversation: %v", err)
	}

	deleted, err := db.PruneConversationsForUserCluster(ctx, user.ID, cluster.ID, 2, newest)
	if err != nil {
		t.Fatalf("PruneConversationsForUserCluster: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	if !conversationExists(t, db, newest) {
		t.Fatal("the create-time prune deleted the conversation it had just created")
	}
}
