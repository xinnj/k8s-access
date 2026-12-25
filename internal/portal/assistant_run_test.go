package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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

func (s *scriptedProvider) Stream(ctx context.Context, req provider.Request, onText func(string)) (*provider.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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

// blockingTextProvider streams one text delta, then waits for the run context to end.
type blockingTextProvider struct {
	started chan struct{}
	once    sync.Once
}

func (b *blockingTextProvider) Stream(ctx context.Context, _ provider.Request, onText func(string)) (*provider.Response, error) {
	if onText != nil {
		onText("partial answer")
	}
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func (b *blockingTextProvider) Ping(context.Context) error { return nil }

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
	// disconnect path rather than a pre-run cancellation. The wait is generous: the whole
	// suite shares one Postgres, and under load the first tool call can take seconds.
	waitDeadline := time.Now().Add(30 * time.Second)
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
	ts, login, _, executorFake, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl delete pod web-0"), textTurn("deleted")},
		[]assistant.ExecResult{{ExitCode: 0}})
	requestDone := make(chan *http.Response, 1)
	go func() {
		requestDone <- startAssistantRun(t, ts, login, conversationID, "delete it")
	}()
	runID := waitForAwaitingConfirmation(t, ts, conversationID, 30*time.Second)
	if runID == "" {
		t.Fatal("no pending confirmation")
	}
	runs, err := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs before approve = %+v, err = %v", runs, err)
	}
	decision := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/tool-runs/"+runID+"/decision",
		map[string]any{"decision": "approve"}, login.CSRFToken)
	if decision.StatusCode != http.StatusNoContent {
		t.Fatalf("decision status = %d", decision.StatusCode)
	}
	body := readBody(t, <-requestDone)
	// The confirmation event opens the live run before the agent repeats it with the
	// purpose. Both must mark the analysis run so the console never draws its card.
	if got := strings.Count(body, `"read_output":true`); got != 2 {
		t.Fatalf("command_started events carrying the output mode = %d, want 2:\n%s", got, body)
	}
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
	// The confirmation row is updated with the model's step sentence.
	if runs[0].Purpose != "check" {
		t.Fatalf("stored purpose = %q, want check", runs[0].Purpose)
	}
}

func TestRunStoresThePurpose(t *testing.T) {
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

func TestConversationDetailReturnsThePurpose(t *testing.T) {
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
	if detail.ToolRuns[0].Purpose != "定位 ingress-nginx Pod（需要读取输出才能拼出 logs 命令）" {
		t.Fatalf("response purpose = %q, want the stored step sentence", detail.ToolRuns[0].Purpose)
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

// storeLogSearchTurn stores one log search and its tool result the way production does:
// the row in assistant_log_searches, the assistant's tool_call message, and the user-role
// tool_result message as json.Marshal of []provider.Block.
func storeLogSearchTurn(t *testing.T, ts *apiTestServer, conversationID uuid.UUID, toolCallID, output, status string) {
	t.Helper()
	ctx := context.Background()
	search, err := ts.db.CreateLogSearch(ctx, store.NewLogSearch{
		ConversationID: conversationID,
		ToolCallID:     toolCallID,
		Query:          json.RawMessage(`{"mode":"sample","start":"2026-12-11T00:00:00Z","end":"2026-12-11T01:00:00Z"}`),
		Summary:        "namespaces=my",
		Mode:           "sample",
	})
	if err != nil {
		t.Fatalf("CreateLogSearch: %v", err)
	}
	finished := time.Now()
	if err := ts.db.FinishLogSearch(ctx, search.ID, store.LogSearchUpdate{
		Status: status, Output: &output, FinishedAt: &finished,
	}); err != nil {
		t.Fatalf("FinishLogSearch: %v", err)
	}
	call, err := json.Marshal([]provider.Block{{
		Type: "tool_call", ToolCallID: toolCallID, ToolName: "search_logs",
		Input: json.RawMessage(`{"purpose":"find the errors"}`),
	}})
	if err != nil {
		t.Fatalf("marshal tool call: %v", err)
	}
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversationID, Role: "assistant", Content: call,
	}); err != nil {
		t.Fatalf("AppendMessage tool call: %v", err)
	}
	result, err := json.Marshal([]provider.Block{
		{Type: "tool_result", ToolCallID: toolCallID, Text: "placeholder"},
	})
	if err != nil {
		t.Fatalf("marshal tool result: %v", err)
	}
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversationID, Role: "user", Content: result,
	}); err != nil {
		t.Fatalf("AppendMessage tool result: %v", err)
	}
}

