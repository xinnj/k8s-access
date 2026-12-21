package portal

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

// setupTypedConsole builds a server whose LLM is disabled but whose console works.
func setupTypedConsole(t *testing.T, results []assistant.ExecResult) (*apiTestServer, loginResponse, *scriptedProvider, *recordingExecutor, *store.Cluster) {
	t.Helper()
	fakeProvider := &scriptedProvider{responses: []provider.Response{textTurn("SHOULD NOT BE CALLED")}}
	fakeExecutor := &recordingExecutor{results: results}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: fakeProvider, AssistantExecutor: fakeExecutor})
	login := loginAdmin(t, ts.testServer)
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "typed-console")
	// Deliberately no enableAssistant call: no llm_settings row exists.
	return ts, login, fakeProvider, fakeExecutor, cluster
}

// setupAssistantRunWithoutLLM creates a conversation directly in the store, so the test
// does not depend on the create endpoint's console check.
func setupAssistantRunWithoutLLM(t *testing.T) (*apiTestServer, loginResponse, string) {
	t.Helper()
	fakeProvider := &scriptedProvider{responses: []provider.Response{textTurn("unused")}}
	fakeExecutor := &recordingExecutor{}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: fakeProvider, AssistantExecutor: fakeExecutor})
	login := loginAdmin(t, ts.testServer)
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "chat-without-llm")
	conversation, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "existing chat",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	return ts, login, conversation.ID.String()
}

func TestChatMessageWithAIDisabledExplainsWhy(t *testing.T) {
	ts, login, conversationID := setupAssistantRunWithoutLLM(t)
	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/messages",
		map[string]any{"content": "why is it crashing?"}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "AI is disabled") {
		t.Fatalf("body = %s", body)
	}
}

func TestChatMessageWithoutConsoleExplainsWhy(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = ""
		cfg.AssistantExecutorSocket = ""
	})
	login := loginAdmin(t, ts.testServer)
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "no-console")
	conversation, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "existing chat",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversation.ID.String()+"/messages",
		map[string]any{"content": "hello"}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "console is not configured") {
		t.Fatalf("body = %s", body)
	}
}

