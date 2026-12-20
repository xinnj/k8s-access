package portal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/mcp"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
)

// runFakeMCP is a minimal Streamable HTTP MCP server for run-wiring tests. It
// answers initialize, notifications/initialized and tools/call, records the
// request headers and lets the test choose the call result, a JSON-RPC error
// or a blocking call.
type runFakeMCPCall struct {
	Method string
	Name   string
	Header http.Header
}

type runFakeMCP struct {
	srv *httptest.Server

	mu             sync.Mutex
	initialize     int
	requests       []runFakeMCPCall
	callText       string
	callIsError    bool
	rpcError       string
	blockCalls     bool
	expireCalls    bool
	failInitialize bool
	sessionID      string
}

func newRunFakeMCP(t *testing.T) *runFakeMCP {
	t.Helper()
	fake := &runFakeMCP{callText: "in_progress", sessionID: "mcp-session-1"}
	fake.srv = httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(fake.srv.Close)
	return fake
}

func (f *runFakeMCP) URL() string { return f.srv.URL }

func (f *runFakeMCP) setCallResult(text string, isError bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callText = text
	f.callIsError = isError
}

func (f *runFakeMCP) setRPCCallError(message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rpcError = message
}

func (f *runFakeMCP) setBlockCalls(block bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blockCalls = block
}

func (f *runFakeMCP) setExpireCalls(expire bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expireCalls = expire
}

func (f *runFakeMCP) setFailInitialize(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failInitialize = fail
}

func (f *runFakeMCP) initializeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initialize
}

func (f *runFakeMCP) requestSnapshot() []runFakeMCPCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]runFakeMCPCall, len(f.requests))
	copy(out, f.requests)
	return out
}

func (f *runFakeMCP) toolsCalls() []runFakeMCPCall {
	var out []runFakeMCPCall
	for _, request := range f.requestSnapshot() {
		if request.Method == "tools/call" {
			out = append(out, request)
		}
	}
	return out
}

func (f *runFakeMCP) toolsCallCount() int { return len(f.toolsCalls()) }

func (f *runFakeMCP) lastHeader(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.requests) - 1; i >= 0; i-- {
		if value := f.requests[i].Header.Get(name); value != "" {
			return value
		}
	}
	return ""
}

func (f *runFakeMCP) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(body, &fields)
	var method string
	_ = json.Unmarshal(fields["method"], &method)
	var params struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(fields["params"], &params)

	f.mu.Lock()
	f.requests = append(f.requests, runFakeMCPCall{Method: method, Name: params.Name, Header: r.Header.Clone()})
	if method == "initialize" {
		f.initialize++
	}
	callText, callIsError := f.callText, f.callIsError
	rpcError, block := f.rpcError, f.blockCalls
	expireCalls, failInitialize := f.expireCalls, f.failInitialize
	sessionID := f.sessionID
	f.mu.Unlock()

	id := fields["id"]
	if method == "notifications/initialized" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch method {
	case "initialize":
		if failInitialize {
			http.Error(w, "initialize failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Mcp-Session-Id", sessionID)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"fake","version":"1"}}}`, id)
	case "tools/call":
		if expireCalls {
			http.Error(w, "expired session", http.StatusNotFound)
			return
		}
		if block {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if rpcError != "" {
			message, _ := json.Marshal(rpcError)
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":%s}}`, id, message)
			return
		}
		result, _ := json.Marshal(map[string]any{
			"content": []map[string]any{{"type": "text", "text": callText}},
			"isError": callIsError,
		})
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, result)
	default:
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unknown method"}}`, id)
	}
}

// seedMCPRunServer inserts an MCP server, encrypting the configured headers
// with the test server's cipher.
func seedMCPRunServer(t *testing.T, ts *apiTestServer, params store.CreateMCPServerParams, headers []mcpHeader) *store.MCPServer {
	t.Helper()
	if len(headers) > 0 {
		encrypted, err := ts.server.encryptMCPHeaders(headers)
		if err != nil {
			t.Fatalf("encryptMCPHeaders: %v", err)
		}
		params.HeadersEnc = encrypted
	}
	if params.CreatedBy == uuid.Nil {
		params.CreatedBy = adminUser(t, ts).ID
	}
	server, err := ts.db.CreateMCPServer(context.Background(), params)
	if err != nil {
		t.Fatalf("CreateMCPServer(%s): %v", params.Name, err)
	}
	return server
}

func grantMCPProfile(t *testing.T, ts *apiTestServer, userID, clusterID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	group, err := ts.db.CreateGroup(ctx, "mcp-run-team-"+uuid.NewString()[:8])
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, userID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: clusterID, Profile: store.ProfileMCP,
		Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy mcp: %v", err)
	}
}

func runMCPTestTool(name, providerName, description string, readOnly bool) store.MCPServerTool {
	return store.MCPServerTool{
		Name:         name,
		ProviderName: providerName,
		Description:  description,
		InputSchema:  json.RawMessage(`{"type":"object","properties":{"sessionId":{"type":"string"},"text":{"type":"string"}},"additionalProperties":false}`),
		ReadOnly:     readOnly,
	}
}

func mcpToolTurn(toolCallID, toolName, argsJSON string) provider.Response {
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{{
			Type: "tool_call", ToolCallID: toolCallID, ToolName: toolName,
			Input: json.RawMessage(argsJSON),
		}},
	}
}

