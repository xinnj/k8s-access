package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestAssistantEndToEndWithFakeProviderAndExecutor(t *testing.T) {
	ts, login, fakeProvider, fakeExecutor, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl get pods"), textTurn("There are pods.")},
		[]assistant.ExecResult{{ExitCode: 0}})

	resp := startAssistantRun(t, ts, login, conversationID, "what pods exist?")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	for _, want := range []string{"text_delta", "command_started", "command_finished", "run_finished"} {
		if !strings.Contains(body, want) {
			t.Fatalf("sse missing %q: %s", want, body)
		}
	}
	if len(fakeProvider.responses) != 2 || fakeExecutor.count() != 1 {
		t.Fatalf("provider turns = %d, executor calls = %d", fakeProvider.calls, fakeExecutor.count())
	}
	if strings.Join(fakeExecutor.requests[0].Argv, " ") != "kubectl get pods" {
		t.Fatalf("argv = %v", fakeExecutor.requests[0].Argv)
	}

	ctx := context.Background()
	messages, err := ts.db.ListMessages(ctx, mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 4 {
		t.Fatalf("messages = %d, want 4 (user, assistant, tool, assistant): %+v", len(messages), messages)
	}
	if messages[0].Role != "user" || messages[3].Role != "assistant" {
		t.Fatalf("roles = %s/%s", messages[0].Role, messages[3].Role)
	}
	runs, err := ts.db.ListToolRuns(ctx, mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 || runs[0].Status != "finished" {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}

	events, err := ts.db.ListAudit(ctx, 50)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	found := false
	for _, event := range events {
		if event.Action != "assistant.command" {
			continue
		}
		found = true
		detail := string(event.Detail)
		if !strings.Contains(detail, "kubectl get pods") || !strings.Contains(detail, `"analysis"`) {
			t.Fatalf("audit detail = %s", detail)
		}
		if strings.Contains(detail, "NAME READY") {
			t.Fatalf("audit leaked output: %s", detail)
		}
	}
	if !found {
		t.Fatal("no assistant.command audit event")
	}
}

func TestConversationMessagesWithholdsSensitiveOutputOnLaterTurns(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{textTurn("ok")}, []assistant.ExecResult{{ExitCode: 0}})
	ctx := context.Background()
	conversationUUID := mustUUID(t, conversationID)

	run, err := ts.db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: conversationUUID, ToolCallID: "c1", Command: "kubectl get secret db -o yaml",
		Classification: "read_only", Mode: "analysis", Initiator: "assistant", Status: "running",
	})
	if err != nil {
		t.Fatalf("CreateToolRun: %v", err)
	}
	sensitive := true
	finished := time.Now()
	exit := 0
	secret := "apiVersion: v1\ndata:\n  password: c2VjcmV0"
	if err := ts.db.UpdateToolRun(ctx, run.ID, store.ToolRunUpdate{
		Status: "finished", Sensitive: &sensitive, Output: &secret,
		ExitCode: &exit, FinishedAt: &finished,
	}); err != nil {
		t.Fatalf("UpdateToolRun: %v", err)
	}
	// Store the tool result exactly as production does (json.Marshal of
	// provider.Block, which has no json tags) so the lookup by tool call id is
	// exercised rather than silently missing.
	stored, err := json.Marshal([]provider.Block{
		{Type: "tool_result", ToolCallID: "c1", Text: "placeholder"},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversationUUID, Role: "assistant", Content: stored,
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	messages, err := ts.server.conversationMessages(ctx, conversationUUID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	sawToolResult := false
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == "tool_result" {
				sawToolResult = true
			}
			if strings.Contains(block.Text, "c2VjcmV0") {
				t.Fatalf("sensitive output reached the model context: %q", block.Text)
			}
		}
	}
	if !sawToolResult {
		t.Fatalf("tool result was not rebuilt, so withholding was never exercised: %+v", messages)
	}
}

func TestRunSendsEachUserMessageOnce(t *testing.T) {
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
		[]provider.Response{textTurn("hello")}, []assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "unique phrase 12345")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if len(fakeProvider.requests) != 1 {
		t.Fatalf("provider calls = %d", len(fakeProvider.requests))
	}
	count := 0
	for _, message := range fakeProvider.requests[0].Messages {
		for _, block := range message.Content {
			if strings.Contains(block.Text, "unique phrase 12345") {
				count++
			}
		}
	}
	if count != 1 {
		t.Fatalf("user message appears %d times in the provider request, want 1", count)
	}
}

func TestConfirmationCannotStartWhenAnotherRunIsActive(t *testing.T) {
	previous := confirmationTimeout
	confirmationTimeout = 2 * time.Second
	t.Cleanup(func() { confirmationTimeout = previous })

	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl delete pod web-0"), textTurn("not done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	requestDone := make(chan *http.Response, 1)
	go func() {
		requestDone <- startAssistantRun(t, ts, login, conversationID, "delete it")
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !hasAwaitingConfirmation(t, ts, conversationID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !hasAwaitingConfirmation(t, ts, conversationID) {
		t.Fatal("no pending confirmation")
	}
	second := startAssistantRun(t, ts, login, conversationID, "another message")
	if second.StatusCode != http.StatusConflict {
		t.Fatalf("second message status = %d, want 409", second.StatusCode)
	}
	_ = readBody(t, second)
	resp := <-requestDone
	_ = readBody(t, resp)
	if executorFake.count() != 0 {
		t.Fatalf("executor calls = %d, want 0", executorFake.count())
	}
}

func hasAwaitingConfirmation(t *testing.T, ts *apiTestServer, conversationID string) bool {
	t.Helper()
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		return false
	}
	for _, run := range runs {
		if run.Status == "awaiting_confirmation" {
			return true
		}
	}
	return false
}
