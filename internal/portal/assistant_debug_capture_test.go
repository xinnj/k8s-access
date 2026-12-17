package portal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

// gatedProvider blocks each Stream call until the test releases it. It lets a test
// observe or change the debug mode while one provider call is in flight.
type gatedProvider struct {
	started chan provider.Request
	release chan provider.Response
	errs    chan error
}

func newGatedProvider() *gatedProvider {
	return &gatedProvider{
		started: make(chan provider.Request, 8),
		release: make(chan provider.Response, 8),
		errs:    make(chan error, 8),
	}
}

func (g *gatedProvider) Stream(ctx context.Context, req provider.Request, onText func(string)) (*provider.Response, error) {
	g.started <- req
	select {
	case response := <-g.release:
		return &response, nil
	case err := <-g.errs:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (g *gatedProvider) Ping(context.Context) error { return nil }

// errorProvider fails every Stream call with err.
type errorProvider struct{ err error }

func (p *errorProvider) Stream(context.Context, provider.Request, func(string)) (*provider.Response, error) {
	return nil, p.err
}

func (p *errorProvider) Ping(context.Context) error { return nil }

func enableDebugMode(t *testing.T, ts *apiTestServer) {
	t.Helper()
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if _, err := ts.db.SetAssistantDebugEnabled(ctx, true, admin.ID); err != nil {
		t.Fatalf("SetAssistantDebugEnabled: %v", err)
	}
}

func capturedRuns(t *testing.T, ts *apiTestServer) []store.AssistantLLMDebugRun {
	t.Helper()
	runs, _, err := ts.db.ListAssistantLLMDebugRuns(context.Background(), store.AssistantLLMDebugRunFilter{Limit: 50})
	if err != nil {
		t.Fatalf("ListAssistantLLMDebugRuns: %v", err)
	}
	return runs
}

func capturedCalls(t *testing.T, ts *apiTestServer, runID uuid.UUID) []store.AssistantLLMDebugCallSummary {
	t.Helper()
	calls, err := ts.db.ListAssistantLLMDebugCallSummaries(context.Background(), runID)
	if err != nil {
		t.Fatalf("ListAssistantLLMDebugCallSummaries: %v", err)
	}
	return calls
}

func capturedCall(t *testing.T, ts *apiTestServer, callID uuid.UUID) *store.AssistantLLMDebugCall {
	t.Helper()
	call, err := ts.db.GetAssistantLLMDebugCall(context.Background(), callID)
	if err != nil {
		t.Fatalf("GetAssistantLLMDebugCall: %v", err)
	}
	return call
}

// waitForRunCreated waits briefly for the first debug row to appear. Capture writes after
// the provider returns, so the test polls instead of assuming an exact write time.
func waitForCapturedRuns(t *testing.T, ts *apiTestServer, count int) []store.AssistantLLMDebugRun {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		runs := capturedRuns(t, ts)
		if len(runs) == count {
			return runs
		}
		if time.Now().After(deadline) {
			t.Fatalf("captured runs = %d, want %d", len(runs), count)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAssistantDebugCaptureRecordsToolLoop(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl get pods"), textTurn("looks healthy")},
		[]assistant.ExecResult{{ExitCode: 0}})
	enableDebugMode(t, ts)

	resp := startAssistantRun(t, ts, login, conversationID, "why are pods restarting?")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	_ = readBody(t, resp)

	runs := waitForCapturedRuns(t, ts, 1)
	run := runs[0]
	if run.ConversationID != mustUUID(t, conversationID) {
		t.Fatalf("conversation = %v, want %s", run.ConversationID, conversationID)
	}
	if run.Kind != "chat" || run.Provider != "anthropic" || run.Model != "claude-opus-5-5" {
		t.Fatalf("run metadata = %+v", run)
	}
	if run.CallCount != 2 {
		t.Fatalf("call count = %d, want 2", run.CallCount)
	}
	calls := capturedCalls(t, ts, run.ID)
	if len(calls) != 2 || calls[0].Step != 1 || calls[1].Step != 2 {
		t.Fatalf("steps = %+v", calls)
	}

	first := capturedCall(t, ts, calls[0].ID)
	var firstReq captureRequest
	if err := json.Unmarshal(first.Request, &firstReq); err != nil {
		t.Fatalf("decode first request: %v", err)
	}
	if firstReq.MaxTokens == 0 || len(firstReq.Tools) == 0 || firstReq.System == "" {
		t.Fatalf("first request missing fields: %+v", firstReq)
	}
	if len(firstReq.Messages) != 1 || firstReq.Messages[0].Role != "user" ||
		len(firstReq.Messages[0].Content) != 1 || firstReq.Messages[0].Content[0].Text != "why are pods restarting?" {
		t.Fatalf("first request messages = %+v", firstReq.Messages)
	}
	var firstResp captureResponse
	if err := json.Unmarshal(first.Response, &firstResp); err != nil {
		t.Fatalf("decode first response: %v", err)
	}
	if firstResp.StopReason != "tool_use" || len(firstResp.Content) != 1 ||
		firstResp.Content[0].Type != "tool_call" || firstResp.Content[0].ToolName != "run_command" {
		t.Fatalf("first response = %+v", firstResp)
	}
	if calls[0].Result != "tool_call" || calls[1].Result != "answer" {
		t.Fatalf("results = %q, %q; want tool_call and answer", calls[0].Result, calls[1].Result)
	}

	second := capturedCall(t, ts, calls[1].ID)
	var secondReq captureRequest
	if err := json.Unmarshal(second.Request, &secondReq); err != nil {
		t.Fatalf("decode second request: %v", err)
	}
	if len(secondReq.Messages) != 3 {
		t.Fatalf("second request messages = %d, want 3", len(secondReq.Messages))
	}
	lastMessage := secondReq.Messages[len(secondReq.Messages)-1]
	if lastMessage.Role != "user" || len(lastMessage.Content) != 1 ||
		lastMessage.Content[0].Type != "tool_result" {
		t.Fatalf("second request last message = %+v", lastMessage)
	}
	if !strings.Contains(lastMessage.Content[0].Text, "NAME READY") {
		t.Fatalf("tool result missing command output: %q", lastMessage.Content[0].Text)
	}
	var secondResp captureResponse
	if err := json.Unmarshal(second.Response, &secondResp); err != nil {
		t.Fatalf("decode second response: %v", err)
	}
	if secondResp.StopReason != "end_turn" || len(secondResp.Content) != 1 || secondResp.Content[0].Text != "looks healthy" {
		t.Fatalf("second response = %+v", secondResp)
	}
}

func TestAssistantDebugCaptureIsOffByDefault(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t, []provider.Response{textTurn("hello")}, nil)
	resp := startAssistantRun(t, ts, login, conversationID, "hi")
	_ = readBody(t, resp)

	counts, err := ts.db.CountAssistantLLMDebugCaptured(context.Background())
	if err != nil {
		t.Fatalf("CountAssistantLLMDebugCaptured: %v", err)
	}
	if counts.Runs != 0 || counts.Calls != 0 {
		t.Fatalf("captured while debug mode is off: %+v", counts)
	}
}

func TestAssistantDebugCaptureSkipsPredictionAndPing(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("There are pods."),
		textTurn("kubectl describe pod api-7f9"),
	}, nil)
	enableDebugMode(t, ts)
	run := startAssistantRun(t, ts, login, conversationID, "what pods exist?")
	_ = readBody(t, run)

	if resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/predict", nil, login.CSRFToken); resp.StatusCode != http.StatusOK {
		t.Fatalf("predict status = %d", resp.StatusCode)
	} else {
		_ = readBody(t, resp)
	}
	providerImpl, _, err := ts.server.assistantProvider(context.Background())
	if err != nil {
		t.Fatalf("assistantProvider: %v", err)
	}
	if err := providerImpl.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	runs := waitForCapturedRuns(t, ts, 1)
	if runs[0].CallCount != 1 {
		t.Fatalf("call count = %d, want only the chat call", runs[0].CallCount)
	}
}