// storeAnalysisCommandTurn stores one finished analysis command and its tool result.
func storeAnalysisCommandTurn(t *testing.T, ts *apiTestServer, conversationID uuid.UUID, toolCallID, output string) {
	t.Helper()
	ctx := context.Background()
	run, err := ts.db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: conversationID, ToolCallID: toolCallID,
		Command: "kubectl get pods", Classification: "read_only",
		Mode: "analysis", Initiator: "assistant", Status: "running",
	})
	if err != nil {
		t.Fatalf("CreateToolRun: %v", err)
	}
	finished := time.Now()
	exit := 0
	if err := ts.db.UpdateToolRun(ctx, run.ID, store.ToolRunUpdate{
		Status: "finished", Output: &output, ExitCode: &exit, FinishedAt: &finished,
	}); err != nil {
		t.Fatalf("UpdateToolRun: %v", err)
	}
	result, err := json.Marshal([]provider.Block{
		{Type: "tool_result", ToolCallID: toolCallID, Text: "placeholder"},
	})
	if err != nil {
		t.Fatalf("marshal tool result: %v", err)
	}
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversationID, Role: "user", Content: result,
	}); err != nil {
		t.Fatalf("AppendMessage tool result: %v", err)
	}
}

func TestConversationMessagesReplaysLogSearches(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	conversationUUID := mustUUID(t, conversationID)
	storeLogSearchTurn(t, ts, conversationUUID, "log-1", "log one: connection refused", "finished")
	storeLogSearchTurn(t, ts, conversationUUID, "log-2", "log two: timeout after 30s", "finished")

	messages, err := ts.server.conversationMessages(context.Background(), conversationUUID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	history := string(encoded)
	for _, want := range []string{"log one: connection refused", "log two: timeout after 30s"} {
		if !strings.Contains(history, want) {
			t.Fatalf("history lost the log search output %q: %q", want, history)
		}
	}
	if strings.Contains(history, clearedOutputMarker) {
		t.Fatalf("a recent log search was cleared: %q", history)
	}
	if !strings.Contains(history, `"ToolName":"search_logs"`) {
		t.Fatalf("the log-search tool call is missing: %q", history)
	}
}

func TestConversationMessagesClearsOldLogSearches(t *testing.T) {
	// Commands and log searches share one 12-result budget: a long diagnosis cannot grow
	// the provider context without bound, and one kind cannot push out the other.
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	conversationUUID := mustUUID(t, conversationID)

	const outputs = maxReplayedToolOutputs + 1
	for i := 0; i < outputs; i++ {
		if i%2 == 0 {
			storeLogSearchTurn(t, ts, conversationUUID,
				fmt.Sprintf("log-%02d", i), fmt.Sprintf("log-output-%02d", i), "finished")
			continue
		}
		storeAnalysisCommandTurn(t, ts, conversationUUID,
			fmt.Sprintf("cmd-%02d", i), fmt.Sprintf("command-output-%02d", i))
	}

	messages, err := ts.server.conversationMessages(context.Background(), conversationUUID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	history := string(encoded)
	if strings.Contains(history, "log-output-00") {
		t.Fatalf("the oldest log search was still replayed: %q", history)
	}
	for _, want := range []string{"log-output-02", "command-output-01", "log-output-12", "command-output-11"} {
		if !strings.Contains(history, want) {
			t.Fatalf("newest result %q was cleared: %q", want, history)
		}
	}
	if got := strings.Count(history, clearedLogSearchMarker); got != 1 {
		t.Fatalf("log-search cleared markers = %d, want exactly the one oldest result: %q", got, history)
	}
	if strings.Contains(history, clearedOutputMarker) {
		t.Fatalf("a command was wrongly cleared or used the log-search marker: %q", history)
	}
}

func TestConversationMessagesMarksMissingLogSearchResult(t *testing.T) {
	// A search_logs result whose row was never stored must not read like a command's
	// security block; an unknown run_command result keeps the existing withheld marker.
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	conversationUUID := mustUUID(t, conversationID)
	ctx := context.Background()

	appendTurn := func(role, toolCallID, toolName, resultText string) {
		t.Helper()
		block := provider.Block{Type: "tool_call", ToolCallID: toolCallID, ToolName: toolName}
		if toolName == "" {
			block = provider.Block{Type: "tool_result", ToolCallID: toolCallID, Text: resultText}
		}
		content, err := json.Marshal([]provider.Block{block})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
			ConversationID: conversationUUID, Role: role, Content: content,
		}); err != nil {
			t.Fatalf("AppendMessage: %v", err)
		}
	}
	appendTurn("assistant", "log-missing", "search_logs", "")
	appendTurn("user", "log-missing", "", "search results placeholder")
	appendTurn("assistant", "cmd-missing", "run_command", "")
	appendTurn("user", "cmd-missing", "", "command results placeholder")

	messages, err := ts.server.conversationMessages(ctx, conversationUUID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	history := string(encoded)
	if !strings.Contains(history, missingLogSearchMarker) {
		t.Fatalf("history missing the log-search marker %q: %q", missingLogSearchMarker, history)
	}
	if !strings.Contains(history, assistant.WithheldMarker) {
		t.Fatalf("an unknown command result lost the withheld marker: %q", history)
	}
	if strings.Contains(history, "search results placeholder") {
		t.Fatalf("a missing log search replayed its placeholder: %q", history)
	}
}

func TestConversationMessagesMarksInterruptedLogSearch(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	conversationUUID := mustUUID(t, conversationID)
	storeLogSearchTurn(t, ts, conversationUUID, "log-failed", "failed search output", "failed")
	storeLogSearchTurn(t, ts, conversationUUID, "log-interrupted", "interrupted search output", "interrupted")

	messages, err := ts.server.conversationMessages(context.Background(), conversationUUID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	history := string(encoded)
	for _, marker := range []string{
		"[log search did not finish: failed]",
		"[log search did not finish: interrupted]",
	} {
		if !strings.Contains(history, marker) {
			t.Fatalf("history missing %q: %q", marker, history)
		}
	}
	for _, output := range []string{"failed search output", "interrupted search output"} {
		if strings.Contains(history, output) {
			t.Fatalf("an unfinished search replayed its output %q: %q", output, history)
		}
	}
}

func TestChatTimezoneReachesPrompt(t *testing.T) {
	// The timezone reaches the prompt only through the log tool's context, so this run
	// needs a configured source and a log-search grant.
	ts, login, fakeProvider, _, _, conversationID := setupAssistantLogRun(t,
		[]provider.Response{textTurn("ok")}, &fakeLogSource{}, true)

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/messages",
		map[string]any{"content": "when did it fail?", "timezone": "Asia/Shanghai"}, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if len(fakeProvider.requests) == 0 {
		t.Fatal("the provider was never called")
	}
	if !strings.Contains(fakeProvider.requests[0].System, "Asia/Shanghai") {
		t.Fatalf("the system prompt does not carry the user's timezone:\n%s", fakeProvider.requests[0].System)
	}
}

func TestChatRejectsInvalidTimezone(t *testing.T) {
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
		[]provider.Response{textTurn("ok")}, nil)

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/messages",
		map[string]any{"content": "hi", "timezone": "Mars/Olympus"}, login.CSRFToken)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	var body map[string]string
	decodeJSON(t, resp, &body)
	if body["error"] != "invalid timezone" {
		t.Fatalf("error = %q, want the timezone rejection", body["error"])
	}
	if len(fakeProvider.requests) != 0 {
		t.Fatalf("provider calls = %d, want none before the rejection", len(fakeProvider.requests))
	}
}