func TestTypedMutationApprovedRunsTheCommand(t *testing.T) {
	ts, login, fakeProvider, fakeExecutor, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: 0}})
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}

	// Start the command in the background: the SSE stream stays open while it waits.
	done := make(chan string, 1)
	go func() {
		resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
			"cluster_id": cluster.ID.String(), "content": "kubectl delete pod api-7f9 -n default",
		}, login.CSRFToken)
		if resp.StatusCode != http.StatusOK {
			done <- "bad status"
			return
		}
		done <- readBody(t, resp)
	}()

	// Find the pending confirmation row, then approve it.
	var runID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
		if err == nil && len(list) == 1 {
			runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
			if err == nil && len(runs) == 1 && runs[0].Status == "awaiting_confirmation" {
				runID = runs[0].ID.String()
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runID == "" {
		t.Fatal("no pending confirmation row appeared")
	}
	list, _ := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
	decision := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+list[0].ID.String()+"/tool-runs/"+runID+"/decision",
		map[string]any{"decision": "approve"}, login.CSRFToken)
	_ = readBody(t, decision)
	if decision.StatusCode != http.StatusNoContent {
		t.Fatalf("decision status = %d, want 204", decision.StatusCode)
	}
	select {
	case stream := <-done:
		if !strings.Contains(stream, "command_started") {
			t.Fatalf("approved command did not start:\n%s", stream)
		}
		// The confirmer already emits command_started on approval; the caller must not
		// emit a second one or the UI renders the card twice.
		if got := strings.Count(stream, "command_started"); got != 1 {
			t.Fatalf("command_started emitted %d times, want 1:\n%s", got, stream)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not finish after approval")
	}
	if fakeExecutor.count() != 1 {
		t.Fatalf("executor calls = %d, want 1", fakeExecutor.count())
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}

func TestTypedMutationDeniedDoesNotStart(t *testing.T) {
	ts, login, _, fakeExecutor, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: 0}})
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}

	done := make(chan string, 1)
	go func() {
		resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
			"cluster_id": cluster.ID.String(), "content": "kubectl delete pod api-7f9 -n default",
		}, login.CSRFToken)
		done <- readBody(t, resp)
	}()

	var runID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
		if err == nil && len(list) == 1 {
			runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
			if err == nil && len(runs) == 1 && runs[0].Status == "awaiting_confirmation" {
				runID = runs[0].ID.String()
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runID == "" {
		t.Fatal("no pending confirmation row appeared")
	}
	list, _ := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
	decision := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+list[0].ID.String()+"/tool-runs/"+runID+"/decision",
		map[string]any{"decision": "deny"}, login.CSRFToken)
	_ = readBody(t, decision)
	if decision.StatusCode != http.StatusNoContent {
		t.Fatalf("decision status = %d, want 204", decision.StatusCode)
	}
	select {
	case stream := <-done:
		// A denied command must never be announced as starting: the UI keys "running"
		// off command_started, so a spurious one leaves a dead card spinning.
		if strings.Contains(stream, "command_started") {
			t.Fatalf("denied command emitted command_started:\n%s", stream)
		}
		if !strings.Contains(stream, "command_denied") {
			t.Fatalf("stream missing command_denied:\n%s", stream)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not finish after denial")
	}
	if fakeExecutor.count() != 0 {
		t.Fatalf("executor calls = %d, want 0", fakeExecutor.count())
	}
	runs, _ := ts.db.ListToolRuns(context.Background(), mustUUID(t, list[0].ID.String()))
	if len(runs) != 1 || runs[0].Status != "denied" {
		t.Fatalf("runs = %+v, want one denied row", runs)
	}
	// The canceled command never ran, so its transcript line goes too: the user is
	// refining the command in the composer, and a leftover "you typed this" message
	// would read as if it had been sent.
	messages, err := ts.db.ListMessages(context.Background(), list[0].ID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 0 {
		t.Fatalf("messages after denial = %d, want 0", len(messages))
	}
}

func TestTypedCommandHonorsConversationID(t *testing.T) {
	// A user who passes a conversation_id for cluster A must not be able to run a
	// command there by naming cluster B: the conversation is the authority, not the
	// (ignored) cluster_id.
	ts, login, _, fakeExecutor, clusterA := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: 0}})
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	conversation, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
		UserID: admin.ID, ClusterID: clusterA.ID, Title: "typed on A",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	// cluster A exists but the user has no grant: seed one, then revoke it, so the
	// checkConsoleClusterAccess path would say 403 if it were consulted. The
	// conversation path must bypass it because the conversation already proves access.
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"conversation_id": conversation.ID.String(),
		"cluster_id":      uuid.NewString(), // a cluster the user certainly cannot reach
		"content":         "kubectl get ns",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if fakeExecutor.count() != 1 {
		t.Fatalf("executor calls = %d, want 1", fakeExecutor.count())
	}
	if len(fakeExecutor.requests[0].Argv) == 0 || fakeExecutor.requests[0].Argv[0] != "kubectl" {
		t.Fatalf("argv = %v", fakeExecutor.requests[0].Argv)
	}
}

func TestTypedCommandRejectsAnotherUsersConversation(t *testing.T) {
	ts, _, _, fakeExecutor, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	conversation, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "admin chat",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	hash, err := ts.server.hasher.Hash("outsider-password-123")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	outsider, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email: "outsider2@example.com", PasswordHash: &hash,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := ts.db.SetUserPasswordHash(context.Background(), outsider.ID, &hash, false); err != nil {
		t.Fatalf("SetUserPasswordHash: %v", err)
	}
	loginResp, login := ts.login(t, "outsider2@example.com", "outsider-password-123")
	_ = loginResp.Body.Close()
	if login.CSRFToken == "" {
		t.Fatal("outsider login failed")
	}
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"conversation_id": conversation.ID.String(), "content": "kubectl get ns",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", resp.StatusCode, body)
	}
	if fakeExecutor.count() != 0 {
		t.Fatalf("executor calls = %d, want 0", fakeExecutor.count())
	}
}