func TestAssistantDebugCaptureAnalyzeKind(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)
	enableDebugMode(t, ts)

	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), map[string]any{"question": "any problems?"}, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("analyze status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	_ = readBody(t, resp)

	runs := waitForCapturedRuns(t, ts, 1)
	if runs[0].Kind != "analyze" {
		t.Fatalf("kind = %q, want analyze", runs[0].Kind)
	}
	if runs[0].CallCount != 1 {
		t.Fatalf("call count = %d, want 1", runs[0].CallCount)
	}
}

func TestAssistantDebugCaptureRecordsProviderError(t *testing.T) {
	providerErr := errors.New("provider returned 503: busy")
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: &errorProvider{err: providerErr}})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "debug-error")
	enableAssistant(t, ts)
	enableDebugMode(t, ts)
	conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "error chat",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	resp := startAssistantRun(t, ts, login, conversation.ID.String(), "hello")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, providerErr.Error()) {
		t.Fatalf("stream status = %d, body = %s", resp.StatusCode, body)
	}

	runs := waitForCapturedRuns(t, ts, 1)
	calls := capturedCalls(t, ts, runs[0].ID)
	if len(calls) != 1 || !strings.Contains(calls[0].Error, providerErr.Error()) {
		t.Fatalf("calls = %+v, want recorded error", calls)
	}
	call := capturedCall(t, ts, calls[0].ID)
	if len(call.Response) != 0 {
		t.Fatalf("failed call response = %s, want nil", call.Response)
	}
	if len(call.Request) == 0 {
		t.Fatal("failed call request was not captured")
	}
}