// sseStream reads SSE data lines into events so a test can wait for one event
// and keep reading the rest of the same response.
type sseStream struct {
	events chan assistant.Event
	errs   chan error
}

func newSSEStream(t *testing.T, resp *http.Response) *sseStream {
	t.Helper()
	t.Cleanup(func() { _ = resp.Body.Close() })
	stream := &sseStream{events: make(chan assistant.Event, 64), errs: make(chan error, 1)}
	go func() {
		defer close(stream.events)
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var event assistant.Event
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
				stream.errs <- fmt.Errorf("decode SSE event %q: %w", line, err)
				return
			}
			stream.events <- event
		}
		if err := scanner.Err(); err != nil {
			stream.errs <- err
		}
	}()
	return stream
}

func (s *sseStream) waitFor(t *testing.T, eventType string, timeout time.Duration) (assistant.Event, []assistant.Event) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var seen []assistant.Event
	for {
		select {
		case event, ok := <-s.events:
			if !ok {
				t.Fatalf("SSE stream ended before %s: %+v", eventType, seen)
			}
			seen = append(seen, event)
			if event.Type == eventType {
				return event, seen
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %s: %+v", eventType, seen)
		}
	}
}

func (s *sseStream) collect(t *testing.T) []assistant.Event {
	t.Helper()
	var events []assistant.Event
	for event := range s.events {
		events = append(events, event)
	}
	select {
	case err := <-s.errs:
		t.Fatalf("read SSE: %v", err)
	default:
	}
	return events
}

func parseSSEEvents(t *testing.T, body string) []assistant.Event {
	t.Helper()
	var events []assistant.Event
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event assistant.Event
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
			t.Fatalf("decode SSE event %q: %v", line, err)
		}
		events = append(events, event)
	}
	return events
}

func mcpEventsOfType(events []assistant.Event, eventType string) []assistant.Event {
	var out []assistant.Event
	for _, event := range events {
		if event.Type == eventType {
			out = append(out, event)
		}
	}
	return out
}

func firstMCPEvent(t *testing.T, events []assistant.Event, eventType string) assistant.Event {
	t.Helper()
	found := mcpEventsOfType(events, eventType)
	if len(found) == 0 {
		t.Fatalf("missing SSE event %s in %+v", eventType, events)
	}
	return found[0]
}

func mcpDecisionPath(conversationID, callID string) string {
	return "/api/v1/me/assistant/conversations/" + conversationID + "/mcp-calls/" + callID + "/decision"
}

// decideMCPCall posts a decision, retrying briefly while the run registers its
// pending channel right after emitting the confirmation event.
func decideMCPCall(t *testing.T, ts *apiTestServer, login loginResponse, conversationID, callID, decision string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp := ts.doJSON(t, http.MethodPost, mcpDecisionPath(conversationID, callID),
			map[string]any{"decision": decision}, login.CSRFToken)
		status, body := resp.StatusCode, readBody(t, resp)
		if status == http.StatusNoContent {
			return
		}
		if status == http.StatusConflict && strings.Contains(body, "no pending confirmation") &&
			time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		t.Fatalf("decision %q status = %d, body = %s", decision, status, body)
	}
}

