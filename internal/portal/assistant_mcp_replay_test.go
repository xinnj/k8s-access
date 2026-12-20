package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

// storeMCPReplayCall seeds one assistant_mcp_calls row in the requested final state.
func storeMCPReplayCall(t *testing.T, ts *apiTestServer, conversationID uuid.UUID,
	toolCallID, server, tool, status, output, reason string, isError bool) *store.MCPCall {
	t.Helper()
	ctx := context.Background()
	call, err := ts.db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: conversationID,
		ToolCallID:     toolCallID,
		ServerName:     server,
		ToolName:       tool,
		Arguments:      json.RawMessage(`{"question":"status"}`),
		AutoRun:        true,
		Status:         "running",
	})
	if err != nil {
		t.Fatalf("CreateMCPCall: %v", err)
	}
	outputBytes := int64(len(output))
	update := store.MCPCallUpdate{
		Status: status, IsError: &isError, Output: &output,
		OutputBytes: &outputBytes, Reason: &reason,
	}
	if status != "awaiting_confirmation" {
		started := time.Now()
		update.StartedAt = &started
	}
	if status == "finished" || status == "failed" || status == "denied" || status == "interrupted" {
		finished := time.Now()
		update.FinishedAt = &finished
	}
	if err := ts.db.UpdateMCPCall(ctx, call.ID, update); err != nil {
		t.Fatalf("UpdateMCPCall: %v", err)
	}
	return call
}

// appendMCPReplayTurn stores the assistant tool_call message and the user-role
// tool_result message the way the agent loop does.
func appendMCPReplayTurn(t *testing.T, ts *apiTestServer, conversationID uuid.UUID,
	toolCallID, toolName, resultText string, isError bool) {
	t.Helper()
	ctx := context.Background()
	callContent, err := json.Marshal([]provider.Block{{
		Type: "tool_call", ToolCallID: toolCallID, ToolName: toolName,
		Input: json.RawMessage(`{"question":"status"}`),
	}})
	if err != nil {
		t.Fatalf("marshal tool call: %v", err)
	}
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversationID, Role: "assistant", Content: callContent,
	}); err != nil {
		t.Fatalf("AppendMessage tool call: %v", err)
	}
	resultContent, err := json.Marshal([]provider.Block{{
		Type: "tool_result", ToolCallID: toolCallID, Text: resultText, IsError: isError,
	}})
	if err != nil {
		t.Fatalf("marshal tool result: %v", err)
	}
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversationID, Role: "user", Content: resultContent,
	}); err != nil {
		t.Fatalf("AppendMessage tool result: %v", err)
	}
}

// mcpReplayResults maps each tool result in a rebuilt history by tool call id.
func mcpReplayResults(t *testing.T, messages []provider.Message) map[string]provider.Block {
	t.Helper()
	results := make(map[string]provider.Block)
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == "tool_result" {
				results[block.ToolCallID] = block
			}
		}
	}
	return results
}