func TestAssistantDebugCaptureMiddleOfRunFill(t *testing.T) {
	// Debug mode turns on between the two provider calls of one tool-loop run. Step 1 was
	// not captured; the record must keep step 2 as step 2, not renumber it to 1.
	gate := newGatedProvider()
	fakeExecutor := &recordingExecutor{results: []assistant.ExecResult{{ExitCode: 0}}}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: gate, AssistantExecutor: fakeExecutor})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "debug-middle")
	enableAssistant(t, ts)
	conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "middle chat",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	done := make(chan string, 1)
	go func() {
		resp := startAssistantRun(t, ts, login, conversation.ID.String(), "why is it crashing?")
		done <- readBody(t, resp)
	}()
	<-gate.started // step 1 request, debug off
	if status := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/debug",
		map[string]any{"enabled": true}, login.CSRFToken); status.StatusCode != http.StatusOK {
		t.Fatalf("start debug mode status = %d, body = %s", status.StatusCode, readBody(t, status))
	}
	gate.release <- toolTurn("kubectl get pods")
	secondReq := <-gate.started // step 2 request, debug on
	if len(secondReq.Messages) < 3 {
		t.Fatalf("second request messages = %d, want the tool result", len(secondReq.Messages))
	}
	gate.release <- textTurn("done")
	_ = <-done

	runs := waitForCapturedRuns(t, ts, 1)
	calls := capturedCalls(t, ts, runs[0].ID)
	if len(calls) != 1 || calls[0].Step != 2 {
		t.Fatalf("captured calls = %+v, want only step 2", calls)
	}
}

func TestAssistantDebugCaptureKeepsCallAcrossAdminStop(t *testing.T) {
	gate := newGatedProvider()
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: gate, AssistantExecutor: &recordingExecutor{}})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "debug-stop")
	enableAssistant(t, ts)
	enableDebugMode(t, ts)
	conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "stop chat",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	done := make(chan string, 1)
	go func() {
		resp := startAssistantRun(t, ts, login, conversation.ID.String(), "hello")
		done <- readBody(t, resp)
	}()
	select {
	case <-gate.started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider call never started")
	}

	// Stop debug mode while the call is in flight. This call started while on, so it
	// is kept; a call that starts after the stop is not.
	stopped, err := ts.db.SetAssistantDebugEnabled(ctx, false, admin.ID)
	if err != nil {
		t.Fatalf("SetAssistantDebugEnabled(false): %v", err)
	}
	if stopped.EnabledAt != nil {
		t.Fatal("debug mode remained on")
	}
	gate.release <- textTurn("first answer")
	_ = <-done

	runs := waitForCapturedRuns(t, ts, 1)
	if runs[0].CallCount != 1 {
		t.Fatalf("call count after stop = %d, want 1", runs[0].CallCount)
	}

	// A new call after the stop must not be captured. Answer the gated provider once.
	third := startAssistantRun(t, ts, login, conversation.ID.String(), "after stop")
	go func() {
		<-gate.started
		gate.release <- textTurn("should not be captured")
	}()
	_ = readBody(t, third)

	// The first run's captured calls stay at one; no new run or call appears.
	runsAfter := capturedRuns(t, ts)
	if len(runsAfter) != 1 || runsAfter[0].CallCount != 1 {
		t.Fatalf("captures after stop = %+v, want the one in-flight call only", runsAfter)
	}
}

func TestAssistantDebugCaptureCancelledCallIsRecorded(t *testing.T) {
	gate := newGatedProvider()
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: gate, AssistantExecutor: &recordingExecutor{}})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "debug-cancel")
	enableAssistant(t, ts)
	enableDebugMode(t, ts)
	conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "cancel chat",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	done := make(chan string, 1)
	go func() {
		resp := startAssistantRun(t, ts, login, conversation.ID.String(), "hello")
		done <- readBody(t, resp)
	}()
	<-gate.started
	if resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversation.ID.String()+"/stop", nil, login.CSRFToken); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("stop status = %d", resp.StatusCode)
	}
	_ = <-done

	runs := waitForCapturedRuns(t, ts, 1)
	calls := capturedCalls(t, ts, runs[0].ID)
	if len(calls) != 1 || calls[0].Error == "" {
		t.Fatalf("cancelled call = %+v, want recorded error", calls)
	}
	call := capturedCall(t, ts, calls[0].ID)
	if len(call.Response) != 0 {
		t.Fatalf("cancelled call response = %s, want nil", call.Response)
	}
}

