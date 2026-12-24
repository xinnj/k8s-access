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

// grantExecuteToUser adds an execute grant on clusterID to the user's existing group,
// which already holds the read grant from seedAssistantCluster.
func grantExecuteToUser(t *testing.T, ts *apiTestServer, userID uuid.UUID, clusterID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	groups, err := ts.db.ListUserGroups(ctx, userID)
	if err != nil {
		t.Fatalf("ListUserGroups: %v", err)
	}
	if len(groups) == 0 {
		t.Fatalf("user %s has no groups", userID)
	}
	group, err := ts.db.GetGroupByName(ctx, groups[0])
	if err != nil {
		t.Fatalf("GetGroupByName: %v", err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: clusterID, Profile: store.ProfileExecute,
		Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy execute: %v", err)
	}
}

// A user with only the read grant cannot exec through the AI: the agent rejects the
// command and the executor is never called.
func TestChatExecRejectedWithoutExecuteGrant(t *testing.T) {
	ts, login, _, fakeExecutor, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl exec -n default demo-0 -- id"), textTurn("Not allowed.")},
		[]assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "exec id in the pod")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, "command is not allowed") {
		t.Fatalf("SSE body missing rejection: %s", body)
	}
	if fakeExecutor.count() != 0 {
		t.Fatalf("executor calls = %d, want 0", fakeExecutor.count())
	}
}

// A user with an execute grant may exec through the AI, as a mutation that waits for the
// user's approval before running.
func TestChatExecWithExecuteGrantWaitsForApproval(t *testing.T) {
	ts, login, _, fakeExecutor, conversationID := setupAssistantRun(t,
		[]provider.Response{toolTurn("kubectl exec -n default demo-0 -- id"), textTurn("Done.")},
		[]assistant.ExecResult{{ExitCode: 0}})
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	conversation, err := ts.db.GetConversationForUser(ctx, mustUUID(t, conversationID), admin.ID)
	if err != nil {
		t.Fatalf("GetConversationForUser: %v", err)
	}
	grantExecuteToUser(t, ts, admin.ID, conversation.ClusterID)

	requestDone := make(chan *http.Response, 1)
	go func() {
		requestDone <- startAssistantRun(t, ts, login, conversationID, "exec id in the pod")
	}()
	runID := waitForAwaitingConfirmation(t, ts, conversationID, 30*time.Second)
	if runID == "" {
		t.Fatal("no pending confirmation for exec")
	}
	if fakeExecutor.count() != 0 {
		t.Fatalf("executor ran before approval: calls = %d", fakeExecutor.count())
	}
	runs, err := ts.db.ListToolRuns(ctx, mustUUID(t, conversationID))
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs before approve = %+v, err = %v", runs, err)
	}
	if runs[0].Classification != "mutation" || runs[0].Status != "awaiting_confirmation" {
		t.Fatalf("exec run = %+v, want mutation awaiting confirmation", runs[0])
	}
	if !strings.Contains(runs[0].Command, "kubectl exec") {
		t.Fatalf("run command = %q", runs[0].Command)
	}

	decision := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/tool-runs/"+runID+"/decision",
		map[string]any{"decision": "approve"}, login.CSRFToken)
	if decision.StatusCode != http.StatusNoContent {
		t.Fatalf("decision status = %d", decision.StatusCode)
	}
	_ = readBody(t, <-requestDone)
	if fakeExecutor.count() != 1 {
		t.Fatalf("executor calls = %d, want 1 after approval", fakeExecutor.count())
	}
	runs, _ = ts.db.ListToolRuns(ctx, mustUUID(t, conversationID))
	if len(runs) != 1 || runs[0].Status != "finished" {
		t.Fatalf("runs after approve = %+v", runs)
	}
}

// A typed kubectl exec in the console composer is still rejected for an execute user.
func TestTypedExecStillRejectedForExecuteUser(t *testing.T) {
	ts, login, _, fakeExecutor, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	grantExecuteToUser(t, ts, admin.ID, cluster.ID)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id": cluster.ID.String(),
		"content":    "kubectl exec -n default demo-0 -- id",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `command is not allowed`) {
		t.Fatalf("body = %s", body)
	}
	if fakeExecutor.count() != 0 {
		t.Fatalf("executor calls = %d, want 0", fakeExecutor.count())
	}
}
