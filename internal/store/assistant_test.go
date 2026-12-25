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
	if conversation.ClusterName != cluster.Name {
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

	listed, err := db.ListConversationsForUser(ctx, user.ID, &cluster.ID)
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

	renamed := "renamed"
	if _, err := db.UpdateConversation(ctx, conversation.ID, user.ID, &renamed); err != nil {
		t.Fatalf("UpdateConversation: %v", err)
	}
	renamedList, err := db.ListConversationsForUser(ctx, user.ID, &cluster.ID)
	if err != nil || len(renamedList) != 1 || renamedList[0].Title != "renamed" {
		t.Fatalf("conversations after rename = %+v, %v", renamedList, err)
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

func TestRewindConversationKeepsTheTargetRun(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := createStoreTestUser(t, db, "rewind-store@example.com")
	cluster := createStoreTestCluster(t, db, "rewind-store")
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "rewind",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	appendText := func(role, text string) *store.AssistantMessage {
		t.Helper()
		message, err := db.AppendMessage(ctx, store.NewMessage{
			ConversationID: conversation.ID, Role: role,
			Content: json.RawMessage(`[{"type":"text","text":"` + text + `"}]`),
		})
		if err != nil {
			t.Fatalf("AppendMessage: %v", err)
		}
		return message
	}
	run1User := appendText("user", "first")
	run1Tool, err := db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: conversation.ID, ToolCallID: "call_1",
		Command: "kubectl get pods", Classification: "read_only",
		Mode: "analysis", Initiator: "assistant", Status: "finished",
	})
	if err != nil {
		t.Fatalf("CreateToolRun: %v", err)
	}
	if err := db.AddConversationAllowRule(ctx, conversation.ID, "keep-rule"); err != nil {
		t.Fatalf("AddConversationAllowRule: %v", err)
	}
	appendText("assistant", "first answer")

	appendText("user", "second")
	if _, err := db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: conversation.ID, ToolCallID: "call_2",
		Command: "kubectl delete pod x", Classification: "mutation",
		Mode: "display", Initiator: "assistant", Status: "finished",
	}); err != nil {
		t.Fatalf("CreateToolRun second: %v", err)
	}
	if err := db.AddConversationAllowRule(ctx, conversation.ID, "drop-rule"); err != nil {
		t.Fatalf("AddConversationAllowRule second: %v", err)
	}
	appendText("assistant", "second answer")

	if err := db.RewindConversation(ctx, conversation.ID, run1User.ID); err != nil {
		t.Fatalf("RewindConversation: %v", err)
	}
	messages, err := db.ListMessages(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 2 || messages[0].Seq != 1 || messages[1].Seq != 2 {
		t.Fatalf("messages after rewind = %+v, want the first run only", messages)
	}
	runs, err := db.ListToolRuns(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListToolRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != run1Tool.ID {
		t.Fatalf("runs after rewind = %+v, want only the first run", runs)
	}
	rules, err := db.ListConversationAllowRules(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListConversationAllowRules: %v", err)
	}
	if len(rules) != 1 || rules[0] != "keep-rule" {
		t.Fatalf("rules after rewind = %v, want only keep-rule", rules)
	}
}

func TestRewindConversationKeepsTypedCommandCard(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := createStoreTestUser(t, db, "rewind-typed@example.com")
	cluster := createStoreTestCluster(t, db, "rewind-typed")
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "typed",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	appendCommand := func(text string) *store.AssistantMessage {
		t.Helper()
		message, err := db.AppendMessage(ctx, store.NewMessage{
			ConversationID: conversation.ID, Role: "user",
			Content: json.RawMessage(`[{"type":"text","text":"` + text + `"}]`),
		})
		if err != nil {
			t.Fatalf("AppendMessage: %v", err)
		}
		return message
	}
	createRun := func(command string) *store.ToolRun {
		t.Helper()
		run, err := db.CreateToolRun(ctx, store.NewToolRun{
			ConversationID: conversation.ID, ToolCallID: "",
			Command: command, Classification: "read_only",
			Mode: "display", Initiator: "user", Status: "finished",
		})
		if err != nil {
			t.Fatalf("CreateToolRun: %v", err)
		}
		return run
	}
	first := appendCommand("kubectl -n default get pods")
	firstRun := createRun("kubectl -n default get pods")
	appendCommand("kubectl version")
	secondRun := createRun("kubectl version")

	if err := db.RewindConversation(ctx, conversation.ID, first.ID); err != nil {
		t.Fatalf("RewindConversation: %v", err)
	}
	runs, err := db.ListToolRuns(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListToolRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != firstRun.ID {
		t.Fatalf("runs after rewind = %+v, want only the first card", runs)
	}
	for _, run := range runs {
		if run.ID == secondRun.ID {
			t.Fatalf("second command card survived rewind")
		}
	}
}