func TestChatLanguageReachesPrompt(t *testing.T) {
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
		[]provider.Response{textTurn("ok")}, nil)

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/messages",
		map[string]any{"content": "hi", "language": "zh-CN"}, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if len(fakeProvider.requests) == 0 {
		t.Fatal("the provider was never called")
	}
	if !strings.Contains(fakeProvider.requests[0].System, "Simplified Chinese") {
		t.Fatalf("the system prompt does not carry the UI language:\n%s", fakeProvider.requests[0].System)
	}
}

func TestChatRejectsInvalidLanguage(t *testing.T) {
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
		[]provider.Response{textTurn("ok")}, nil)

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/messages",
		map[string]any{"content": "hi", "language": "fr"}, login.CSRFToken)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	var body map[string]string
	decodeJSON(t, resp, &body)
	if body["error"] != "invalid language" {
		t.Fatalf("error = %q, want the language rejection", body["error"])
	}
	if len(fakeProvider.requests) != 0 {
		t.Fatalf("provider calls = %d, want none before the rejection", len(fakeProvider.requests))
	}
}

func TestStopEmitsStoppedAndKeepsPartialText(t *testing.T) {
	bp := &blockingTextProvider{started: make(chan struct{})}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: bp, AssistantExecutor: &recordingExecutor{}})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "stop-partial")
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
	conversationID := created.Conversation.ID

	resp := startAssistantRun(t, ts, login, conversationID, "hello")
	stream := newSSEStream(t, resp)
	select {
	case <-bp.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider was never called")
	}
	stop := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/stop", nil, login.CSRFToken)
	_ = readBody(t, stop)
	if stop.StatusCode != http.StatusNoContent {
		t.Fatalf("stop status = %d, want 204", stop.StatusCode)
	}
	events := stream.collect(t)
	finished := eventsOfTypeIn(events, "run_finished")
	if len(finished) != 1 || finished[0].Reason != "stopped" {
		t.Fatalf("run_finished = %+v, want one stopped event", finished)
	}
	messages, err := ts.db.ListMessages(ctx, mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	found := false
	for _, message := range messages {
		if message.Role == "assistant" && strings.Contains(string(message.Content), "partial answer") {
			found = true
		}
	}
	if !found {
		t.Fatalf("partial answer was not persisted: %+v", messages)
	}
}