func TestTypedCommandReleasesTheRunSlot(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: 0}, {ExitCode: 0}})
	body := func() map[string]any {
		return map[string]any{"cluster_id": cluster.ID.String(), "content": "kubectl get ns"}
	}
	first := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", body(), login.CSRFToken)
	_ = readBody(t, first)
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d", first.StatusCode)
	}
	// If the slot leaked, this second run would fail with 409 "still working".
	second := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", body(), login.CSRFToken)
	secondBody := readBody(t, second)
	if second.StatusCode != http.StatusOK {
		t.Fatalf("second status = %d, body = %s (run slot leaked)", second.StatusCode, secondBody)
	}
}

func TestTypedCommandWithoutConsoleIsRefused(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = ""
		cfg.AssistantExecutorSocket = ""
	})
	login := loginAdmin(t, ts.testServer)
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "no-console-typed")
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": "kubectl get ns",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", resp.StatusCode, body)
	}
}

func TestTypedCommandMakesNoProviderCall(t *testing.T) {
	ts, login, fakeProvider, fakeExecutor, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: 0}})
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(),
		"content":    "kubectl get pods -n default",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
	if fakeExecutor.count() != 1 {
		t.Fatalf("executor calls = %d, want 1", fakeExecutor.count())
	}
	want := "kubectl get pods -n default"
	if got := strings.Join(fakeExecutor.requests[0].Argv, " "); got != want {
		t.Fatalf("argv = %q, want %q", got, want)
	}
	// The live card is built from this event before the stored row exists, so it must
	// name the classification and the initiator.
	if !strings.Contains(body, `"classification":"read_only"`) {
		t.Fatalf("command_started missing classification:\n%s", body)
	}
	if !strings.Contains(body, `"initiator":"user"`) {
		t.Fatalf("command_started missing initiator:\n%s", body)
	}
	// Event.Data used to be []byte, which encoding/json base64-encodes on the wire. The
	// live card appends the chunk text, so it must arrive as plain text.
	if !strings.Contains(body, `"data":"NAME READY"`) {
		t.Fatalf("output_chunk data is not plain text:\n%s", body)
	}
}

func TestTypedStopInterruptsAPendingRun(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}

	done := make(chan string, 1)
	go func() {
		resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
			"cluster_id": cluster.ID.String(), "content": "kubectl delete pod api-7f9 -n default",
		}, login.CSRFToken)
		done <- readBody(t, resp)
	}()

	var conversationID, runID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
		if err == nil && len(list) == 1 {
			runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
			if err == nil && len(runs) == 1 && runs[0].Status == "awaiting_confirmation" {
				conversationID = list[0].ID.String()
				runID = runs[0].ID.String()
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if conversationID == "" {
		t.Fatal("no pending confirmation row appeared")
	}

	stop := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/stop", nil, login.CSRFToken)
	_ = readBody(t, stop)
	if stop.StatusCode != http.StatusNoContent {
		// Release the waiting confirmation so the stream and the server can shut down,
		// then report the failure.
		ts.doJSON(t, http.MethodPost,
			"/api/v1/me/assistant/conversations/"+conversationID+"/tool-runs/"+runID+"/decision",
			map[string]any{"decision": "deny"}, login.CSRFToken)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		t.Fatalf("stop status = %d, want 204", stop.StatusCode)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end after stop")
	}
	runs, _ := ts.db.ListToolRuns(context.Background(), mustUUID(t, conversationID))
	if len(runs) != 1 || runs[0].Status != "interrupted" {
		t.Fatalf("runs = %+v, want one interrupted row", runs)
	}
}

func TestTypedRetryResetsLiveOutput(t *testing.T) {
	ts, login, _, fakeExecutor, cluster := setupTypedConsole(t, []assistant.ExecResult{
		{ExitCode: 1, StderrTail: "Error from server (Unauthorized): token expired"},
		{ExitCode: 0},
	})
	fakeExecutor.stderrPerCall = []string{"Error from server (Unauthorized): token expired"}
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": "kubectl get pods -n default",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if !strings.Contains(body, `"type":"output_reset"`) {
		t.Fatalf("retry did not reset the streamed output:\n%s", body)
	}
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("conversations = %v, err = %v", list, err)
	}
	runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %v, err = %v", runs, err)
	}
	// The failed attempt's bytes never reach the stored card.
	if got := strings.Count(runs[0].Output, "NAME READY"); got != 1 {
		t.Fatalf("stored output = %q, want exactly the retry's copy", runs[0].Output)
	}
}