func TestConversationMessagesMCPResultStates(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	ctx := context.Background()
	convID := mustUUID(t, conversationID)

	storeMCPReplayCall(t, ts, convID, "mcp-older", "github", "list_issues",
		"finished", "older result", "", false)
	appendMCPReplayTurn(t, ts, convID, "mcp-older", "mcp_github_list_issues", "placeholder", false)
	storeMCPReplayCall(t, ts, convID, "mcp-recent", "support", "ask_agent",
		"finished", "recent result", "", false)
	appendMCPReplayTurn(t, ts, convID, "mcp-recent", "mcp_support_ask_agent", "placeholder", false)
	storeMCPReplayCall(t, ts, convID, "mcp-error", "support", "ask_agent",
		"finished", "bad request", "", true)
	appendMCPReplayTurn(t, ts, convID, "mcp-error", "mcp_support_ask_agent", "placeholder", true)
	storeMCPReplayCall(t, ts, convID, "mcp-failed", "support", "ask_agent",
		"failed", "", "boom", true)
	appendMCPReplayTurn(t, ts, convID, "mcp-failed", "mcp_support_ask_agent", "placeholder", true)
	storeMCPReplayCall(t, ts, convID, "mcp-denied", "support", "ask_agent",
		"denied", "", "denied", false)
	appendMCPReplayTurn(t, ts, convID, "mcp-denied", "mcp_support_ask_agent", "placeholder", true)
	storeMCPReplayCall(t, ts, convID, "mcp-interrupted", "support", "ask_agent",
		"interrupted", "", "interrupted by the user", false)
	appendMCPReplayTurn(t, ts, convID, "mcp-interrupted", "mcp_support_ask_agent", "placeholder", true)
	// No stored row for the missing call; the tool_call name marks it as MCP.
	appendMCPReplayTurn(t, ts, convID, "mcp-missing", "mcp_missing", "placeholder", true)
	// Wait has no stored row and must keep its stored text.
	appendMCPReplayTurn(t, ts, convID, "wait-1", assistant.WaitToolName, "waited 10 seconds", false)

	messages, err := ts.server.conversationMessages(ctx, convID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	results := mcpReplayResults(t, messages)
	want := map[string]string{
		"mcp-older":       "older result",
		"mcp-recent":      "recent result",
		"mcp-error":       "bad request",
		"mcp-failed":      "MCP server support failed: boom",
		"mcp-denied":      deniedMCPCallMarker,
		"mcp-interrupted": "[MCP tool call did not finish: interrupted]",
		"mcp-missing":     missingMCPCallMarker,
		"wait-1":          "waited 10 seconds",
	}
	for id, expected := range want {
		block, ok := results[id]
		if !ok {
			t.Fatalf("tool result %s missing from history", id)
		}
		if block.Text != expected {
			t.Fatalf("tool result %s = %q, want %q", id, block.Text, expected)
		}
	}
	for id, block := range results {
		if block.Text == assistant.WithheldMarker || block.Text == clearedOutputMarker {
			t.Fatalf("tool result %s fell through to a command marker: %q", id, block.Text)
		}
	}
}

func TestConversationMessagesMCPUnfinishedStatusesAndWaitError(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	ctx := context.Background()
	convID := mustUUID(t, conversationID)

	storeMCPReplayCall(t, ts, convID, "mcp-awaiting", "support", "ask_agent",
		"awaiting_confirmation", "", "", false)
	appendMCPReplayTurn(t, ts, convID, "mcp-awaiting", "mcp_support_ask_agent", "placeholder", true)
	storeMCPReplayCall(t, ts, convID, "mcp-running", "support", "ask_agent",
		"running", "", "", false)
	appendMCPReplayTurn(t, ts, convID, "mcp-running", "mcp_support_ask_agent", "placeholder", true)
	storeMCPReplayCall(t, ts, convID, "mcp-failed-blank", "support", "ask_agent",
		"failed", "", "", true)
	appendMCPReplayTurn(t, ts, convID, "mcp-failed-blank", "mcp_support_ask_agent", "placeholder", true)
	appendMCPReplayTurn(t, ts, convID, "wait-err", assistant.WaitToolName, "wait interrupted", true)

	messages, err := ts.server.conversationMessages(ctx, convID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	results := mcpReplayResults(t, messages)
	for id, expected := range map[string]string{
		"mcp-awaiting":     "[MCP tool call did not finish: awaiting_confirmation]",
		"mcp-running":      "[MCP tool call did not finish: running]",
		"mcp-failed-blank": "[MCP tool call failed]",
		"wait-err":         "wait interrupted",
	} {
		if got := results[id].Text; got != expected {
			t.Fatalf("tool result %s = %q, want %q", id, got, expected)
		}
	}
}

func TestConversationMessagesMCPSharesReplayBudget(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	base, err := ts.db.GetConversationForUser(ctx, mustUUID(t, conversationID), admin.ID)
	if err != nil {
		t.Fatalf("GetConversationForUser: %v", err)
	}
	newConversation := func() uuid.UUID {
		conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
			UserID: admin.ID, ClusterID: base.ClusterID, Title: "mcp replay budget",
		})
		if err != nil {
			t.Fatalf("CreateConversation: %v", err)
		}
		return conversation.ID
	}
	storeOlderMCP := func(convID uuid.UUID, output string) {
		storeMCPReplayCall(t, ts, convID, "mcp-old", "github", "list_issues",
			"finished", output, "", false)
		appendMCPReplayTurn(t, ts, convID, "mcp-old", "mcp_github_list_issues", "placeholder", false)
	}
	// storeNewerResult stores one successful replayable result, cycling commands, log
	// searches and MCP calls, so the shared budget spans all three kinds.
	storeNewerResult := func(convID uuid.UUID, index int) {
		switch index % 3 {
		case 0:
			storeAnalysisCommandTurn(t, ts, convID,
				fmt.Sprintf("cmd-%02d", index), fmt.Sprintf("cmd-output-%02d", index))
		case 1:
			storeLogSearchTurn(t, ts, convID,
				fmt.Sprintf("log-%02d", index), fmt.Sprintf("log-output-%02d", index), "finished")
		case 2:
			id := fmt.Sprintf("mcp-%02d", index)
			storeMCPReplayCall(t, ts, convID, id, "support", "ask_agent",
				"finished", fmt.Sprintf("mcp-output-%02d", index), "", false)
			appendMCPReplayTurn(t, ts, convID, id, "mcp_support_ask_agent", "placeholder", false)
		}
	}
	rebuilt := func(convID uuid.UUID) map[string]provider.Block {
		messages, err := ts.server.conversationMessages(ctx, convID)
		if err != nil {
			t.Fatalf("conversationMessages: %v", err)
		}
		return mcpReplayResults(t, messages)
	}

	t.Run("twelve newer results evict the older MCP result", func(t *testing.T) {
		convID := newConversation()
		storeOlderMCP(convID, "older mcp output")
		for i := 0; i < maxReplayedToolOutputs; i++ {
			storeNewerResult(convID, i)
		}
		results := rebuilt(convID)
		if got := results["mcp-old"].Text; got != clearedMCPCallMarker {
			t.Fatalf("older MCP result = %q, want cleared marker", got)
		}
		for id, expected := range map[string]string{
			"cmd-09": "cmd-output-09",
			"log-10": "log-output-10",
			"mcp-11": "mcp-output-11",
		} {
			if got := results[id].Text; got != expected {
				t.Fatalf("newest result %s = %q, want %q", id, got, expected)
			}
		}
	})

	t.Run("eleven newer results keep the older MCP result until a twelfth arrives", func(t *testing.T) {
		convID := newConversation()
		storeOlderMCP(convID, "older mcp excerpt")
		for i := 0; i < maxReplayedToolOutputs-1; i++ {
			storeNewerResult(convID, i)
		}
		results := rebuilt(convID)
		if got := results["mcp-old"].Text; got != "older mcp excerpt" {
			t.Fatalf("older MCP result with 11 newer = %q, want replay", got)
		}
		storeAnalysisCommandTurn(t, ts, convID, "cmd-12", "cmd-output-12")
		results = rebuilt(convID)
		if got := results["mcp-old"].Text; got != clearedMCPCallMarker {
			t.Fatalf("older MCP result with 12 newer = %q, want cleared marker", got)
		}
		if got := results["cmd-12"].Text; got != "cmd-output-12" {
			t.Fatalf("newest command result = %q, want replay", got)
		}
	})

	t.Run("finished error results never consume a slot", func(t *testing.T) {
		convID := newConversation()
		storeOlderMCP(convID, "older mcp excerpt")
		for i := 0; i < maxReplayedToolOutputs-1; i++ {
			storeNewerResult(convID, i)
		}
		storeMCPReplayCall(t, ts, convID, "mcp-error-1", "support", "ask_agent",
			"finished", "bad request", "", true)
		appendMCPReplayTurn(t, ts, convID, "mcp-error-1", "mcp_support_ask_agent", "placeholder", true)
		storeMCPReplayCall(t, ts, convID, "mcp-error-2", "support", "ask_agent",
			"finished", "second bad request", "", true)
		appendMCPReplayTurn(t, ts, convID, "mcp-error-2", "mcp_support_ask_agent", "placeholder", true)
		results := rebuilt(convID)
		if got := results["mcp-old"].Text; got != "older mcp excerpt" {
			t.Fatalf("older MCP result with error results = %q, want replay", got)
		}
		if got := results["mcp-error-1"].Text; got != "bad request" {
			t.Fatalf("first error result = %q, want stored text", got)
		}
		if got := results["mcp-error-2"].Text; got != "second bad request" {
			t.Fatalf("second error result = %q, want stored text", got)
		}
	})
}