// createMCPUserAndClient creates a local user with its own cookie jar and logs
// it in, leaving the admin's test client untouched.
func createMCPUserAndClient(t *testing.T, ts *apiTestServer, email string) (*testServer, loginResponse) {
	t.Helper()
	ctx := context.Background()
	hash, err := ts.server.hasher.Hash(memberPassword)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	user, err := ts.db.CreateUser(ctx, store.CreateUserParams{Email: email, PasswordHash: &hash})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := ts.db.SetUserPasswordHash(ctx, user.ID, &hash, false); err != nil {
		t.Fatalf("SetUserPasswordHash: %v", err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	client := *ts.client
	client.Jar = jar
	fresh := &testServer{
		server: ts.server, http: ts.http, client: &client, db: ts.db,
		cfg: ts.cfg, baseURL: ts.baseURL,
	}
	resp, login := fresh.login(t, email, memberPassword)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member login status = %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
	return fresh, login
}

// setupMCPRun seeds a scripted conversation on a cluster with the mcp grant,
// an enabled global support server and a fake MCP backend returning in_progress.
func setupMCPRun(t *testing.T, responses []provider.Response, autoRun, readOnly bool) (
	*apiTestServer, loginResponse, *scriptedProvider, *runFakeMCP, *store.User, *store.Conversation) {
	t.Helper()
	fake := newRunFakeMCP(t)
	fake.setCallResult("in_progress", false)
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t, responses, nil)
	admin, conversation := loadLogRun(t, ts, conversationID)
	grantMCPProfile(t, ts, admin.ID, conversation.ClusterID)
	seedMCPRunServer(t, ts, store.CreateMCPServerParams{
		Name:        "support",
		Description: "Support assistant",
		URL:         fake.URL(),
		Enabled:     true,
		Global:      true,
		AutoRun:     autoRun,
		Tools: []store.MCPServerTool{
			runMCPTestTool("ask_agent", "mcp_support_ask_agent", "Ask the agent", readOnly),
		},
	}, []mcpHeader{{Name: "Authorization", Value: "Bearer run-secret-1234"}})
	return ts, login, fakeProvider, fake, admin, conversation
}

func TestChatRunMCPAutoRunToolAndAudit(t *testing.T) {
	const secretValue = "Bearer run-secret-1234"
	status, body, ts, fakeProvider, fake, conversationID := func() (int, string, *apiTestServer, *scriptedProvider, *runFakeMCP, string) {
		ts, login, fakeProvider, fake, _, conversation := setupMCPRun(t, []provider.Response{
			mcpToolTurn("mcp-call-1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
			textTurn("The agent is working."),
		}, true, false)
		resp := startAssistantRun(t, ts, login, conversation.ID.String(), "ask support")
		code := resp.StatusCode
		raw := readBody(t, resp)
		return code, raw, ts, fakeProvider, fake, conversation.ID.String()
	}()
	if status != http.StatusOK {
		t.Fatalf("chat status = %d, body = %s", status, body)
	}

	if len(fakeProvider.requests) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(fakeProvider.requests))
	}
	first := fakeProvider.requests[0]
	if !hasToolNamed(first.Tools, "mcp_support_ask_agent") || !hasToolNamed(first.Tools, "wait") {
		t.Fatalf("first request tools missing MCP tool or wait: %+v", first.Tools)
	}
	if !strings.Contains(first.System, "## MCP servers") || !strings.Contains(first.System, "support") {
		t.Fatalf("system prompt missing MCP catalog:\n%s", first.System)
	}
	if second := fakeProvider.requests[1]; !strings.Contains(messageTextOf(second), "in_progress") {
		t.Fatalf("second request missing tool result in_progress:\n%s", messageTextOf(second))
	}

	events := parseSSEEvents(t, body)
	started := firstMCPEvent(t, events, "mcp_call_started")
	if started.Server != "support" || started.Tool != "ask_agent" || started.MCPCallID == "" {
		t.Fatalf("mcp_call_started = %+v", started)
	}
	if !strings.Contains(started.Arguments, `"sessionId":"s1"`) {
		t.Fatalf("mcp_call_started arguments = %q", started.Arguments)
	}
	finished := firstMCPEvent(t, events, "mcp_call_finished")
	if finished.Server != "support" || finished.Tool != "ask_agent" ||
		finished.Status != "finished" || finished.IsError || !strings.Contains(finished.Output, "in_progress") {
		t.Fatalf("mcp_call_finished = %+v", finished)
	}
	if finished.MCPCallID != started.MCPCallID {
		t.Fatalf("call ids differ: started %s finished %s", started.MCPCallID, finished.MCPCallID)
	}

	ctx := context.Background()
	calls, err := ts.db.ListMCPCalls(ctx, mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListMCPCalls: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("mcp calls = %+v, want 1 row", calls)
	}
	call := calls[0]
	if call.Status != "finished" || !call.AutoRun || call.IsError {
		t.Fatalf("row = %+v, want finished auto-run row", call)
	}
	if call.ServerName != "support" || call.ToolName != "ask_agent" {
		t.Fatalf("row server/tool = %q/%q", call.ServerName, call.ToolName)
	}
	var args map[string]any
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		t.Fatalf("row arguments %q: %v", call.Arguments, err)
	}
	if args["sessionId"] != "s1" || args["text"] != "hi" {
		t.Fatalf("row arguments = %v", args)
	}
	if call.Output != "in_progress" || call.OutputBytes != int64(len("in_progress")) {
		t.Fatalf("row output = %q (%d bytes)", call.Output, call.OutputBytes)
	}
	if call.StartedAt == nil || call.FinishedAt == nil {
		t.Fatalf("row timing missing: started=%v finished=%v", call.StartedAt, call.FinishedAt)
	}

	event := auditEventByAction(t, ts, "assistant.mcp_call")
	if event.TargetType != "assistant_mcp_call" || event.TargetID != call.ID.String() {
		t.Fatalf("audit target = %s/%s, want assistant_mcp_call/%s", event.TargetType, event.TargetID, call.ID)
	}
	detail := auditDetail(t, event)
	if detail["cluster"] != "assistant-run" || detail["server"] != "support" || detail["tool"] != "ask_agent" ||
		detail["auto_run"] != true || detail["status"] != "finished" || detail["is_error"] != false {
		t.Fatalf("audit detail = %v", detail)
	}
	if detail["output_bytes"] != float64(len("in_progress")) {
		t.Fatalf("audit output_bytes = %v", detail["output_bytes"])
	}
	if _, ok := detail["duration_ms"].(float64); !ok {
		t.Fatalf("audit duration_ms missing: %v", detail)
	}
	if len(detail) != 8 {
		t.Fatalf("audit detail has %d keys, want 8: %v", len(detail), detail)
	}
	rawDetail := string(event.Detail)
	if strings.Contains(rawDetail, `"arguments"`) || strings.Contains(rawDetail, `"output"`) ||
		strings.Contains(rawDetail, secretValue) || strings.Contains(rawDetail, "run-secret") {
		t.Fatalf("audit detail leaked arguments/output/secret: %s", rawDetail)
	}

	if got := fake.lastHeader("Authorization"); got != secretValue {
		t.Fatalf("MCP server Authorization header = %q, want configured value", got)
	}
}

