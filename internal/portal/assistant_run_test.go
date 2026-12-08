package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

type scriptedProvider struct {
	mu        sync.Mutex
	responses []provider.Response
	requests  []provider.Request
	calls     int
}

func (s *scriptedProvider) Stream(_ context.Context, req provider.Request, onText func(string)) (*provider.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.calls
	s.calls++
	s.requests = append(s.requests, req)
	if index >= len(s.responses) {
		index = len(s.responses) - 1
	}
	response := s.responses[index]
	for _, block := range response.Content {
		if block.Type == "text" && onText != nil {
			onText(block.Text)
		}
	}
	return &response, nil
}

func (s *scriptedProvider) Ping(context.Context) error { return nil }

type recordingExecutor struct {
	mu            sync.Mutex
	results       []assistant.ExecResult
	requests      []assistant.ExecRequest
	cancelled     chan struct{}
	block         bool
	stderrPerCall []string
}

func (r *recordingExecutor) Execute(ctx context.Context, req assistant.ExecRequest, onEvent func(assistant.ExecEvent)) (assistant.ExecResult, error) {
	r.mu.Lock()
	index := len(r.requests)
	r.requests = append(r.requests, req)
	var result assistant.ExecResult
	if index < len(r.results) {
		result = r.results[index]
	}
	var stderr string
	if index < len(r.stderrPerCall) {
		stderr = r.stderrPerCall[index]
	}
	r.mu.Unlock()
	if len(req.Argv) > 0 && req.Argv[0] == "kubectl" {
		if onEvent != nil {
			onEvent(assistant.ExecEvent{Type: "stdout", Data: []byte("NAME READY")})
			if stderr != "" {
				onEvent(assistant.ExecEvent{Type: "stderr", Data: []byte(stderr)})
			}
		}
	}
	if r.block {
		<-ctx.Done()
		if r.cancelled != nil {
			close(r.cancelled)
		}
		return assistant.ExecResult{ExitCode: -1}, ctx.Err()
	}
	return result, nil
}

func (r *recordingExecutor) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func startAssistantRun(t *testing.T, ts *apiTestServer, login loginResponse, conversationID string, content string) *http.Response {
	t.Helper()
	return ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/messages",
		map[string]any{"content": content}, login.CSRFToken)
}

func setupAssistantRun(t *testing.T, responses []provider.Response, results []assistant.ExecResult) (*apiTestServer, loginResponse, *scriptedProvider, *recordingExecutor, string) {
	t.Helper()
	return setupAssistantRunWith(t, responses, results, false)
}

func setupAssistantRunWith(t *testing.T, responses []provider.Response, results []assistant.ExecResult, block bool) (*apiTestServer, loginResponse, *scriptedProvider, *recordingExecutor, string) {
	t.Helper()
	fakeProvider := &scriptedProvider{responses: responses}
	fakeExecutor := &recordingExecutor{results: results, block: block, cancelled: make(chan struct{})}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: fakeProvider, AssistantExecutor: fakeExecutor})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "assistant-run")
	enableAssistant(t, ts)
	create := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations", map[string]any{
		"cluster_id": cluster.ID.String(),
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create conversation status = %d", create.StatusCode)
	}
	var created struct {
		Conversation struct {
			ID string `json:"id"`
		} `json:"conversation"`
	}
	decodeJSON(t, create, &created)
	return ts, login, fakeProvider, fakeExecutor, created.Conversation.ID
}

func toolTurn(command string) provider.Response {
	input, _ := json.Marshal(map[string]any{
		"command": command, "read_output": true, "purpose": "check",
	})
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command", Input: input},
		},
	}
}

func toolTurnDisplay(command string) provider.Response {
	input, _ := json.Marshal(map[string]any{
		"command": command, "read_output": false, "purpose": "show",
	})
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command", Input: input},
		},
	}
}

func toolTurnDisplayWithPurpose(command, purpose string) provider.Response {
	input, _ := json.Marshal(map[string]any{
		"command": command, "read_output": false, "purpose": purpose,
	})
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command", Input: input},
		},
	}
}

func textTurn(text string) provider.Response {
	return provider.Response{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: text}}}
}

