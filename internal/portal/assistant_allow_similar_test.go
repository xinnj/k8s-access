package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestDecisionRejectsUnknownDecisionValue(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t, nil, nil)
	id := uuid.New().String()
	for _, path := range []string{
		"/api/v1/me/assistant/conversations/" + conversationID + "/tool-runs/" + id + "/decision",
		"/api/v1/me/assistant/conversations/" + conversationID + "/mcp-calls/" + id + "/decision",
	} {
		resp := ts.doJSON(t, http.MethodPost, path, map[string]any{"decision": "maybe"}, login.CSRFToken)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400; body = %s", path, resp.StatusCode, body)
		}
		if !strings.Contains(body, "decision must be approve, deny or approve_similar") {
			t.Errorf("%s body = %s", path, body)
		}
	}
}

func toolTurnWithID(id, command string) provider.Response {
	input, _ := json.Marshal(map[string]any{
		"command": command, "read_output": true, "purpose": "check",
	})
	return provider.Response{
		StopReason: "tool_use",
		Content:    []provider.Block{{Type: "tool_call", ToolCallID: id, ToolName: "run_command", Input: input}},
	}
}

// After the user allows all similar, the next similar command runs without a card.
func TestChatAllowSimilarAutoApprovesLaterCommands(t *testing.T) {
	ts, login, _, fakeExecutor, conversationID := setupAssistantRun(t, []provider.Response{
		toolTurnWithID("c1", "kubectl delete pod a -n default"),
		toolTurnWithID("c2", "kubectl delete pod b -n default"),
		textTurn("done"),
	}, []assistant.ExecResult{{ExitCode: 0}, {ExitCode: 0}})

	bodyDone := make(chan string, 1)
	go func() {
		resp := startAssistantRun(t, ts, login, conversationID, "delete the pods")
		if resp.StatusCode != http.StatusOK {
			bodyDone <- ""
			return
		}
		bodyDone <- readBody(t, resp)
	}()
	runID := waitForAwaitingConfirmation(t, ts, conversationID, 30*time.Second)
	if runID == "" {
		t.Fatal("no pending confirmation")
	}
	decision := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/tool-runs/"+runID+"/decision",
		map[string]any{"decision": "approve_similar"}, login.CSRFToken)
	if decision.StatusCode != http.StatusNoContent {
		t.Fatalf("decision status = %d", decision.StatusCode)
	}
	var body string
	select {
	case body = <-bodyDone:
	case <-time.After(15 * time.Second):
		denyPendingConfirmations(t, ts, login, conversationID)
		t.Fatal("the second similar command waited for confirmation")
	}
	if got := strings.Count(body, "confirmation_required"); got != 1 {
		t.Fatalf("confirmation_required events = %d, want 1:\n%s", got, body)
	}
	if fakeExecutor.count() != 2 {
		t.Fatalf("executor calls = %d, want 2", fakeExecutor.count())
	}
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(runs) != 2 {
		t.Fatalf("tool runs = %+v, err = %v", runs, err)
	}
	for _, run := range runs {
		if run.Status != "finished" {
			t.Fatalf("run %s status = %q, want finished", run.ID, run.Status)
		}
	}
	rules, err := ts.db.ListConversationAllowRules(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(rules) != 1 || rules[0] != "cmd:kubectl|delete|pod|default" {
		t.Fatalf("allow rules = %v, err = %v", rules, err)
	}
}

// A typed command's approve_similar allows the next similar typed command too.
func TestTypedAllowSimilarRunsLaterSimilarCommand(t *testing.T) {
	ts, login, _, fakeExecutor, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: 0}, {ExitCode: 0}})
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}

	done := make(chan string, 1)
	go func() {
		resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
			"cluster_id": cluster.ID.String(), "content": "kubectl delete pod a -n default",
		}, login.CSRFToken)
		if resp.StatusCode != http.StatusOK {
			done <- ""
			return
		}
		done <- readBody(t, resp)
	}()

	var conversationID, runID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && runID == "" {
		list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
		if err == nil && len(list) == 1 {
			runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
			if err == nil && len(runs) == 1 && runs[0].Status == "awaiting_confirmation" {
				conversationID = list[0].ID.String()
				runID = runs[0].ID.String()
			}
		}
		if runID == "" {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if runID == "" {
		t.Fatal("no pending confirmation row appeared")
	}
	decision := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/tool-runs/"+runID+"/decision",
		map[string]any{"decision": "approve_similar"}, login.CSRFToken)
	_ = readBody(t, decision)
	if decision.StatusCode != http.StatusNoContent {
		t.Fatalf("decision status = %d, want 204", decision.StatusCode)
	}
	<-done

	type secondResult struct {
		status int
		body   string
	}
	secondDone := make(chan secondResult, 1)
	go func() {
		resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
			"cluster_id": cluster.ID.String(), "content": "kubectl delete pod b -n default",
		}, login.CSRFToken)
		secondDone <- secondResult{status: resp.StatusCode, body: readBody(t, resp)}
	}()
	var second secondResult
	select {
	case second = <-secondDone:
	case <-time.After(15 * time.Second):
		denyPendingConfirmations(t, ts, login, conversationID)
		t.Fatal("second similar typed command waited for confirmation")
	}
	body := second.body
	if second.status != http.StatusOK {
		t.Fatalf("second command status = %d, body = %s", second.status, body)
	}
	if strings.Contains(body, "confirmation_required") {
		t.Fatalf("second similar typed command asked for confirmation:\n%s", body)
	}
	if !strings.Contains(body, "command_started") {
		t.Fatalf("second typed command did not start:\n%s", body)
	}
	if fakeExecutor.count() != 2 {
		t.Fatalf("executor calls = %d, want 2", fakeExecutor.count())
	}
}

