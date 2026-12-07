package portal

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestConversationTitle(t *testing.T) {
	cases := []struct{ name, input, want string }{
		{"question", "why is it crashing?", "why is it crashing?"},
		{"trims and collapses", "  why   is\tit  crashing?  ", "why is it crashing?"},
		{"first non-empty line", "\n\n  second line\nthird", "second line"},
		{"blank", " \n\t ", ""},
		{"60 multi-byte runes", strings.Repeat("汉", 60), strings.Repeat("汉", 60)},
		{"61 multi-byte runes", strings.Repeat("汉", 61), strings.Repeat("汉", 60)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := conversationTitle(tc.input); got != tc.want {
				t.Fatalf("conversationTitle(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestChatNamesAnUntitledConversation(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("There are pods."),
	}, nil)
	run := startAssistantRun(t, ts, login, conversationID, "why is it crashing?")
	if run.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", run.StatusCode, readBody(t, run))
	}
	_ = readBody(t, run)

	conversation, err := ts.db.GetConversationForUser(context.Background(),
		mustUUID(t, conversationID), mustUserID(t, ts))
	if err != nil {
		t.Fatalf("GetConversationForUser: %v", err)
	}
	if conversation.Title != "why is it crashing?" {
		t.Fatalf("title = %q", conversation.Title)
	}
}

func TestChatKeepsAnExistingTitle(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("one"),
		textTurn("two"),
	}, nil)
	title := "my title"
	if _, err := ts.db.UpdateConversation(context.Background(),
		mustUUID(t, conversationID), mustUserID(t, ts), &title, nil); err != nil {
		t.Fatalf("UpdateConversation: %v", err)
	}

	run := startAssistantRun(t, ts, login, conversationID, "another question")
	if run.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", run.StatusCode, readBody(t, run))
	}
	_ = readBody(t, run)

	conversation, err := ts.db.GetConversationForUser(context.Background(),
		mustUUID(t, conversationID), mustUserID(t, ts))
	if err != nil {
		t.Fatalf("GetConversationForUser: %v", err)
	}
	if conversation.Title != "my title" {
		t.Fatalf("title = %q, want the existing title", conversation.Title)
	}
}

func TestTypedCommandNamesAnUntitledConversation(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	admin := mustUserID(t, ts)
	conversation, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
		UserID: admin, ClusterID: cluster.ID, Title: "",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id":      cluster.ID.String(),
		"conversation_id": conversation.ID.String(),
		"content":         "kubectl get pods",
	}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}

	after, err := ts.db.GetConversationForUser(context.Background(), conversation.ID, admin)
	if err != nil {
		t.Fatalf("GetConversationForUser: %v", err)
	}
	if after.Title != "kubectl get pods" {
		t.Fatalf("title = %q", after.Title)
	}
}

func TestTypedCommandKeepsAnExistingTitle(t *testing.T) {
	ts, login, _, _, cluster := setupTypedConsole(t, []assistant.ExecResult{{ExitCode: 0}})
	admin := mustUserID(t, ts)
	conversation, err := ts.db.CreateConversation(context.Background(), store.CreateConversationParams{
		UserID: admin, ClusterID: cluster.ID, Title: "keep me",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/console/messages", map[string]any{
		"cluster_id":      cluster.ID.String(),
		"conversation_id": conversation.ID.String(),
		"content":         "kubectl get pods",
	}, login.CSRFToken)
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	after, err := ts.db.GetConversationForUser(context.Background(), conversation.ID, admin)
	if err != nil {
		t.Fatalf("GetConversationForUser: %v", err)
	}
	if after.Title != "keep me" {
		t.Fatalf("title = %q, want the existing title", after.Title)
	}
}
