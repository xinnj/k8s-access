package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

// seedConversationTurn stores one user question and one assistant reply so the
// conversation has history.
func seedConversationTurn(t *testing.T, ts *apiTestServer, conversationID, question, answer string) {
	t.Helper()
	ctx := context.Background()
	id := mustUUID(t, conversationID)
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: id, Role: "user",
		Content: mustJSON([]map[string]string{{"type": "text", "text": question}}),
	}); err != nil {
		t.Fatalf("AppendMessage user: %v", err)
	}
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: id, Role: "assistant",
		Content: mustJSON([]provider.Block{{Type: "text", Text: answer}}),
	}); err != nil {
		t.Fatalf("AppendMessage assistant: %v", err)
	}
}

func TestUnrelatedInputSuggestsANewConversation(t *testing.T) {
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("new"),
		textTurn("should not run"),
	}, nil)
	seedConversationTurn(t, ts, conversationID, "搜索会议 3762870936 的日志", "没有找到相关日志。")

	resp := startAssistantRun(t, ts, login, conversationID, "查一下 getAvailableRooms 的调用")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("content-type = %q, want JSON suggestion", resp.Header.Get("Content-Type"))
	}
	var parsed struct {
		Suggest bool `json:"suggest_new_conversation"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("suggestion body %q: %v", body, err)
	}
	if !parsed.Suggest {
		t.Fatalf("suggest_new_conversation = false, body = %s", body)
	}
	if fake.calls != 1 {
		t.Fatalf("provider calls = %d, want only the relevance check", fake.calls)
	}
	if !strings.Contains(fake.requests[0].System, "same") || !strings.Contains(fake.requests[0].System, "new") {
		t.Fatalf("relevance system prompt = %q", fake.requests[0].System)
	}
	// Nothing was stored: the conversation still has exactly the seeded turn.
	messages, err := ts.db.ListMessages(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("messages = %d, want 2 (nothing stored on a suggestion)", len(messages))
	}
}

func TestRelatedInputStartsTheRun(t *testing.T) {
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("same"),
		textTurn("The pods are healthy."),
	}, nil)
	seedConversationTurn(t, ts, conversationID, "what pods exist?", "There are pods.")

	resp := startAssistantRun(t, ts, login, conversationID, "which ones are unhealthy?")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content-type = %q, want SSE", resp.Header.Get("Content-Type"))
	}
	if fake.calls != 2 {
		t.Fatalf("provider calls = %d, want relevance check + run", fake.calls)
	}
	if fake.requests[0].System == "" || !strings.Contains(fake.requests[0].System, "same") {
		t.Fatalf("first provider call is not the relevance check: %q", fake.requests[0].System)
	}
	if len(fake.requests[1].Messages) == 0 {
		t.Fatal("the run request has no messages")
	}
}

func TestRelevanceCheckFailsOpenOnProviderError(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("unused"),
	}, nil)
	seedConversationTurn(t, ts, conversationID, "what pods exist?", "There are pods.")
	// The scripted provider never fails, so swap in one that errors every call: the check
	// fails open and the run then fails with an error event, not a JSON suggestion.
	ts.server.assistantProviderFunc = func(store.LLMSettings) (provider.Provider, error) {
		return &errorProvider{err: context.DeadlineExceeded}, nil
	}
	resp := startAssistantRun(t, ts, login, conversationID, "something unrelated")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("content-type = %q, a failed check must not suggest a new conversation", resp.Header.Get("Content-Type"))
	}
}

func TestFirstMessageSkipsTheRelevanceCheck(t *testing.T) {
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("There are pods."),
	}, nil)
	resp := startAssistantRun(t, ts, login, conversationID, "what pods exist?")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if fake.calls != 1 {
		t.Fatalf("provider calls = %d, want only the run (no history to check)", fake.calls)
	}
	if fake.requests[0].System == assistant.RelevancePrompt {
		t.Fatalf("run used the relevance prompt")
	}
}

func TestForcedSendSkipsTheRelevanceCheck(t *testing.T) {
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("unused"),
		textTurn("Done."),
	}, nil)
	seedConversationTurn(t, ts, conversationID, "what pods exist?", "There are pods.")

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/messages",
		map[string]any{"content": "something unrelated", "force": true}, login.CSRFToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content-type = %q, want SSE", resp.Header.Get("Content-Type"))
	}
	if fake.calls != 1 {
		t.Fatalf("provider calls = %d, want only the run", fake.calls)
	}
}

func TestRelevanceCheckReadsOnlyTheLastExchange(t *testing.T) {
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("new"),
	}, nil)
	seedConversationTurn(t, ts, conversationID, "old question", "old answer with SECRET-OLD-OUTPUT")
	seedConversationTurn(t, ts, conversationID, "what pods exist?", "There are pods.")
	// A long old tool result must not enter the check request.
	ctx := context.Background()
	if _, err := ts.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: mustUUID(t, conversationID), Role: "user",
		Content: mustJSON([]provider.Block{{Type: "tool_result", ToolCallID: "c1", Text: "LONG-TOOL-OUTPUT " + strings.Repeat("x", 20000)}}),
	}); err != nil {
		t.Fatalf("AppendMessage tool result: %v", err)
	}

	resp := startAssistantRun(t, ts, login, conversationID, "查一下 getAvailableRooms 的调用")
	_ = readBody(t, resp)
	if fake.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", fake.calls)
	}
	request := fake.requests[0]
	total := 0
	for _, message := range request.Messages {
		for _, block := range message.Content {
			total += len(block.Text)
			if strings.Contains(block.Text, "LONG-TOOL-OUTPUT") {
				t.Fatal("the relevance check included old tool output")
			}
			if strings.Contains(block.Text, "SECRET-OLD-OUTPUT") {
				t.Fatal("the relevance check included an older exchange")
			}
		}
	}
	if total > 4*1024 {
		t.Fatalf("relevance request text = %d bytes, want a small excerpt", total)
	}
	if len(request.Messages) != 1 || !strings.Contains(request.Messages[0].Content[0].Text, "There are pods.") {
		t.Fatalf("relevance request does not carry the last exchange: %+v", request.Messages)
	}
}

func TestParseRelevanceAnswer(t *testing.T) {
	for _, text := range []string{"new", "New", " new.\n", "`new`", "**new**", "new topic"} {
		if !parseRelevanceAnswer(text) {
			t.Fatalf("parseRelevanceAnswer(%q) = false, want true", text)
		}
	}
	for _, text := range []string{"", "same", "same topic", "newer", "not new"} {
		if parseRelevanceAnswer(text) {
			t.Fatalf("parseRelevanceAnswer(%q) = true, want false", text)
		}
	}
}