func TestChatRunMCPConfirmationApproveDenyExpire(t *testing.T) {
	t.Run("approve", func(t *testing.T) {
		ts, login, fakeProvider, fake, _, conversation := setupMCPRun(t, []provider.Response{
			mcpToolTurn("mcp-call-1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
			textTurn("done"),
		}, false, false)
		conversationID := conversation.ID.String()
		resp := startAssistantRun(t, ts, login, conversationID, "ask support")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chat status = %d", resp.StatusCode)
		}
		stream := newSSEStream(t, resp)
		confirmation, seen := stream.waitFor(t, "mcp_confirmation_required", 5*time.Second)
		if confirmation.MCPCallID == "" || confirmation.Server != "support" || confirmation.Tool != "ask_agent" {
			t.Fatalf("mcp_confirmation_required = %+v", confirmation)
		}
		if !strings.Contains(confirmation.Arguments, `"sessionId":"s1"`) {
			t.Fatalf("confirmation arguments = %q", confirmation.Arguments)
		}
		ctx := context.Background()
		callID := mustUUID(t, confirmation.MCPCallID)
		call, err := ts.db.GetMCPCallForUser(ctx, callID, mustUUID(t, login.User.ID))
		if err != nil {
			t.Fatalf("GetMCPCallForUser before decision: %v", err)
		}
		if call.Status != "awaiting_confirmation" || call.AutoRun || call.StartedAt != nil {
			t.Fatalf("pending row = %+v", call)
		}
		if fake.toolsCallCount() != 0 {
			t.Fatalf("MCP server called before approval")
		}

		decideMCPCall(t, ts, login, conversationID, confirmation.MCPCallID, "approve")

		rest := stream.collect(t)
		events := append(seen, rest...)
		finished := firstMCPEvent(t, events, "mcp_call_finished")
		if finished.Status != "finished" || !strings.Contains(finished.Output, "in_progress") {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		if len(mcpEventsOfType(events, "mcp_call_started")) != 1 {
			t.Fatalf("mcp_call_started events = %+v", mcpEventsOfType(events, "mcp_call_started"))
		}
		if fake.toolsCallCount() != 1 {
			t.Fatalf("MCP tools/call count = %d, want 1", fake.toolsCallCount())
		}
		if len(fakeProvider.requests) != 2 || !strings.Contains(messageTextOf(fakeProvider.requests[1]), "in_progress") {
			t.Fatalf("second provider request missing tool result: %+v", fakeProvider.requests)
		}
		calls, err := ts.db.ListMCPCalls(ctx, conversation.ID)
		if err != nil || len(calls) != 1 {
			t.Fatalf("mcp calls = %+v, err = %v", calls, err)
		}
		if calls[0].Status != "finished" || calls[0].AutoRun || calls[0].StartedAt == nil || calls[0].FinishedAt == nil {
			t.Fatalf("approved row = %+v", calls[0])
		}
	})

	t.Run("deny", func(t *testing.T) {
		ts, login, fakeProvider, fake, _, conversation := setupMCPRun(t, []provider.Response{
			mcpToolTurn("mcp-call-1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
			textTurn("done"),
		}, false, false)
		conversationID := conversation.ID.String()
		resp := startAssistantRun(t, ts, login, conversationID, "ask support")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chat status = %d", resp.StatusCode)
		}
		stream := newSSEStream(t, resp)
		confirmation, seen := stream.waitFor(t, "mcp_confirmation_required", 5*time.Second)

		decideMCPCall(t, ts, login, conversationID, confirmation.MCPCallID, "deny")

		events := append(seen, stream.collect(t)...)
		finished := firstMCPEvent(t, events, "mcp_call_finished")
		if finished.Status != "denied" || finished.Reason != "denied" {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		if len(mcpEventsOfType(events, "mcp_call_started")) != 0 {
			t.Fatalf("denied call emitted mcp_call_started: %+v", events)
		}
		if fake.toolsCallCount() != 0 {
			t.Fatalf("MCP server called after deny")
		}
		if len(fakeProvider.requests) != 2 || !strings.Contains(messageTextOf(fakeProvider.requests[1]), "user denied") {
			t.Fatalf("second provider request missing user denied result: %+v", fakeProvider.requests)
		}
		calls, err := ts.db.ListMCPCalls(context.Background(), conversation.ID)
		if err != nil || len(calls) != 1 {
			t.Fatalf("mcp calls = %+v, err = %v", calls, err)
		}
		call := calls[0]
		if call.Status != "denied" || call.Reason != "denied" || call.StartedAt != nil || call.FinishedAt == nil {
			t.Fatalf("denied row = %+v", call)
		}
	})

	t.Run("expire", func(t *testing.T) {
		previous := confirmationTimeout
		confirmationTimeout = 50 * time.Millisecond
		t.Cleanup(func() { confirmationTimeout = previous })

		ts, login, fakeProvider, fake, _, conversation := setupMCPRun(t, []provider.Response{
			mcpToolTurn("mcp-call-1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
			textTurn("done"),
		}, false, false)
		resp := startAssistantRun(t, ts, login, conversation.ID.String(), "ask support")
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chat status = %d, body = %s", resp.StatusCode, body)
		}
		events := parseSSEEvents(t, body)
		_ = firstMCPEvent(t, events, "mcp_confirmation_required")
		finished := firstMCPEvent(t, events, "mcp_call_finished")
		if finished.Status != "denied" || finished.Reason != "expired" {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		if fake.toolsCallCount() != 0 {
			t.Fatalf("MCP server called after expiry")
		}
		if len(fakeProvider.requests) != 2 || !strings.Contains(messageTextOf(fakeProvider.requests[1]), "user denied") {
			t.Fatalf("second provider request missing user denied result: %+v", fakeProvider.requests)
		}
		calls, err := ts.db.ListMCPCalls(context.Background(), conversation.ID)
		if err != nil || len(calls) != 1 {
			t.Fatalf("mcp calls = %+v, err = %v", calls, err)
		}
		if calls[0].Status != "denied" || calls[0].Reason != "expired" || calls[0].FinishedAt == nil {
			t.Fatalf("expired row = %+v", calls[0])
		}
	})

	t.Run("decision endpoint errors", func(t *testing.T) {
		ts, login, fakeProvider, _, _, conversation := setupMCPRun(t, []provider.Response{
			mcpToolTurn("mcp-call-1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
			textTurn("done"),
		}, false, false)
		conversationID := conversation.ID.String()
		resp := startAssistantRun(t, ts, login, conversationID, "ask support")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chat status = %d", resp.StatusCode)
		}
		stream := newSSEStream(t, resp)
		confirmation, seen := stream.waitFor(t, "mcp_confirmation_required", 5*time.Second)
		callID := confirmation.MCPCallID

		badDecision := ts.doJSON(t, http.MethodPost, mcpDecisionPath(conversationID, callID),
			map[string]any{"decision": "maybe"}, login.CSRFToken)
		expectErrorResp(t, badDecision, http.StatusBadRequest, "decision must be approve or deny")

		unknownCall := ts.doJSON(t, http.MethodPost, mcpDecisionPath(conversationID, uuid.NewString()),
			map[string]any{"decision": "approve"}, login.CSRFToken)
		expectErrorResp(t, unknownCall, http.StatusNotFound, "MCP call not found")

		wrongConversation := ts.doJSON(t, http.MethodPost, mcpDecisionPath(uuid.NewString(), callID),
			map[string]any{"decision": "approve"}, login.CSRFToken)
		expectErrorResp(t, wrongConversation, http.StatusNotFound, "MCP call not found")

		memberServer, memberLogin := createMCPUserAndClient(t, ts, "mcp-other-user@example.com")
		wrongUser := memberServer.doJSON(t, http.MethodPost, mcpDecisionPath(conversationID, callID),
			map[string]any{"decision": "approve"}, memberLogin.CSRFToken)
		expectErrorResp(t, wrongUser, http.StatusNotFound, "MCP call not found")

		stale, err := ts.db.CreateMCPCall(context.Background(), store.NewMCPCall{
			ConversationID: conversation.ID,
			ToolCallID:     "stale-tool-call",
			ServerName:     "support",
			ToolName:       "ask_agent",
			Status:         "awaiting_confirmation",
		})
		if err != nil {
			t.Fatalf("CreateMCPCall stale: %v", err)
		}
		noPending := ts.doJSON(t, http.MethodPost, mcpDecisionPath(conversationID, stale.ID.String()),
			map[string]any{"decision": "approve"}, login.CSRFToken)
		expectErrorResp(t, noPending, http.StatusConflict, "no pending confirmation")

		decideMCPCall(t, ts, login, conversationID, callID, "approve")
		events := append(seen, stream.collect(t)...)
		if finished := firstMCPEvent(t, events, "mcp_call_finished"); finished.Status != "finished" {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		if len(fakeProvider.requests) != 2 {
			t.Fatalf("provider calls = %d, want 2", len(fakeProvider.requests))
		}

		noRun := ts.doJSON(t, http.MethodPost, mcpDecisionPath(conversationID, callID),
			map[string]any{"decision": "approve"}, login.CSRFToken)
		expectErrorResp(t, noRun, http.StatusConflict, "no active run")
	})
}

func TestChatRunMCPReadOnlyAndFailureDegrades(t *testing.T) {
	t.Run("read-only tool skips confirmation", func(t *testing.T) {
		ts, login, fakeProvider, fake, _, conversation := setupMCPRun(t, []provider.Response{
			mcpToolTurn("mcp-call-1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
			textTurn("done"),
		}, false, true)
		resp := startAssistantRun(t, ts, login, conversation.ID.String(), "ask support")
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chat status = %d, body = %s", resp.StatusCode, body)
		}
		events := parseSSEEvents(t, body)
		if len(mcpEventsOfType(events, "mcp_confirmation_required")) != 0 {
			t.Fatalf("read-only tool asked for confirmation: %+v", events)
		}
		started := firstMCPEvent(t, events, "mcp_call_started")
		if started.Server != "support" || started.Tool != "ask_agent" {
			t.Fatalf("mcp_call_started = %+v", started)
		}
		finished := firstMCPEvent(t, events, "mcp_call_finished")
		if finished.Status != "finished" || !strings.Contains(finished.Output, "in_progress") {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		if fake.toolsCallCount() != 1 {
			t.Fatalf("MCP tools/call count = %d, want 1", fake.toolsCallCount())
		}
		if len(fakeProvider.requests) != 2 || !strings.Contains(messageTextOf(fakeProvider.requests[1]), "in_progress") {
			t.Fatalf("second provider request missing tool result: %+v", fakeProvider.requests)
		}
	})

	t.Run("json-rpc error fails the call and continues", func(t *testing.T) {
		ts, login, fakeProvider, fake, _, conversation := setupMCPRun(t, []provider.Response{
			mcpToolTurn("mcp-call-1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
			textTurn("failed gracefully"),
		}, true, false)
		fake.setRPCCallError("boom")
		resp := startAssistantRun(t, ts, login, conversation.ID.String(), "ask support")
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chat status = %d, body = %s", resp.StatusCode, body)
		}
		if !strings.Contains(body, "failed gracefully") {
			t.Fatalf("run did not finish with assistant text: %s", body)
		}
		events := parseSSEEvents(t, body)
		finished := firstMCPEvent(t, events, "mcp_call_finished")
		if finished.Status != "failed" || !finished.IsError || !strings.Contains(finished.Reason, "boom") {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		if len(fakeProvider.requests) != 2 {
			t.Fatalf("provider calls = %d, want 2", len(fakeProvider.requests))
		}
		if text := messageTextOf(fakeProvider.requests[1]); !strings.Contains(text, "MCP server support failed:") {
			t.Fatalf("second provider request missing failure result:\n%s", text)
		}
		calls, err := ts.db.ListMCPCalls(context.Background(), conversation.ID)
		if err != nil || len(calls) != 1 {
			t.Fatalf("mcp calls = %+v, err = %v", calls, err)
		}
		call := calls[0]
		if call.Status != "failed" || !call.IsError || !strings.Contains(call.Reason, "boom") || call.Output != "" {
			t.Fatalf("failed row = %+v", call)
		}
		if call.FinishedAt == nil {
			t.Fatalf("failed row missing finished_at: %+v", call)
		}
	})
}

func TestChatRunMCPUnavailable(t *testing.T) {
	mcpTool := runMCPTestTool("ask_agent", "mcp_support_ask_agent", "Ask the agent", false)
	serverParams := func() store.CreateMCPServerParams {
		return store.CreateMCPServerParams{
			Name:        "support",
			Description: "Support assistant",
			URL:         "https://support.example.test/mcp",
			Enabled:     true,
			Global:      true,
			Tools:       []store.MCPServerTool{mcpTool},
		}
	}

	cases := []struct {
		name  string
		setup func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID)
	}{
		{
			name: "no grant",
			setup: func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) {
				seedMCPRunServer(t, ts, serverParams(), nil)
			},
		},
		{
			name: "disabled server",
			setup: func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) {
				grantMCPProfile(t, ts, admin.ID, clusterID)
				params := serverParams()
				params.Enabled = false
				seedMCPRunServer(t, ts, params, nil)
			},
		},
		{
			name: "not effective on cluster",
			setup: func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) {
				grantMCPProfile(t, ts, admin.ID, clusterID)
				params := serverParams()
				params.Global = false
				seedMCPRunServer(t, ts, params, nil)
			},
		},
		{
			name: "only zero-tool server",
			setup: func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) {
				grantMCPProfile(t, ts, admin.ID, clusterID)
				params := serverParams()
				params.Tools = nil
				seedMCPRunServer(t, ts, params, nil)
			},
		},
		{
			name: "cluster disabled",
			setup: func(t *testing.T, ts *apiTestServer, admin *store.User, clusterID uuid.UUID) {
				seedMCPRunServer(t, ts, serverParams(), nil)
				grantMCPProfile(t, ts, admin.ID, clusterID)
				if err := ts.db.SetClusterDisabled(context.Background(), clusterID, true); err != nil {
					t.Fatalf("SetClusterDisabled: %v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
				[]provider.Response{textTurn("hi there")}, nil)
			admin, conversation := loadLogRun(t, ts, conversationID)
			tc.setup(t, ts, admin, conversation.ClusterID)

			resp := startAssistantRun(t, ts, login, conversationID, "hello")
			body := readBody(t, resp)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("chat status = %d, body = %s", resp.StatusCode, body)
			}
			if len(fakeProvider.requests) != 1 {
				t.Fatalf("provider calls = %d, want 1", len(fakeProvider.requests))
			}
			req := fakeProvider.requests[0]
			for _, tool := range req.Tools {
				if strings.HasPrefix(tool.Name, "mcp_") || tool.Name == "wait" {
					t.Fatalf("unexpected MCP tool offered: %+v", tool)
				}
			}
			if !strings.Contains(req.System, "No MCP servers are available for this conversation. Do not call mcp_ tools.") {
				t.Fatalf("system prompt missing no-MCP guidance:\n%s", req.System)
			}
			if strings.Contains(body, "mcp_confirmation_required") || strings.Contains(body, "mcp_call_started") {
				t.Fatalf("unexpected MCP events in stream: %s", body)
			}
		})
	}

	t.Run("header decrypt failure degrades", func(t *testing.T) {
		otherCipher, err := secret.NewCipher([]byte("abcdef0123456789abcdef0123456789"))
		if err != nil {
			t.Fatalf("NewCipher: %v", err)
		}
		fakeProvider := &scriptedProvider{responses: []provider.Response{textTurn("hi there")}}
		fakeExecutor := &recordingExecutor{}
		ts := newAPITestServerWithDeps(t, func(cfg *Config) {
			cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
			cfg.AssistantExecutorSocket = "/tmp/exec.sock"
		}, Dependencies{Cipher: otherCipher, AssistantProvider: fakeProvider, AssistantExecutor: fakeExecutor})
		login := loginAdmin(t, ts.testServer)
		admin := adminUser(t, ts)
		cluster := seedAssistantCluster(t, ts, admin.ID, "mcp-decrypt")
		enableAssistant(t, ts)
		grantMCPProfile(t, ts, admin.ID, cluster.ID)
		conversation, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
			UserID: admin.ID, ClusterID: cluster.ID, Title: "mcp decrypt",
		})
		if err != nil {
			t.Fatalf("CreateConversation: %v", err)
		}
		// Headers encrypted with the default test cipher cannot be decrypted by the
		// server's different cipher, so MCP resolution fails.
		encrypted, err := ts.cipher.Encrypt([]byte(`[{"name":"Authorization","value":"Bearer secret-1234"}]`))
		if err != nil {
			t.Fatalf("Encrypt: %v", err)
		}
		params := serverParams()
		params.HeadersEnc = encrypted
		seedMCPRunServer(t, ts, params, nil)

		resp := ts.doJSON(t, http.MethodPost,
			"/api/v1/me/assistant/conversations/"+conversation.ID.String()+"/messages",
			map[string]any{"content": "hello"}, login.CSRFToken)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chat status = %d, body = %s", resp.StatusCode, body)
		}
		if len(fakeProvider.requests) != 1 {
			t.Fatalf("provider calls = %d, want 1", len(fakeProvider.requests))
		}
		req := fakeProvider.requests[0]
		for _, tool := range req.Tools {
			if strings.HasPrefix(tool.Name, "mcp_") || tool.Name == "wait" {
				t.Fatalf("unexpected MCP tool offered: %+v", tool)
			}
		}
		if !strings.Contains(req.System, "No MCP servers are available for this conversation. Do not call mcp_ tools.") {
			t.Fatalf("system prompt missing no-MCP guidance:\n%s", req.System)
		}
	})
}