func TestCommandLimiterIsSeparateFromChat(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {})
	if ts.server.commandLimiter == nil {
		t.Fatal("commandLimiter is not configured")
	}
	key := "user-1"
	for i := 0; i < assistantCommandsPerMinute; i++ {
		if !ts.server.commandLimiter.Allow(key) {
			t.Fatalf("command %d rejected before the limit", i+1)
		}
	}
	if ts.server.commandLimiter.Allow(key) {
		t.Fatalf("command %d must be rejected", assistantCommandsPerMinute+1)
	}
	if !ts.server.messageLimiter.Allow(key) {
		t.Fatal("the chat limiter must be untouched by command traffic")
	}
}

func TestRunRetriesUnauthorizedOnce(t *testing.T) {
	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl get pods"), textTurn("done")},
		[]assistant.ExecResult{
			{ExitCode: 1, StderrTail: "Error from server (Unauthorized): token expired"},
			{ExitCode: 0},
		})
	resp := startAssistantRun(t, ts, login, conversationID, "show pods")
	if resp.StatusCode != http.StatusOK {
		body := readBody(t, resp)
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	body := readBody(t, resp)
	if executorFake.count() != 2 {
		t.Fatalf("executor calls = %d, want 2", executorFake.count())
	}
	// Output streams live, so the failed attempt reaches the client before the retry;
	// a reset between them keeps one clean execution on the card.
	firstChunk := strings.Index(body, `"data":"NAME READY"`)
	resetAt := strings.Index(body, `"type":"output_reset"`)
	if firstChunk < 0 || resetAt < 0 || firstChunk > resetAt {
		t.Fatalf("stream did not reset after the failed attempt:\n%s", body)
	}
	if string(executorFake.requests[0].Kubeconfig) == string(executorFake.requests[1].Kubeconfig) {
		t.Fatal("retry reused the expired kubeconfig")
	}

	ts2, login2, _, executor2, conv2 := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl get pods"), textTurn("forbidden")},
		[]assistant.ExecResult{{ExitCode: 1, StderrTail: "Error from server (Forbidden): pods is forbidden"}})
	resp2 := startAssistantRun(t, ts2, login2, conv2, "show pods")
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("forbidden status = %d", resp2.StatusCode)
	}
	_ = readBody(t, resp2)
	if executor2.count() != 1 {
		t.Fatalf("forbidden executor calls = %d, want 1", executor2.count())
	}
}

func TestRunRetriesUnauthorizedOnStderrMidCommand(t *testing.T) {
	// A mid-command 401 that ends in success is application output (for example the
	// text of `kubectl logs`). It must not re-run the command; only a failed command's
	// stderr tail is eligible for the single retry.
	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl get pods"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}, {ExitCode: 0}})
	executorFake.stderrPerCall = []string{"Error from server (Unauthorized): token expired"}

	resp := startAssistantRun(t, ts, login, conversationID, "show pods")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if executorFake.count() != 1 {
		t.Fatalf("executor calls = %d, want 1 (successful output must not trigger a retry)", executorFake.count())
	}
}

func TestRunDoesNotRetryWhenLogOutputMentionsUnauthorized(t *testing.T) {
	// kubectl logs prints application output. A log line that happens to contain an
	// authentication error must never cause the command to run a second time.
	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl logs deploy/api"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	executorFake.stderrPerCall = []string{"Error from server (Unauthorized): the token was rotated upstream"}

	resp := startAssistantRun(t, ts, login, conversationID, "show logs")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if executorFake.count() != 1 {
		t.Fatalf("executor calls = %d, want 1; log text must not trigger a retry", executorFake.count())
	}
}

func TestRunRetriesGatewayPlaintextUnauthorized(t *testing.T) {
	// The gateway itself rejects an expired token with "invalid or expired token", which
	// never passes through the API server. It must still be retried once.
	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl get pods"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 1, StderrTail: "invalid or expired token"}, {ExitCode: 0}})

	resp := startAssistantRun(t, ts, login, conversationID, "show pods")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if executorFake.count() != 2 {
		t.Fatalf("executor calls = %d, want a retry after the gateway 401", executorFake.count())
	}
}

