package portal

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

// A run that reaches the turn cap ends with an assistant notice naming the budget
// instead of stopping silently. The cap comes from the portal config and the model is
// told the same budget in its system prompt.
func TestChatTurnLimitNoticeAndPromptBudget(t *testing.T) {
	fakeProvider := &scriptedProvider{responses: []provider.Response{
		toolTurn("kubectl get pods"),
		toolTurn("kubectl get namespaces"),
	}}
	fakeExecutor := &recordingExecutor{results: []assistant.ExecResult{{ExitCode: 0}, {ExitCode: 0}}}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
		cfg.AssistantMaxTurns = 2
	}, Dependencies{AssistantProvider: fakeProvider, AssistantExecutor: fakeExecutor})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "turn-budget")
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

	resp := startAssistantRun(t, ts, login, created.Conversation.ID, "check the cluster")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, "2 tool turns") {
		t.Fatalf("SSE body missing the turn-limit notice: %s", body)
	}
	if len(fakeProvider.requests) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(fakeProvider.requests))
	}
	if !strings.Contains(fakeProvider.requests[0].System, "at most 2 tool turns") {
		t.Fatalf("system prompt does not state the turn budget:\n%s", fakeProvider.requests[0].System)
	}
	messages, err := ts.db.ListMessages(ctx, mustUUID(t, created.Conversation.ID))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	last := messages[len(messages)-1]
	if last.Role != "assistant" || !strings.Contains(string(last.Content), "2 tool turns") {
		t.Fatalf("last stored message = %s %s, want the turn-limit notice", last.Role, last.Content)
	}
}
