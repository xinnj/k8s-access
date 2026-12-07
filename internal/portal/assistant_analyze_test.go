package portal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

// runTypedCommand posts one typed command and returns the tool run it stored.
func runTypedCommand(t *testing.T, ts *apiTestServer, login loginResponse, cluster *store.Cluster, content string) *store.ToolRun {
	t.Helper()
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(), "content": content,
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("typed command status = %d, body = %s", resp.StatusCode, body)
	}
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	list, err := ts.db.ListConversationsForUser(context.Background(), admin.ID, &cluster.ID, false)
	if err != nil || len(list) == 0 {
		t.Fatalf("conversations = %+v, err = %v", list, err)
	}
	runs, err := ts.db.ListToolRuns(context.Background(), list[0].ID)
	if err != nil || len(runs) == 0 {
		t.Fatalf("tool runs = %+v, err = %v", runs, err)
	}
	return &runs[len(runs)-1]
}

// messageTextOf flattens every block of a provider request into one string.
func messageTextOf(req provider.Request) string {
	var builder strings.Builder
	for _, message := range req.Messages {
		for _, block := range message.Content {
			builder.WriteString(block.Text)
			builder.WriteString("\n")
		}
	}
	return builder.String()
}

func analyzeURL(run *store.ToolRun) string {
	return "/api/v1/me/assistant/conversations/" + run.ConversationID.String() +
		"/tool-runs/" + run.ID.String() + "/analyze"
}

func TestAnalyzeTypedRunStartsAChatTurn(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)

	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), nil, login.CSRFToken)
	stream := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, stream)
	}
	if fakeProvider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", fakeProvider.calls)
	}
	joined := messageTextOf(fakeProvider.requests[0])
	if !strings.Contains(joined, "kubectl get pods") {
		t.Fatalf("prompt missing the command: %q", joined)
	}
	if !strings.Contains(joined, "NAME READY") {
		t.Fatalf("prompt missing the output: %q", joined)
	}
}

func TestAnalyzeDoesNotChangeTheStoredRun(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	if run.Mode != "display" {
		t.Fatalf("precondition: mode = %q", run.Mode)
	}
	enableAssistant(t, ts)
	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), nil, login.CSRFToken)
	_ = readBody(t, resp)

	after, err := ts.db.GetToolRunForUser(context.Background(), run.ID,
		mustUserID(t, ts))
	if err != nil {
		t.Fatalf("GetToolRunForUser: %v", err)
	}
	if after.Mode != "display" {
		t.Fatalf("mode changed to %q; D39 forbids it", after.Mode)
	}
}

func TestAnalyzeRefusesSensitiveRun(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)
	sensitive := true
	if err := ts.db.UpdateToolRun(context.Background(), run.ID, store.ToolRunUpdate{Sensitive: &sensitive}); err != nil {
		t.Fatalf("UpdateToolRun: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), nil, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", resp.StatusCode, body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}

func TestAnalyzeRefusesAnotherUsersRun(t *testing.T) {
	ts, _, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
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
	run, err := ts.db.CreateToolRun(context.Background(), store.NewToolRun{
		ConversationID: conversation.ID, Command: "kubectl get pods",
		Classification: "read_only", Mode: "display", Initiator: "user", Status: "finished",
	})
	if err != nil {
		t.Fatalf("CreateToolRun: %v", err)
	}
	enableAssistant(t, ts)

	hash, err := ts.server.hasher.Hash("outsider-password-123")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	outsider, err := ts.db.CreateUser(context.Background(), store.CreateUserParams{
		Email: "outsider-analyze@example.com", PasswordHash: &hash,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := ts.db.SetUserPasswordHash(context.Background(), outsider.ID, &hash, false); err != nil {
		t.Fatalf("SetUserPasswordHash: %v", err)
	}
	loginResp, outsiderLogin := ts.login(t, "outsider-analyze@example.com", "outsider-password-123")
	_ = loginResp.Body.Close()

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversation.ID.String()+
			"/tool-runs/"+run.ID.String()+"/analyze", nil, outsiderLogin.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", resp.StatusCode, body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}

func TestAnalyzeRefusesWhenAIDisabled(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	// Deliberately no enableAssistant.

	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), nil, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "AI is disabled") {
		t.Fatalf("body = %s", body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}

func TestAnalyzeCapsTheExcerpt(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	large := strings.Repeat("a", 1<<20)
	if err := ts.db.UpdateToolRun(context.Background(), run.ID, store.ToolRunUpdate{Output: &large}); err != nil {
		t.Fatalf("UpdateToolRun: %v", err)
	}
	enableAssistant(t, ts)

	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), nil, login.CSRFToken)
	_ = readBody(t, resp)
	if fakeProvider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", fakeProvider.calls)
	}
	joined := messageTextOf(fakeProvider.requests[0])
	if len(joined) > 100*1024 {
		t.Fatalf("prompt is %d bytes; the excerpt is not capped", len(joined))
	}
	if !strings.Contains(joined, "truncated") {
		t.Fatalf("prompt has no truncation marker: %q", joined[:200])
	}
}

func TestAnalyzeSharesTheChatRateLimit(t *testing.T) {
	// Analyze is a cost-bearing provider call, so it consumes the same per-minute budget
	// as chat and prediction. Without this the button is an unmetered way to spend tokens.
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)
	userID := mustUserID(t, ts)
	for i := 0; i < assistantMessagesPerMinute; i++ {
		if !ts.server.messageLimiter.Allow(userID.String()) {
			t.Fatalf("attempt %d rejected before the limit", i+1)
		}
	}

	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), nil, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body = %s", resp.StatusCode, body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}