// A rule allowed in one conversation does not apply to another conversation.
func TestAllowRuleIsConversationScoped(t *testing.T) {
	ts, login, _, fakeExecutor, conversationA := setupAssistantRun(t, []provider.Response{
		toolTurnWithID("c1", "kubectl delete pod a -n default"),
		textTurn("done"),
	}, []assistant.ExecResult{{ExitCode: 0}})
	admin, conversation := loadLogRun(t, ts, conversationA)
	if err := ts.db.AddConversationAllowRule(context.Background(), conversation.ID, "cmd:kubectl|delete|pod|default"); err != nil {
		t.Fatalf("AddConversationAllowRule: %v", err)
	}
	other, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
		UserID: admin.ID, ClusterID: conversation.ClusterID, Title: "other",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	bodyDone := make(chan string, 1)
	go func() {
		resp := startAssistantRun(t, ts, login, other.ID.String(), "delete a pod")
		if resp.StatusCode != http.StatusOK {
			bodyDone <- ""
			return
		}
		bodyDone <- readBody(t, resp)
	}()
	runID := waitForAwaitingConfirmation(t, ts, other.ID.String(), 30*time.Second)
	if runID == "" {
		<-bodyDone
		t.Fatal("other conversation auto-approved the command")
	}
	deny := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+other.ID.String()+"/tool-runs/"+runID+"/decision",
		map[string]any{"decision": "deny"}, login.CSRFToken)
	_ = readBody(t, deny)
	select {
	case <-bodyDone:
	case <-time.After(15 * time.Second):
		t.Fatal("run did not finish after deny")
	}
	if fakeExecutor.count() != 0 {
		t.Fatalf("executor calls = %d, want 0 before approval", fakeExecutor.count())
	}
}

// denyPendingConfirmations cancels any awaiting confirmation so a failed run can end
// and the test server can close.
func denyPendingConfirmations(t *testing.T, ts *apiTestServer, login loginResponse, conversationID string) {
	t.Helper()
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		return
	}
	for _, run := range runs {
		if run.Status != "awaiting_confirmation" {
			continue
		}
		deny := ts.doJSON(t, http.MethodPost,
			"/api/v1/me/assistant/conversations/"+conversationID+"/tool-runs/"+run.ID.String()+"/decision",
			map[string]any{"decision": "deny"}, login.CSRFToken)
		_ = readBody(t, deny)
	}
}

// After the user allows all similar for one MCP call, the same server+tool call in
// the conversation runs without a card.
func TestMCPAllowSimilarAutoApprovesLaterCalls(t *testing.T) {
	ts, login, _, fake, _, conversation := setupMCPRun(t, []provider.Response{
		mcpToolTurn("c1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
		mcpToolTurn("c2", "mcp_support_ask_agent", `{"sessionId":"s1","text":"again"}`),
		textTurn("done"),
	}, false, false)
	conversationID := conversation.ID.String()
	resp := startAssistantRun(t, ts, login, conversationID, "ask support")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat status = %d", resp.StatusCode)
	}
	stream := newSSEStream(t, resp)
	confirmation, seen := stream.waitFor(t, "mcp_confirmation_required", 5*time.Second)
	if confirmation.MCPCallID == "" {
		t.Fatalf("mcp_confirmation_required = %+v", confirmation)
	}
	decideMCPCall(t, ts, login, conversationID, confirmation.MCPCallID, "approve_similar")

	events := append([]assistant.Event{}, seen...)
	deadline := time.After(20 * time.Second)
	for {
		select {
		case event, ok := <-stream.events:
			if !ok {
				goto done
			}
			events = append(events, event)
			if event.Type == "mcp_confirmation_required" {
				// The rule was not applied: deny the unexpected card so the run ends.
				decideMCPCall(t, ts, login, conversationID, event.MCPCallID, "deny")
			}
		case <-deadline:
			t.Fatal("timed out waiting for the run to finish")
		}
	}
done:
	if got := len(mcpEventsOfType(events, "mcp_confirmation_required")); got != 1 {
		t.Fatalf("mcp_confirmation_required events = %d, want 1", got)
	}
	if got := len(mcpEventsOfType(events, "mcp_call_started")); got != 2 {
		t.Fatalf("mcp_call_started events = %d, want 2: %+v", got, events)
	}
	if fake.toolsCallCount() != 2 {
		t.Fatalf("MCP tools/call count = %d, want 2", fake.toolsCallCount())
	}
	rules, err := ts.db.ListConversationAllowRules(context.Background(), conversation.ID)
	if err != nil || len(rules) != 1 || rules[0] != "mcp|support|ask_agent" {
		t.Fatalf("allow rules = %v, err = %v", rules, err)
	}
}