func TestRewindEndpoint(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t, nil, nil)
	ctx := context.Background()
	convID := mustUUID(t, conversationID)
	appendMsg := func(role, text string) *store.AssistantMessage {
		t.Helper()
		message, err := ts.db.AppendMessage(ctx, store.NewMessage{
			ConversationID: convID, Role: role,
			Content: json.RawMessage(`[{"type":"text","text":"` + text + `"}]`),
		})
		if err != nil {
			t.Fatalf("AppendMessage: %v", err)
		}
		return message
	}
	firstUser := appendMsg("user", "first")
	appendMsg("assistant", "first answer")
	secondUser := appendMsg("user", "second")
	secondAnswer := appendMsg("assistant", "second answer")

	rewind := func(messageID string) (int, string) {
		t.Helper()
		resp := ts.doJSON(t, http.MethodPost,
			"/api/v1/me/assistant/conversations/"+conversationID+"/rewind",
			map[string]any{"run_message_id": messageID}, login.CSRFToken)
		return resp.StatusCode, readBody(t, resp)
	}
	if status, _ := rewind(secondUser.ID.String()); status != http.StatusBadRequest {
		t.Fatalf("last run status = %d, want 400", status)
	}
	if status, _ := rewind(secondAnswer.ID.String()); status != http.StatusBadRequest {
		t.Fatalf("assistant message status = %d, want 400", status)
	}
	if status, body := rewind("not-a-uuid"); status != http.StatusBadRequest {
		t.Fatalf("bad id status = %d, body = %s", status, body)
	}
	if status, body := rewind(firstUser.ID.String()); status != http.StatusNoContent {
		t.Fatalf("rewind status = %d, body = %s", status, body)
	}
	messages, err := ts.db.ListMessages(ctx, convID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("messages after rewind = %+v, want 2", messages)
	}
}