func TestAnalyzeUsesTheQuestion(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)

	// A multi-line question must survive: Shift+Enter and Alt+Enter build it in the UI.
	question := "why is the pod restarting?\nshow me the events"
	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run),
		map[string]string{"question": question}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	joined := messageTextOf(fakeProvider.requests[0])
	if !strings.Contains(joined, "My question: "+question) {
		t.Fatalf("prompt missing the question: %q", joined)
	}
}

func TestAnalyzeDefaultsTheQuestion(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)

	// No body at all: an old client must still work.
	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run), nil, login.CSRFToken)
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-body status = %d", resp.StatusCode)
	}
	if !strings.Contains(messageTextOf(fakeProvider.requests[0]), "What does the output tell you?") {
		t.Fatalf("first prompt has no default question")
	}

	// A blank question is the same as none.
	resp = ts.doJSON(t, http.MethodPost, analyzeURL(run),
		map[string]string{"question": "   "}, login.CSRFToken)
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("blank status = %d", resp.StatusCode)
	}
	if !strings.Contains(messageTextOf(fakeProvider.requests[1]), "What does the output tell you?") {
		t.Fatalf("second prompt has no default question")
	}
}

func TestAnalyzeRejectsAnOverlongQuestion(t *testing.T) {
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)

	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run),
		map[string]string{"question": strings.Repeat("a", 2001)}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", resp.StatusCode, body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}

func TestAnalyzeStoresTheQuestionAsDisplayText(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)

	question := "why is it crashing?\nshow me the events"
	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run),
		map[string]string{"question": question}, login.CSRFToken)
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	messages, err := ts.db.ListMessages(context.Background(), run.ConversationID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	var found map[string]string
	for _, message := range messages {
		if message.Role != "user" {
			continue
		}
		var blocks []map[string]string
		if err := json.Unmarshal(message.Content, &blocks); err != nil || len(blocks) == 0 {
			continue
		}
		if strings.Contains(blocks[0]["text"], "I ran this command") {
			found = blocks[0]
		}
	}
	if found == nil {
		t.Fatal("analysis user turn not found")
	}
	if found["display_text"] != question {
		t.Fatalf("display_text = %q", found["display_text"])
	}
	if !strings.Contains(found["text"], "My question: "+question) {
		t.Fatalf("text = %q", found["text"])
	}
}

func TestAnalyzeQuestionNormalization(t *testing.T) {
	got, err := analyzeQuestion("  kubectl logs why?  ")
	if err != nil || got != "kubectl logs why?" {
		t.Fatalf("trim = %q, err = %v", got, err)
	}
	got, err = analyzeQuestion("   ")
	if err != nil || got != analyzeDefaultQuestion {
		t.Fatalf("blank = %q, err = %v", got, err)
	}
	// The cap counts runes, not bytes: 2,000 multi-byte runes are allowed.
	allowed := strings.Repeat("汉", analyzeQuestionMaxRunes)
	got, err = analyzeQuestion(allowed)
	if err != nil || got != allowed {
		t.Fatalf("2,000 runes rejected: err = %v", err)
	}
	if _, err := analyzeQuestion(strings.Repeat("汉", analyzeQuestionMaxRunes+1)); !errors.Is(err, errQuestionTooLong) {
		t.Fatalf("2,001 runes err = %v, want errQuestionTooLong", err)
	}
}

func TestAnalyzeRefusesAnotherConversation(t *testing.T) {
	// The same user, a run from one conversation, the URL naming another: the run must not
	// cross conversations even when ownership checks pass.
	ts, login, fakeProvider, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)
	other, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
		UserID: mustUserID(t, ts), ClusterID: cluster.ID, Title: "other conversation",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+other.ID.String()+
			"/tool-runs/"+run.ID.String()+"/analyze", nil, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", resp.StatusCode, body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}

func TestAnalysisHistoryKeepsTheFullPrompt(t *testing.T) {
	// The stored block carries display_text for the UI. The history builder must drop it
	// and hand the model the full prompt, including on later turns.
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	run := runTypedCommand(t, ts, login, cluster, "kubectl get pods")
	enableAssistant(t, ts)
	question := "why is it crashing?"
	resp := ts.doJSON(t, http.MethodPost, analyzeURL(run),
		map[string]string{"question": question}, login.CSRFToken)
	_ = readBody(t, resp)

	messages, err := ts.server.conversationMessages(context.Background(), run.ConversationID)
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	history := string(encoded)
	if !strings.Contains(history, "I ran this command in the cluster console") {
		t.Fatalf("history lost the full prompt: %q", history)
	}
	if !strings.Contains(history, "My question: "+question) {
		t.Fatalf("history lost the question: %q", history)
	}
	if strings.Contains(history, "display_text") {
		t.Fatalf("display_text leaked into the provider history: %q", history)
	}
}

func mustUserID(t *testing.T, ts *apiTestServer) uuid.UUID {
	t.Helper()
	admin, err := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	return admin.ID
}
