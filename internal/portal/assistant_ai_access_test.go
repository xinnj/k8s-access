package portal

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

const memberPassword = "member-password-123"

// createMember makes a local user, adds it to groupName when non-empty, and logs in.
// The login replaces the test client's cookies, so call it last.
func createMember(t *testing.T, ts *apiTestServer, email, groupName string) (*store.User, loginResponse) {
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
	if groupName != "" {
		group, err := ts.db.GetGroupByName(ctx, groupName)
		if err != nil {
			t.Fatalf("GetGroupByName(%s): %v", groupName, err)
		}
		if err := ts.db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
			t.Fatalf("AddGroupMember: %v", err)
		}
	}
	resp, login := ts.login(t, email, memberPassword)
	_ = resp.Body.Close()
	if login.CSRFToken == "" {
		t.Fatalf("member %s could not log in", email)
	}
	return user, login
}

func TestStatusAIAccessIsPerUser(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	loginAdmin(t, ts.testServer)
	enableAssistant(t, ts)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	group, err := ts.db.CreateGroup(ctx, "no-ai")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, admin.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}

	type statusBody struct {
		Configured bool `json:"configured"`
		AIAllowed  bool `json:"ai_allowed"`
		AIEnabled  bool `json:"ai_enabled"`
	}
	readStatus := func(csrf string) statusBody {
		resp := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/status", nil, csrf)
		var body statusBody
		decodeJSON(t, resp, &body)
		return body
	}

	// The admin bypasses the permission even though the group is off.
	if got := readStatus(""); !got.AIAllowed || !got.AIEnabled {
		t.Fatalf("admin status = %+v, want allowed and enabled", got)
	}

	// A member of the same group is not allowed while the switch is off.
	_, memberLogin := createMember(t, ts, "member-status@example.com", "no-ai")
	if got := readStatus(memberLogin.CSRFToken); got.AIAllowed || got.AIEnabled || !got.Configured {
		t.Fatalf("member status = %+v, want not allowed, not enabled, configured", got)
	}

	// Turning the switch on allows the member.
	if _, err := ts.db.SetGroupAIAccess(ctx, group.ID, true); err != nil {
		t.Fatalf("SetGroupAIAccess: %v", err)
	}
	if got := readStatus(memberLogin.CSRFToken); !got.AIAllowed || !got.AIEnabled {
		t.Fatalf("member status after grant = %+v", got)
	}

	// A provider row that is switched off is still "configured".
	settings, err := ts.db.GetLLMSettings(ctx)
	if err != nil {
		t.Fatalf("GetLLMSettings: %v", err)
	}
	settings.Enabled = false
	if err := ts.db.SaveLLMSettings(ctx, *settings); err != nil {
		t.Fatalf("SaveLLMSettings: %v", err)
	}
	if got := readStatus(memberLogin.CSRFToken); !got.Configured || got.AIEnabled || !got.AIAllowed {
		t.Fatalf("status with the provider off = %+v", got)
	}
}

func TestChatRequiresGroupAIAccess(t *testing.T) {
	fakeProvider := &scriptedProvider{responses: []provider.Response{textTurn("should not run")}}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: fakeProvider})
	loginAdmin(t, ts.testServer)
	enableAssistant(t, ts)
	ctx := context.Background()
	admin, _ := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	cluster := seedAssistantCluster(t, ts, admin.ID, "chat-access")
	member, login := createMember(t, ts, "member-chat@example.com", "chat-access-team")
	conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: member.ID, ClusterID: cluster.ID, Title: "member chat",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversation.ID.String()+"/messages",
		map[string]any{"content": "hello"}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "AI is not enabled for your groups") {
		t.Fatalf("body = %s", body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}

func TestTypedCommandRunsWithoutGroupAIAccess(t *testing.T) {
	ts, _, _, executor, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	enableAssistant(t, ts)
	_, login := createMember(t, ts, "member-typed@example.com", "typed-console-team")
	before := executor.count()
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages",
		map[string]any{"cluster_id": cluster.ID.String(), "content": "kubectl get ns"},
		login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("typed status = %d, want 200; body = %s", resp.StatusCode, body)
	}
	if executor.count() != before+1 {
		t.Fatalf("executor calls = %d, want %d", executor.count(), before+1)
	}
}

func TestCreateConversationAllowedWithoutAIAccess(t *testing.T) {
	// No provider row: AI is off deployment-wide. The console is still configured, so a
	// member must be able to create the conversation a typed command needs (D50).
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, _ := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	cluster := seedAssistantCluster(t, ts, admin.ID, "create-access")
	_, login := createMember(t, ts, "member-create@example.com", "create-access-team")

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations",
		map[string]any{"cluster_id": cluster.ID.String()}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body = %s", resp.StatusCode, body)
	}
}

func TestAnalyzeRequiresGroupAIAccess(t *testing.T) {
	fakeProvider := &scriptedProvider{responses: []provider.Response{textTurn("should not run")}}
	ts := newAPITestServerWithDeps(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	}, Dependencies{AssistantProvider: fakeProvider})
	loginAdmin(t, ts.testServer)
	enableAssistant(t, ts)
	ctx := context.Background()
	admin, _ := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	cluster := seedAssistantCluster(t, ts, admin.ID, "analyze-access")
	member, login := createMember(t, ts, "member-analyze@example.com", "analyze-access-team")
	conversation, _ := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: member.ID, ClusterID: cluster.ID, Title: "member analyze",
	})
	run, err := ts.db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: conversation.ID, Command: "kubectl get pods",
		Classification: "read_only", Mode: "display", Initiator: "user", Status: "finished",
	})
	if err != nil {
		t.Fatalf("CreateToolRun: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost, fmt.Sprintf(
		"/api/v1/me/assistant/conversations/%s/tool-runs/%s/analyze",
		conversation.ID, run.ID), nil, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("analyze status = %d, want 403; body = %s", resp.StatusCode, body)
	}
	if fakeProvider.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fakeProvider.calls)
	}
}