func TestRunRetriesClientCredentialsUnauthorized(t *testing.T) {
	// kubectl reports a 401 with a non-JSON body (the gateway's or the API server's) as
	// "the server has asked for the client to provide credentials". That is exactly the
	// text the live ci deployment produced, and it must trigger the same one retry.
	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl version"), textTurn("done")},
		[]assistant.ExecResult{
			{ExitCode: 1, StderrTail: "error: You must be logged in to the server (the server has asked for the client to provide credentials)"},
			{ExitCode: 0},
		})

	resp := startAssistantRun(t, ts, login, conversationID, "check the cluster")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if executorFake.count() != 2 {
		t.Fatalf("executor calls = %d, want a retry after the credentials 401", executorFake.count())
	}
}

func TestRunStopsAfterSecondUnauthorized(t *testing.T) {
	// A retry that fails with the same 401 ends the command; it must not loop.
	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl get pods"), textTurn("failed")},
		[]assistant.ExecResult{
			{ExitCode: 1, StderrTail: "invalid or expired token"},
			{ExitCode: 1, StderrTail: "invalid or expired token"},
		})

	resp := startAssistantRun(t, ts, login, conversationID, "show pods")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if executorFake.count() != 2 {
		t.Fatalf("executor calls = %d, want exactly 2", executorFake.count())
	}
}