func TestMCPCallerSessionReuseAndTimeout(t *testing.T) {
	t.Run("session reuse and headers", func(t *testing.T) {
		fake := newRunFakeMCP(t)
		fake.setCallResult("in_progress", false)
		const token = "Bearer caller-secret-1234"
		caller := &runMCPCaller{
			servers: map[string]mcpRunServer{
				"support": {url: fake.URL(), headers: []mcp.Header{{Name: "Authorization", Value: token}}},
			},
		}
		defer caller.Close()
		ctx := context.Background()
		for i := 0; i < 2; i++ {
			result, err := caller.Call(ctx, "support", "ask_agent", json.RawMessage(`{"sessionId":"s1","text":"hi"}`))
			if err != nil {
				t.Fatalf("Call %d: %v", i+1, err)
			}
			if result.Text != "in_progress" || result.IsError {
				t.Fatalf("Call %d result = %+v", i+1, result)
			}
		}
		if got := fake.initializeCount(); got != 1 {
			t.Fatalf("initialize calls = %d, want 1 (session reuse)", got)
		}
		calls := fake.toolsCalls()
		if len(calls) != 2 {
			t.Fatalf("tools/call requests = %d, want 2", len(calls))
		}
		for _, call := range calls {
			if call.Name != "ask_agent" {
				t.Fatalf("tools/call name = %q, want the original MCP tool name", call.Name)
			}
			if got := call.Header.Get("Authorization"); got != token {
				t.Fatalf("Authorization = %q, want configured header", got)
			}
			if got := call.Header.Get("Mcp-Session-Id"); got != "mcp-session-1" {
				t.Fatalf("Mcp-Session-Id = %q, want the session echoed", got)
			}
		}
		if _, err := caller.Call(ctx, "missing", "ask_agent", json.RawMessage(`{}`)); err == nil ||
			!strings.Contains(err.Error(), "unknown MCP server") {
			t.Fatalf("unknown server error = %v", err)
		}
	})

	t.Run("call timeout", func(t *testing.T) {
		previous := mcpCallTimeout
		mcpCallTimeout = 50 * time.Millisecond
		t.Cleanup(func() { mcpCallTimeout = previous })

		fake := newRunFakeMCP(t)
		fake.setBlockCalls(true)
		caller := &runMCPCaller{
			servers: map[string]mcpRunServer{
				"support": {url: fake.URL()},
			},
		}
		defer caller.Close()
		started := time.Now()
		_, err := caller.Call(context.Background(), "support", "ask_agent", json.RawMessage(`{}`))
		elapsed := time.Since(started)
		if err == nil {
			t.Fatal("Call succeeded against a blocking server")
		}
		if !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("timeout error = %v", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("Call took %s, want a prompt timeout", elapsed)
		}
	})
}