func TestTypedCommandRejectedDoesNotFallThrough(t *testing.T) {
	ts, login, fakeProvider, fakeExecutor, cluster := setupTypedConsole(t, nil)
	for _, content := range []string{
		"kubectl",
		"kubectl get pods; curl evil",
		"helm exec sh",
	} {
		resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
			"cluster_id": cluster.ID.String(), "content": content,
		}, login.CSRFToken)
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%q status = %d, want 400; body = %s", content, resp.StatusCode, body)
		}
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
	if fakeExecutor.count() != 0 {
		t.Fatalf("executor calls = %d, want 0", fakeExecutor.count())
	}
}

func TestTypedCommandRunsWithAIDisabled(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	status := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/status", nil, "")
	var statusBody struct {
		ConsoleAvailable bool `json:"console_available"`
		AIEnabled        bool `json:"ai_enabled"`
	}
	decodeJSON(t, status, &statusBody)
	if !statusBody.ConsoleAvailable || statusBody.AIEnabled {
		t.Fatalf("precondition: console=%v ai=%v", statusBody.ConsoleAvailable, statusBody.AIEnabled)
	}
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": "kubectl get ns",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
}

func TestTypedMutationWaitsForDecision(t *testing.T) {
	ts, login, _, fakeExecutor, cluster := setupTypedConsole(t, nil)
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": "kubectl delete pod api-7f9 -n default",
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	stream := newSSEStream(t, resp)
	confirmation, seen := stream.waitFor(t, "confirmation_required", 5*time.Second)
	for _, event := range seen {
		if event.Type == "command_started" {
			t.Fatalf("mutation ran without a decision: %+v", seen)
		}
	}
	if fakeExecutor.count() != 0 {
		t.Fatalf("executor calls = %d, want 0", fakeExecutor.count())
	}
	// No timeout ends the pending confirmation, so Stop is what releases the stream.
	stop := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+confirmation.ConversationID+"/stop", nil, login.CSRFToken)
	_ = readBody(t, stop)
	if stop.StatusCode != http.StatusNoContent {
		t.Fatalf("stop status = %d, want 204", stop.StatusCode)
	}
	events := stream.collect(t)
	for _, event := range events {
		if event.Type == "command_started" {
			t.Fatalf("mutation ran after stop: %+v", events)
		}
	}
}

func TestTypedCommandCreatesOneConversation(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: 0}, {ExitCode: 0}})
	body := func() map[string]any {
		return map[string]any{"cluster_id": cluster.ID.String(), "content": "kubectl get ns"}
	}
	first := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", body(), login.CSRFToken)
	firstBody := readBody(t, first)
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", first.StatusCode, firstBody)
	}
	second := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", body(), login.CSRFToken)
	secondBody := readBody(t, second)
	if second.StatusCode != http.StatusOK {
		t.Fatalf("second status = %d, body = %s", second.StatusCode, secondBody)
	}
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
	if err != nil {
		t.Fatalf("ListConversationsForUser: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("conversations = %d, want 1", len(list))
	}
}

func TestTypedCommandAutoCreateRequiresAccess(t *testing.T) {
	ts, _, fakeProvider, fakeExecutor, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	hash, err := ts.server.hasher.Hash("outsider-password-123")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	outsider, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email: "outsider@example.com", PasswordHash: &hash,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := ts.db.SetUserPasswordHash(context.Background(), outsider.ID, &hash, false); err != nil {
		t.Fatalf("SetUserPasswordHash: %v", err)
	}
	loginResp, login := ts.login(t, "outsider@example.com", "outsider-password-123")
	_ = loginResp.Body.Close()
	if login.CSRFToken == "" {
		t.Fatal("outsider login failed")
	}

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": "kubectl get ns",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", resp.StatusCode, body)
	}
	if fakeProvider.calls != 0 || fakeExecutor.count() != 0 {
		t.Fatal("no command or provider call may run for an outsider")
	}
	list, err := ts.db.ListConversationsForUser(context.Background(), outsider.ID, &cluster.ID)
	if err != nil {
		t.Fatalf("ListConversationsForUser: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("conversations = %d, want 0", len(list))
	}
}

