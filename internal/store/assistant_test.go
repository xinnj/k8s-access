package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestAssistantConversationMessagesAndRuns(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := createStoreTestUser(t, db, "assistant-store@example.com")
	cluster := createStoreTestCluster(t, db, "assistant-store")

	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "logs",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if conversation.ClusterName != cluster.Name || conversation.Status != "active" {
		t.Fatalf("conversation = %+v", conversation)
	}

	first, err := db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversation.ID, Role: "user",
		Content: json.RawMessage(`[{"type":"text","text":"show logs"}]`),
	})
	if err != nil {
		t.Fatalf("AppendMessage first: %v", err)
	}
	second, err := db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversation.ID, Role: "assistant",
		Content: json.RawMessage(`[{"type":"text","text":"ok"}]`),
	})
	if err != nil {
		t.Fatalf("AppendMessage second: %v", err)
	}
	if first.Seq != 1 || second.Seq != 2 {
		t.Fatalf("seq = %d, %d; want 1, 2", first.Seq, second.Seq)
	}

	run, err := db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: conversation.ID, ToolCallID: "call_1",
		Command: "kubectl get pods", Classification: "read_only",
		Mode: "analysis", Initiator: "assistant", Status: "running",
	})
	if err != nil {
		t.Fatalf("CreateToolRun: %v", err)
	}
	exit := 0
	output := "NAME READY"
	if err := db.UpdateToolRun(ctx, run.ID, store.ToolRunUpdate{
		Status: "finished", ExitCode: &exit, Output: &output,
	}); err != nil {
		t.Fatalf("UpdateToolRun: %v", err)
	}
	runs, err := db.ListToolRuns(ctx, conversation.ID)
	if err != nil || len(runs) != 1 || runs[0].Status != "finished" || runs[0].Output != output {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}

	listed, err := db.ListConversationsForUser(ctx, user.ID, &cluster.ID, false)
	if err != nil || len(listed) != 1 || listed[0].ID != conversation.ID {
		t.Fatalf("conversations = %+v, err = %v", listed, err)
	}

	other := createStoreTestUser(t, db, "assistant-other@example.com")
	if _, err := db.GetConversationForUser(ctx, conversation.ID, other.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign conversation err = %v, want ErrNotFound", err)
	}
	if _, err := db.GetToolRunForUser(ctx, run.ID, other.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign tool run err = %v, want ErrNotFound", err)
	}

	archived := "archived"
	if _, err := db.UpdateConversation(ctx, conversation.ID, user.ID, nil, &archived); err != nil {
		t.Fatalf("UpdateConversation archive: %v", err)
	}
	active, err := db.ListConversationsForUser(ctx, user.ID, &cluster.ID, false)
	if err != nil || len(active) != 0 {
		t.Fatalf("archived conversation listed: %+v, %v", active, err)
	}
	all, err := db.ListConversationsForUser(ctx, user.ID, &cluster.ID, true)
	if err != nil || len(all) != 1 {
		t.Fatalf("include_archived conversations = %+v, %v", all, err)
	}

	if err := db.DeleteConversationForUser(ctx, conversation.ID, user.ID); err != nil {
		t.Fatalf("DeleteConversationForUser: %v", err)
	}
	remaining, err := db.ListMessages(ctx, conversation.ID)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("messages after delete = %+v, err = %v", remaining, err)
	}
}

func TestMarkRunningToolRunsInterrupted(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := createStoreTestUser(t, db, "assistant-interrupt@example.com")
	cluster := createStoreTestCluster(t, db, "assistant-interrupt")
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID,
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	for _, status := range []string{"running", "awaiting_confirmation", "finished"} {
		if _, err := db.CreateToolRun(ctx, store.NewToolRun{
			ConversationID: conversation.ID, Command: "kubectl get pods",
			Classification: "read_only", Mode: "display", Initiator: "assistant", Status: status,
		}); err != nil {
			t.Fatalf("CreateToolRun(%s): %v", status, err)
		}
	}
	count, err := db.MarkRunningToolRunsInterrupted(ctx)
	if err != nil || count != 2 {
		t.Fatalf("interrupted = %d, err = %v; want 2", count, err)
	}
	runs, err := db.ListToolRuns(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListToolRuns: %v", err)
	}
	interrupted := 0
	for _, run := range runs {
		if run.Status == "interrupted" {
			interrupted++
		}
	}
	if interrupted != 2 {
		t.Fatalf("interrupted runs = %d, want 2", interrupted)
	}
}

func TestLLMSettingsRoundTrip(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	if _, err := db.GetLLMSettings(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get unset settings err = %v, want ErrNotFound", err)
	}
	settings := store.LLMSettings{
		Provider: "anthropic", BaseURL: "https://api.anthropic.com",
		Model: "claude-opus-5-5", APIKeyEnc: "v1:cipher",
		MaxOutputTokens: 8192, TimeoutSeconds: 90, Enabled: true,
	}
	if err := db.SaveLLMSettings(ctx, settings); err != nil {
		t.Fatalf("SaveLLMSettings: %v", err)
	}
	got, err := db.GetLLMSettings(ctx)
	if err != nil || got.Model != settings.Model || got.MaxOutputTokens != 8192 || !got.Enabled {
		t.Fatalf("settings = %+v, err = %v", got, err)
	}
	settings.Enabled = false
	settings.Model = "claude-sonnet-5-5"
	if err := db.SaveLLMSettings(ctx, settings); err != nil {
		t.Fatalf("SaveLLMSettings update: %v", err)
	}
	got, err = db.GetLLMSettings(ctx)
	if err != nil || got.Enabled || got.Model != "claude-sonnet-5-5" {
		t.Fatalf("settings update = %+v, err = %v", got, err)
	}
}