func TestMCPCallerEvictsSessionAfterFailedCall(t *testing.T) {
	fake := newRunFakeMCP(t)
	fake.setCallResult("in_progress", false)
	caller := &runMCPCaller{
		servers: map[string]mcpRunServer{
			"support": {url: fake.URL()},
		},
	}
	defer caller.Close()
	ctx := context.Background()

	if _, err := caller.Call(ctx, "support", "ask_agent", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("first Call: %v", err)
	}
	if got := fake.initializeCount(); got != 1 {
		t.Fatalf("initialize calls = %d, want 1", got)
	}

	// The session expires and the 404-triggered re-init fails, leaving the cached
	// session without a session id or protocol version.
	fake.setExpireCalls(true)
	fake.setFailInitialize(true)
	if _, err := caller.Call(ctx, "support", "ask_agent", json.RawMessage(`{}`)); err == nil {
		t.Fatal("second Call succeeded, want failed re-initialization error")
	}
	if got := fake.initializeCount(); got != 2 {
		t.Fatalf("initialize calls = %d, want 2", got)
	}

	// The next call must open a fresh session instead of reusing the poisoned one.
	fake.setExpireCalls(false)
	fake.setFailInitialize(false)
	result, err := caller.Call(ctx, "support", "ask_agent", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("third Call: %v", err)
	}
	if result.Text != "in_progress" || result.IsError {
		t.Fatalf("third Call result = %+v", result)
	}
	if got := fake.initializeCount(); got != 3 {
		t.Fatalf("initialize calls = %d, want 3 (fresh session after eviction)", got)
	}
}