func TestAssistantDebugCaptureSensitiveAndDisplayOutputAreWithheld(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl get secret db"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	enableDebugMode(t, ts)

	resp := startAssistantRun(t, ts, login, conversationID, "show me the secret")
	_ = readBody(t, resp)

	runs := waitForCapturedRuns(t, ts, 1)
	calls := capturedCalls(t, ts, runs[0].ID)
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	second := capturedCall(t, ts, calls[1].ID)
	if strings.Contains(string(second.Request), "NAME READY") {
		t.Fatalf("captured request leaked command output: %s", second.Request)
	}
	if !strings.Contains(string(second.Request), assistant.WithheldMarker) &&
		!strings.Contains(string(second.Request), assistant.DisplayedMarker) {
		t.Fatalf("captured request missing withheld/display marker: %s", second.Request)
	}
}

func TestAssistantDebugCaptureDoesNotChangeProviderResult(t *testing.T) {
	// The wrapper passes through the response and error unchanged. A capture write
	// failure is logged but never reaches the caller.
	ts, login, _, _, conversationID := setupAssistantRun(t, []provider.Response{textTurn("same answer")}, nil)
	enableDebugMode(t, ts)
	// Drop the capture tables after enabling so the mode read fails or the write fails.
	// The chat must still succeed with the provider's answer.
	ctx := context.Background()
	if _, err := ts.db.Pool.Exec(ctx, `DROP TABLE assistant_llm_debug_calls CASCADE`); err != nil {
		t.Fatalf("drop debug calls: %v", err)
	}
	if _, err := ts.db.Pool.Exec(ctx, `DROP TABLE assistant_llm_debug_runs CASCADE`); err != nil {
		t.Fatalf("drop debug runs: %v", err)
	}

	resp := startAssistantRun(t, ts, login, conversationID, "hello")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "same answer") {
		t.Fatalf("chat with capture failure: status = %d, body = %s", resp.StatusCode, body)
	}
}

func TestAssistantDebugCaptureCoversAnotherUsersRun(t *testing.T) {
	// The debug page shows all users' runs while capture is on. A regular user's chat is
	// captured and visible to an admin, but the user gets no admin access.
	gate := newGatedProvider()
	fakeExecutor := &recordingExecutor{results: []assistant.ExecResult{{ExitCode: 0}}}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: gate, AssistantExecutor: fakeExecutor})
	adminLogin := loginAdmin(t, ts.testServer)
	enableAssistant(t, ts)
	ctx := context.Background()
	admin, _ := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	cluster := seedAssistantCluster(t, ts, admin.ID, "debug-member")
	group, err := ts.db.GetGroupByName(ctx, "debug-member-team")
	if err != nil {
		t.Fatalf("GetGroupByName: %v", err)
	}
	if _, err := ts.db.SetGroupAIAccess(ctx, group.ID, true); err != nil {
		t.Fatalf("SetGroupAIAccess: %v", err)
	}
	conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "admin conversation",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	// Start capture as the admin before the member sends.
	if resp := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/debug",
		map[string]any{"enabled": true}, adminLogin.CSRFToken); resp.StatusCode != http.StatusOK {
		t.Fatalf("start debug mode status = %d", resp.StatusCode)
	}

	member, memberLogin := createMember(t, ts, "debug-chat-member@example.com", "debug-member-team")
	memberConversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: member.ID, ClusterID: cluster.ID, Title: "member question",
	})
	if err != nil {
		t.Fatalf("CreateConversation member: %v", err)
	}

	done := make(chan string, 1)
	go func() {
		resp := ts.doJSON(t, http.MethodPost,
			"/api/v1/me/assistant/conversations/"+memberConversation.ID.String()+"/messages",
			map[string]any{"content": "why is the member pod restarting?"}, memberLogin.CSRFToken)
		done <- readBody(t, resp)
	}()
	select {
	case <-gate.started:
	case <-time.After(3 * time.Second):
		t.Fatal("member provider call never started")
	}
	gate.release <- textTurn("memory limit reached")
	_ = <-done

	runs := waitForCapturedRuns(t, ts, 1)
	if runs[0].UserID != member.ID || runs[0].ConversationID != memberConversation.ID {
		t.Fatalf("captured run = %+v, want the member's run", runs[0])
	}
	if runs[0].Model != "claude-opus-5-5" {
		t.Fatalf("model = %q", runs[0].Model)
	}
	_ = conversation
}