func TestAssistantGetConversationIncludesMCPCalls(t *testing.T) {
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
	cluster := seedAssistantCluster(t, ts, admin.ID, "assistant-mcp-detail")

	create := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations", map[string]any{
		"cluster_id": cluster.ID.String(),
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", create.StatusCode)
	}
	var created struct {
		Conversation struct {
			ID string `json:"id"`
		} `json:"conversation"`
	}
	decodeJSON(t, create, &created)
	conversationID := mustUUID(t, created.Conversation.ID)
	detailPath := "/api/v1/me/assistant/conversations/" + created.Conversation.ID

	// A conversation with no MCP call still lists an empty array, never null.
	empty := ts.doJSON(t, http.MethodGet, detailPath, nil, "")
	var emptyBody map[string]json.RawMessage
	decodeJSON(t, empty, &emptyBody)
	if string(emptyBody["mcp_calls"]) != "[]" {
		t.Fatalf("mcp_calls without calls = %s, want []", emptyBody["mcp_calls"])
	}

	first, err := ts.db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: conversationID, ToolCallID: "call-mcp-1",
		ServerName: "github", ToolName: "list_issues",
		Arguments: json.RawMessage(`{"owner":"acme","repo":"web"}`),
		AutoRun:   true, Status: "running",
	})
	if err != nil {
		t.Fatalf("CreateMCPCall first: %v", err)
	}
	started := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)
	finished := started.Add(2 * time.Second)
	output := "two open issues"
	outputBytes := int64(len(output))
	isError := false
	if err := ts.db.UpdateMCPCall(ctx, first.ID, store.MCPCallUpdate{
		Status: "finished", IsError: &isError, Output: &output, OutputBytes: &outputBytes,
		StartedAt: &started, FinishedAt: &finished,
	}); err != nil {
		t.Fatalf("UpdateMCPCall first: %v", err)
	}
	second, err := ts.db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: conversationID, ToolCallID: "call-mcp-2",
		ServerName: "support", ToolName: "ask_agent",
		Arguments: json.RawMessage(`{"question":"status"}`),
		AutoRun:   false, Status: "awaiting_confirmation",
	})
	if err != nil {
		t.Fatalf("CreateMCPCall second: %v", err)
	}
	reason := "denied"
	if err := ts.db.UpdateMCPCall(ctx, second.ID, store.MCPCallUpdate{
		Status: "denied", Reason: &reason,
	}); err != nil {
		t.Fatalf("UpdateMCPCall second: %v", err)
	}

	detail := ts.doJSON(t, http.MethodGet, detailPath, nil, "")
	if detail.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d", detail.StatusCode)
	}
	var body struct {
		MCPCalls []map[string]any `json:"mcp_calls"`
	}
	decodeJSON(t, detail, &body)
	if len(body.MCPCalls) != 2 {
		t.Fatalf("mcp_calls = %+v, want two", body.MCPCalls)
	}
	got := body.MCPCalls[0]
	if got["id"] != first.ID.String() {
		t.Fatalf("id = %v, want %s", got["id"], first.ID)
	}
	if got["tool_call_id"] != "call-mcp-1" {
		t.Fatalf("tool_call_id = %v, want call-mcp-1", got["tool_call_id"])
	}
	if got["server"] != "github" || got["tool"] != "list_issues" {
		t.Fatalf("server/tool = %v/%v", got["server"], got["tool"])
	}
	args, ok := got["arguments"].(map[string]any)
	if !ok {
		t.Fatalf("arguments = %T, want a JSON object", got["arguments"])
	}
	if args["owner"] != "acme" || args["repo"] != "web" {
		t.Fatalf("arguments = %v", args)
	}
	if got["auto_run"] != true {
		t.Fatalf("auto_run = %v, want true", got["auto_run"])
	}
	if got["status"] != "finished" {
		t.Fatalf("status = %v, want finished", got["status"])
	}
	if got["is_error"] != false {
		t.Fatalf("is_error = %v, want false", got["is_error"])
	}
	if got["output"] != "two open issues" {
		t.Fatalf("output = %v", got["output"])
	}
	if got["output_bytes"] != float64(outputBytes) {
		t.Fatalf("output_bytes = %v, want %d", got["output_bytes"], outputBytes)
	}
	if got["reason"] != "" {
		t.Fatalf("reason = %v, want empty", got["reason"])
	}
	if _, ok := got["created_at"].(string); !ok {
		t.Fatalf("created_at = %v, want an RFC3339 string", got["created_at"])
	}
	if _, ok := got["started_at"].(string); !ok {
		t.Fatalf("started_at = %v, want an RFC3339 string", got["started_at"])
	}
	if _, ok := got["finished_at"].(string); !ok {
		t.Fatalf("finished_at = %v, want an RFC3339 string", got["finished_at"])
	}
	for _, absent := range []string{"conversation_id", "message_id"} {
		if _, ok := got[absent]; ok {
			t.Fatalf("the response exposes %s", absent)
		}
	}

	secondGot := body.MCPCalls[1]
	if secondGot["id"] != second.ID.String() || secondGot["tool_call_id"] != "call-mcp-2" {
		t.Fatalf("second call ids = %v/%v", secondGot["id"], secondGot["tool_call_id"])
	}
	if secondGot["server"] != "support" || secondGot["tool"] != "ask_agent" {
		t.Fatalf("second call server/tool = %v/%v", secondGot["server"], secondGot["tool"])
	}
	secondArgs, ok := secondGot["arguments"].(map[string]any)
	if !ok || secondArgs["question"] != "status" {
		t.Fatalf("second arguments = %v", secondGot["arguments"])
	}
	if secondGot["auto_run"] != false || secondGot["status"] != "denied" ||
		secondGot["is_error"] != false || secondGot["reason"] != "denied" {
		t.Fatalf("second call fields = %+v", secondGot)
	}
	for _, absent := range []string{"started_at", "finished_at"} {
		if _, ok := secondGot[absent]; ok {
			t.Fatalf("second call exposes unset %s: %v", absent, secondGot[absent])
		}
	}

	// Another user cannot read the conversation or its MCP calls.
	hash, err := ts.server.hasher.Hash("outsider-password-123")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	outsider, err := ts.db.CreateUser(ctx, store.CreateUserParams{
		Email: "mcp-replay-outsider@example.com", PasswordHash: &hash,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := ts.db.SetUserPasswordHash(ctx, outsider.ID, &hash, false); err != nil {
		t.Fatalf("SetUserPasswordHash: %v", err)
	}
	loginResp, outsiderLogin := ts.login(t, "mcp-replay-outsider@example.com", "outsider-password-123")
	_ = loginResp.Body.Close()
	if outsiderLogin.CSRFToken == "" {
		t.Fatal("outsider login failed")
	}
	foreign := ts.doJSON(t, http.MethodGet, detailPath, nil, "")
	foreignBody := readBody(t, foreign)
	if foreign.StatusCode != http.StatusNotFound {
		t.Fatalf("another user's GET status = %d, want 404; body = %s", foreign.StatusCode, foreignBody)
	}
}