func TestRunMCPConfirmerApprovalReason(t *testing.T) {
	for _, tc := range []struct {
		name       string
		decision   bool
		wantReason string
	}{
		{name: "approve", decision: true, wantReason: "approved"},
		{name: "deny", decision: false, wantReason: "denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handle := &runHandle{pending: make(map[string]chan bool)}
			confirmer := &runMCPConfirmer{handle: handle}
			type confirmResult struct {
				approved bool
				reason   string
				err      error
			}
			done := make(chan confirmResult, 1)
			go func() {
				approved, reason, err := confirmer.Confirm(context.Background(),
					assistant.MCPConfirmRequest{ToolCallID: "tc-" + tc.name})
				done <- confirmResult{approved: approved, reason: reason, err: err}
			}()
			deadline := time.Now().Add(2 * time.Second)
			for !handle.decide("tc-"+tc.name, tc.decision) {
				if time.Now().After(deadline) {
					t.Fatal("confirmer did not register a pending decision")
				}
				time.Sleep(5 * time.Millisecond)
			}
			result := <-done
			if result.err != nil || result.approved != tc.decision || result.reason != tc.wantReason {
				t.Fatalf("Confirm = approved %v, reason %q, err %v; want %v and %q",
					result.approved, result.reason, result.err, tc.decision, tc.wantReason)
			}
		})
	}
}