func TestRunCancelledByDisconnect(t *testing.T) {
	ts, login, _, executorFake, conversationID := setupAssistantRunWith(t,
		[]provider.Response{toolTurn("kubectl get pods"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}}, true)
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		ts.baseURL+"/api/v1/me/assistant/conversations/"+conversationID+"/messages",
		strings.NewReader(`{"content":"show pods"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(csrfHeaderName, login.CSRFToken)
	requestDone := make(chan error, 1)
	go func() {
		_, err := ts.client.Do(req)
		requestDone <- err
	}()
	// Cancel only once the command is actually running, so the test exercises the
	// disconnect path rather than a pre-run cancellation.
	waitDeadline := time.Now().Add(2 * time.Second)
	for executorFake.count() == 0 && time.Now().Before(waitDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if executorFake.count() == 0 {
		cancel()
		t.Fatal("executor was never called")
	}
	cancel()
	select {
	case <-requestDone:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not return after cancellation")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if hasInterruptedRun(t, ts, conversationID) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs, _ := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	t.Fatalf("no interrupted tool run after disconnect; executor calls = %d, runs = %+v", executorFake.count(), runs)
}

func TestConfirmationExpires(t *testing.T) {
	previous := confirmationTimeout
	confirmationTimeout = 80 * time.Millisecond
	t.Cleanup(func() { confirmationTimeout = previous })

	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl delete pod web-0"), textTurn("not done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "delete it")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, "confirmation_required") || !strings.Contains(body, "command_denied") {
		t.Fatalf("sse = %s", body)
	}
	// The UI must be able to post the decision even when the command auto-created the
	// conversation, so the event has to name the conversation it belongs to.
	if !strings.Contains(body, `"conversation_id":"`+conversationID+`"`) {
		t.Fatalf("confirmation event is missing the conversation id: %s", body)
	}
	if executorFake.count() != 0 {
		t.Fatalf("executed %d commands, want 0", executorFake.count())
	}
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 || runs[0].Status != "denied" {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
}

func hasInterruptedRun(t *testing.T, ts *apiTestServer, conversationID string) bool {
	t.Helper()
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		return false
	}
	for _, run := range runs {
		if run.Status == "interrupted" {
			return true
		}
	}
	return false
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	var builder strings.Builder
	buffer := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buffer)
		builder.Write(buffer[:n])
		if err != nil {
			break
		}
	}
	return builder.String()
}

func TestApprovedMutationReusesTheConfirmationRow(t *testing.T) {
	previous := confirmationTimeout
	confirmationTimeout = 2 * time.Second
	t.Cleanup(func() { confirmationTimeout = previous })

	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl delete pod web-0"), textTurn("deleted")},
		[]assistant.ExecResult{{ExitCode: 0}})
	requestDone := make(chan *http.Response, 1)
	go func() {
		requestDone <- startAssistantRun(t, ts, login, conversationID, "delete it")
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !hasAwaitingConfirmation(t, ts, conversationID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs before approve = %+v, err = %v", runs, err)
	}
	decision := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/tool-runs/"+runs[0].ID.String()+"/decision",
		map[string]any{"decision": "approve"}, login.CSRFToken)
	if decision.StatusCode != http.StatusNoContent {
		t.Fatalf("decision status = %d", decision.StatusCode)
	}
	_ = readBody(t, <-requestDone)
	if executorFake.count() != 1 {
		t.Fatalf("executor calls = %d, want 1", executorFake.count())
	}
	runs, _ = ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if len(runs) != 1 {
		t.Fatalf("tool runs = %d, want 1 (the confirmation row must be reused)", len(runs))
	}
	if runs[0].Status != "finished" {
		t.Fatalf("run status = %q, want finished", runs[0].Status)
	}
	// The confirmation row is updated, so the model's purpose must land there too.
	if runs[0].Purpose != "check" {
		t.Fatalf("stored purpose = %q, want check", runs[0].Purpose)
	}
}

func TestRunStoresTheToolPurpose(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurnDisplay("kubectl get pods"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "show the pods")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, `"purpose":"show"`) {
		t.Fatalf("command_started does not carry the purpose:\n%s", body)
	}
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 {
		t.Fatalf("tool runs = %d, err = %v", len(runs), err)
	}
	if runs[0].Purpose != "show" {
		t.Fatalf("stored purpose = %q, want show", runs[0].Purpose)
	}
}

func TestPurposeLabelRemovesTheReasoning(t *testing.T) {
	cases := []struct {
		name    string
		purpose string
		want    string
	}{
		{"full-width parenthesis", "定位 ingress-nginx Pod（需要读取输出才能拼出 logs 命令）", "定位 ingress-nginx Pod"},
		{"ascii parenthesis", "List the pods (needed before logs)", "List the pods"},
		{"no reasoning", "Follow the Jenkins pod logs", "Follow the Jenkins pod logs"},
		{"empty", "", ""},
		{"caps a long label", strings.Repeat("a", 60), strings.Repeat("a", 48) + "…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := purposeLabel(tc.purpose); got != tc.want {
				t.Fatalf("purposeLabel(%q) = %q, want %q", tc.purpose, got, tc.want)
			}
		})
	}
}

func TestRunKeepsTheReasoningLiveAndStoresTheShortLabel(t *testing.T) {
	const purpose = "定位 ingress-nginx Pod（需要读取输出才能拼出 logs 命令）"
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurnDisplayWithPurpose("kubectl get pods", purpose), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "find the pods")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	// The live card gets the full text, reasoning included.
	if !strings.Contains(body, `"purpose":"`+purpose+`"`) {
		t.Fatalf("command_started does not carry the full purpose:\n%s", body)
	}
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 {
		t.Fatalf("tool runs = %d, err = %v", len(runs), err)
	}
	// The stored row drops the parenthetical reasoning so it does not stay in the
	// transcript after the run.
	if runs[0].Purpose != "定位 ingress-nginx Pod" {
		t.Fatalf("stored purpose = %q, want the short label", runs[0].Purpose)
	}
}

func TestConversationDetailTrimsAnOldPurpose(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t, nil, nil)
	_, err := ts.db.CreateToolRun(context.Background(), store.NewToolRun{
		ConversationID: mustUUID(t, conversationID),
		ToolCallID:     "c-old",
		Command:        "kubectl get pods",
		Classification: "read_only",
		Mode:           "display",
		Initiator:      "assistant",
		Status:         "finished",
		Purpose:        "定位 ingress-nginx Pod（需要读取输出才能拼出 logs 命令）",
	})
	if err != nil {
		t.Fatalf("CreateToolRun: %v", err)
	}
	resp := ts.doJSON(t, http.MethodGet,
		"/api/v1/me/assistant/conversations/"+conversationID, nil, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var detail struct {
		ToolRuns []store.ToolRun `json:"tool_runs"`
	}
	decodeJSON(t, resp, &detail)
	if len(detail.ToolRuns) != 1 {
		t.Fatalf("tool runs = %d, want 1", len(detail.ToolRuns))
	}
	if detail.ToolRuns[0].Purpose != "定位 ingress-nginx Pod" {
		t.Fatalf("response purpose = %q, want the short label", detail.ToolRuns[0].Purpose)
	}
}

func TestRunUsesConfiguredLimitsAndMaxTokens(t *testing.T) {
	previous := runLimits
	runLimits = assistantLimits{Timeout: 11 * time.Second, FollowTimeout: 22 * time.Minute, IdleTimeout: 33 * time.Second}
	t.Cleanup(func() { runLimits = previous })

	ts, login, fakeProvider, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurnDisplay("kubectl logs -f deploy/web"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	if err := ts.db.SaveLLMSettings(context.Background(), store.LLMSettings{
		Provider: "anthropic", BaseURL: "https://api.anthropic.com", Model: "claude-opus-5-5",
		APIKeyEnc: "v1:cipher", MaxOutputTokens: 8192, TimeoutSeconds: 120, Enabled: true,
	}); err != nil {
		t.Fatalf("SaveLLMSettings: %v", err)
	}
	resp := startAssistantRun(t, ts, login, conversationID, "stream logs")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if executorFake.count() != 1 {
		t.Fatalf("executor calls = %d", executorFake.count())
	}
	request := executorFake.requests[0]
	if request.Timeout != 22*time.Minute || request.IdleTimeout != 33*time.Second {
		t.Fatalf("timeouts = %s/%s, want follow timeout 22m and idle 33s", request.Timeout, request.IdleTimeout)
	}
	if len(fakeProvider.requests) == 0 || fakeProvider.requests[0].MaxTokens != 8192 {
		t.Fatalf("max tokens = %v, want the settings value 8192", fakeProvider.requests[0].MaxTokens)
	}
}

func TestRunRecordsTheIdleReason(t *testing.T) {
	// The model-driven follow stops on the same idle limit; its card must say why too.
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurnDisplay("kubectl logs -f deploy/web"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: -1, Reason: "idle"}})
	resp := startAssistantRun(t, ts, login, conversationID, "watch the logs")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, `"reason":"idle"`) {
		t.Fatalf("command_finished does not carry the idle reason:\n%s", body)
	}
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 {
		t.Fatalf("tool runs = %d, err = %v", len(runs), err)
	}
	if runs[0].FinishReason != "idle" {
		t.Fatalf("stored finish reason = %q, want idle", runs[0].FinishReason)
	}
}

func TestStopEndsOnlyTheRunningFollow(t *testing.T) {
	// Stop during a model-driven display follow ends that follow, not the turn: the model
	// must be told the user stopped it and get the chance to answer.
	ts, login, fakeProvider, executorFake, conversationID := setupAssistantRunWith(t,
		[]provider.Response{toolTurnDisplay("kubectl logs -f deploy/web"), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: -1}}, true)
	requestDone := make(chan *http.Response, 1)
	go func() {
		requestDone <- startAssistantRun(t, ts, login, conversationID, "follow the logs")
	}()
	deadline := time.Now().Add(3 * time.Second)
	for executorFake.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if executorFake.count() == 0 {
		t.Fatal("the follow never started")
	}

	stop := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/stop", nil, login.CSRFToken)
	_ = readBody(t, stop)
	if stop.StatusCode != http.StatusNoContent {
		t.Fatalf("stop status = %d, want 204", stop.StatusCode)
	}
	select {
	case <-executorFake.cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not cancel the follow")
	}

	// The turn continues: the model's next turn is delivered and the stream finishes.
	var response *http.Response
	select {
	case response = <-requestDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn did not finish after the follow was stopped")
	}
	body := readBody(t, response)
	if !strings.Contains(body, "done") {
		t.Fatalf("the model did not answer after the stop:\n%s", body)
	}
	if !strings.Contains(body, `"reason":"stopped by the user"`) {
		t.Fatalf("command_finished does not say the user stopped it:\n%s", body)
	}

	// The model received a tool result that names the stop, not a raw failure.
	last := fakeProvider.requests[len(fakeProvider.requests)-1]
	toolResult := ""
	for _, block := range last.Messages[len(last.Messages)-1].Content {
		if block.Type == "tool_result" {
			toolResult = block.Text
		}
	}
	if !strings.Contains(toolResult, "the user stopped this run") {
		t.Fatalf("tool result = %q, want the stop named", toolResult)
	}

	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 {
		t.Fatalf("tool runs = %d, err = %v", len(runs), err)
	}
	if runs[0].Status != "interrupted" {
		t.Fatalf("run status = %q, want interrupted", runs[0].Status)
	}
}