func TestTypedCommandStoredAsUserDisplay(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": "kubectl get ns",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("conversations = %+v, err = %v", list, err)
	}
	runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
	if err != nil {
		t.Fatalf("ListToolRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("tool runs = %d, want 1", len(runs))
	}
	if runs[0].Initiator != "user" {
		t.Fatalf("initiator = %q, want user", runs[0].Initiator)
	}
	if runs[0].Mode != "display" {
		t.Fatalf("mode = %q, want display", runs[0].Mode)
	}
}

func TestTypedCommandOutputStaysOutOfModelContext(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: 0}})
	// The recording executor emits "NAME READY" as stdout for a kubectl argv.
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": "kubectl get pods",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("typed status = %d, body = %s", resp.StatusCode, body)
	}
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("conversations = %+v, err = %v", list, err)
	}
	enableAssistant(t, ts)
	chat := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+list[0].ID.String()+"/messages",
		map[string]any{"content": "what did the last command show?"}, login.CSRFToken)
	chatBody := readBody(t, chat)
	if chat.StatusCode != http.StatusOK {
		t.Fatalf("chat status = %d, body = %s", chat.StatusCode, chatBody)
	}
	if fakeProvider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", fakeProvider.calls)
	}
	for _, message := range fakeProvider.requests[0].Messages {
		for _, block := range message.Content {
			if strings.Contains(block.Text, "NAME READY") {
				t.Fatalf("display output reached the model: %q", block.Text)
			}
		}
	}
}

func TestTypedIdleFollowRecordsTheIdleReason(t *testing.T) {
	// A follow that goes quiet is stopped by the five-minute idle limit. That is not a
	// failure: the card must be able to say "stopped after 5 minutes without output".
	ts, login, _, _, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: -1, Reason: "idle"}})
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": "kubectl logs -f deploy/web",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `"reason":"idle"`) {
		t.Fatalf("command_finished does not carry the idle reason:\n%s", body)
	}
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("conversations = %d, err = %v", len(list), err)
	}
	runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("tool runs = %d, err = %v", len(runs), err)
	}
	if runs[0].FinishReason != "idle" {
		t.Fatalf("stored finish reason = %q, want idle", runs[0].FinishReason)
	}
}

func TestTypedFollowSurvivesTheViewerDisconnect(t *testing.T) {
	// A display follow is a watch: a sleeping tab or a network blip must not kill it.
	// Only Stop ends it early; the follow and idle limits still bound it.
	ts, login, _, fakeExecutor, cluster := setupTypedConsole(t,
		[]assistant.ExecResult{{ExitCode: -1, Reason: "cancelled"}})
	fakeExecutor.block = true
	fakeExecutor.cancelled = make(chan struct{})
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		ts.baseURL+"/api/v1/me/assistant/console/messages",
		strings.NewReader(`{"cluster_id":"`+cluster.ID.String()+`","content":"kubectl logs -f deploy/web"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(csrfHeaderName, login.CSRFToken)
	done := make(chan error, 1)
	go func() {
		_, err := ts.client.Do(request)
		done <- err
	}()

	var conversationID uuid.UUID
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID)
		if err == nil && len(list) == 1 {
			runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
			if err == nil && len(runs) == 1 && runs[0].Status == "running" {
				conversationID = list[0].ID
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if conversationID == uuid.Nil {
		cancel()
		t.Fatal("the follow never started")
	}

	// The viewer goes away.
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the request did not return after the disconnect")
	}

	time.Sleep(200 * time.Millisecond)
	runs, err := ts.db.ListToolRuns(context.Background(), conversationID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("tool runs = %d, err = %v", len(runs), err)
	}
	if runs[0].Status != "running" {
		t.Fatalf("run status after the disconnect = %q, want still running", runs[0].Status)
	}

	// Stop is the only way to end it, and it must still find the detached run.
	stopResp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID.String()+"/stop", nil, login.CSRFToken)
	_ = readBody(t, stopResp)
	if stopResp.StatusCode != http.StatusNoContent {
		t.Fatalf("stop status = %d, want 204", stopResp.StatusCode)
	}
	select {
	case <-fakeExecutor.cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not cancel the detached follow")
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runs, err = ts.db.ListToolRuns(context.Background(), conversationID)
		if err == nil && len(runs) == 1 && runs[0].Status == "interrupted" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("run status after Stop = %q, want interrupted", runs[0].Status)
}