func TestDebugCaptureIncludesMCP(t *testing.T) {
	const secretValue = "Bearer capture-secret-9876"
	ts, login, _, _, conversationID := setupAssistantRun(t, []provider.Response{
		mcpToolTurn("mcp-call-1", "mcp_support_ask_agent", `{"sessionId":"s1","text":"hi"}`),
		textTurn("The agent is working."),
	}, nil)
	admin, conversation := loadLogRun(t, ts, conversationID)
	grantMCPProfile(t, ts, admin.ID, conversation.ClusterID)
	fake := newRunFakeMCP(t)
	fake.setCallResult("in_progress", false)
	seedMCPRunServer(t, ts, store.CreateMCPServerParams{
		Name:        "support",
		Description: "Support assistant",
		URL:         fake.URL(),
		Enabled:     true,
		Global:      true,
		AutoRun:     true,
		Tools: []store.MCPServerTool{
			runMCPTestTool("ask_agent", "mcp_support_ask_agent", "Ask the agent", false),
		},
	}, []mcpHeader{{Name: "Authorization", Value: secretValue}})
	enableDebugMode(t, ts)

	resp := startAssistantRun(t, ts, login, conversationID, "ask support")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	_ = readBody(t, resp)

	runs := waitForCapturedRuns(t, ts, 1)
	calls := capturedCalls(t, ts, runs[0].ID)
	if len(calls) != 2 {
		t.Fatalf("captured calls = %d, want 2", len(calls))
	}
	first := capturedCall(t, ts, calls[0].ID)
	var firstReq captureRequest
	if err := json.Unmarshal(first.Request, &firstReq); err != nil {
		t.Fatalf("decode first captured request: %v", err)
	}
	foundTool := false
	for _, tool := range firstReq.Tools {
		if tool.Name == "mcp_support_ask_agent" {
			foundTool = true
		}
	}
	if !foundTool {
		t.Fatalf("captured tools missing mcp_support_ask_agent: %+v", firstReq.Tools)
	}
	second := capturedCall(t, ts, calls[1].ID)
	var secondReq captureRequest
	if err := json.Unmarshal(second.Request, &secondReq); err != nil {
		t.Fatalf("decode second captured request: %v", err)
	}
	var messages strings.Builder
	for _, message := range secondReq.Messages {
		for _, block := range message.Content {
			messages.WriteString(block.Text)
			messages.WriteString("\n")
		}
	}
	if !strings.Contains(messages.String(), "in_progress") {
		t.Fatalf("captured second request missing tool result:\n%s", messages.String())
	}
	for _, call := range []*store.AssistantLLMDebugCall{first, second} {
		for _, raw := range [][]byte{call.Request, call.Response} {
			if bytes.Contains(raw, []byte(secretValue)) || strings.Contains(string(raw), "capture-secret") {
				t.Fatalf("captured call leaked the header secret: %s", raw)
			}
		}
	}
	if got := fake.lastHeader("Authorization"); got != secretValue {
		t.Fatalf("MCP server Authorization header = %q, want configured value", got)
	}
}
