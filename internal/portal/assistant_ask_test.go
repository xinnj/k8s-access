package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

func askUserTurn(question string, options []string) provider.Response {
	input, _ := json.Marshal(map[string]any{"question": question, "options": options})
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{{
			Type: "tool_call", ToolCallID: "ask-1", ToolName: assistant.AskUserToolName, Input: input,
		}},
	}
}

func postQuestionAnswer(t *testing.T, ts *apiTestServer, login loginResponse, conversationID, toolCallID, answer string) (int, string) {
	t.Helper()
	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/questions/"+toolCallID+"/answer",
		map[string]any{"answer": answer}, login.CSRFToken)
	return resp.StatusCode, readBody(t, resp)
}

func TestChatRunAskUserQuestionAndAnswer(t *testing.T) {
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
		[]provider.Response{
			askUserTurn("Which pod should I delete?", []string{"web-0", "web-1"}),
			textTurn("Deleting web-0."),
		}, []assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "delete the old pod")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	stream := newSSEStream(t, resp)
	question, seen := stream.waitFor(t, "question_required", 5*time.Second)
	if question.Question != "Which pod should I delete?" || len(question.Options) != 2 ||
		question.Options[0] != "web-0" || question.ToolCallID != "ask-1" ||
		question.ConversationID != conversationID {
		t.Fatalf("question_required = %+v", question)
	}

	// A pending question still blocks a second message in the conversation.
	second := startAssistantRun(t, ts, login, conversationID, "another message")
	if second.StatusCode != http.StatusConflict {
		t.Fatalf("second message status = %d, want 409", second.StatusCode)
	}
	_ = readBody(t, second)

	status, body := postQuestionAnswer(t, ts, login, conversationID, "ask-1", "web-0")
	if status != http.StatusNoContent {
		t.Fatalf("answer status = %d, body = %s", status, body)
	}

	rest := stream.collect(t)
	events := append(seen, rest...)
	answered := eventsOfTypeIn(events, "question_answered")
	if len(answered) != 1 || answered[0].Status != "answered" || answered[0].Answer != "web-0" ||
		answered[0].ToolCallID != "ask-1" {
		t.Fatalf("question_answered = %+v", answered)
	}
	finished := eventsOfTypeIn(events, "run_finished")
	if len(finished) != 1 {
		t.Fatalf("run_finished = %+v", finished)
	}
	if len(fakeProvider.requests) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(fakeProvider.requests))
	}
	if got := messageTextOf(fakeProvider.requests[1]); !strings.Contains(got, "user answered: web-0") {
		t.Fatalf("second provider request missing the answer: %q", got)
	}
	// The answer is stored as the tool_result so a later turn sees it on replay.
	msgs, err := ts.db.ListMessages(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	found := false
	for _, msg := range msgs {
		if strings.Contains(string(msg.Content), "user answered: web-0") {
			found = true
		}
	}
	if !found {
		t.Fatalf("stored messages missing the answer: %+v", msgs)
	}
}

func TestQuestionAnswerEndpointChecks(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{askUserTurn("Which namespace?", nil), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}})

	// Nothing is pending yet.
	status, _ := postQuestionAnswer(t, ts, login, conversationID, "ask-1", "my")
	if status != http.StatusConflict {
		t.Fatalf("no active run status = %d, want 409", status)
	}

	resp := startAssistantRun(t, ts, login, conversationID, "delete it")
	stream := newSSEStream(t, resp)
	_, seen := stream.waitFor(t, "question_required", 5*time.Second)
	if len(seen) == 0 {
		t.Fatal("no question_required event")
	}

	if status, body := postQuestionAnswer(t, ts, login, conversationID, "ask-1", "   "); status != http.StatusBadRequest {
		t.Fatalf("blank answer status = %d, body = %s", status, body)
	}
	long := strings.Repeat("x", assistantMaxAnswerRunes+1)
	if status, body := postQuestionAnswer(t, ts, login, conversationID, "ask-1", long); status != http.StatusBadRequest {
		t.Fatalf("long answer status = %d, body = %s", status, body)
	}
	if status, body := postQuestionAnswer(t, ts, login, conversationID, "no-such-call", "my"); status != http.StatusConflict {
		t.Fatalf("unknown call status = %d, body = %s", status, body)
	}
	if status, body := postQuestionAnswer(t, ts, login, "00000000-0000-0000-0000-000000000000", "ask-1", "my"); status != http.StatusNotFound {
		t.Fatalf("unknown conversation status = %d, body = %s", status, body)
	}
	// The real answer succeeds, and a second answer finds nothing pending.
	if status, body := postQuestionAnswer(t, ts, login, conversationID, "ask-1", "my"); status != http.StatusNoContent {
		t.Fatalf("answer status = %d, body = %s", status, body)
	}
	if status, body := postQuestionAnswer(t, ts, login, conversationID, "ask-1", "again"); status != http.StatusConflict {
		t.Fatalf("second answer status = %d, body = %s", status, body)
	}
	_ = stream.collect(t)
}

func TestQuestionStopWhilePendingInterrupts(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{askUserTurn("Which pod?", []string{"web-0", "web-1"}), textTurn("stopped")},
		[]assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "delete it")
	stream := newSSEStream(t, resp)
	stream.waitFor(t, "question_required", 5*time.Second)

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
	// The client learns the question is over from question_answered (interrupted), so
	// the card clears instead of waiting forever.
	answered := eventsOfTypeIn(events, "question_answered")
	if len(answered) != 1 || answered[0].Status != "interrupted" || answered[0].Answer != "" {
		t.Fatalf("question_answered = %+v, want one interrupted event with no answer", answered)
	}
	if len(eventsOfTypeIn(events, "text_delta")) != 0 {
		t.Fatalf("a stopped run must not answer: %+v", events)
	}
}

// Nothing expires a pending question: the run stays alive and the answer still lands
// until the user acts. (There is no timer in the server; Stop or a disconnect ends it.)
func TestQuestionWaitsForTheUser(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{askUserTurn("Which pod?", []string{"web-0", "web-1"}), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "delete it")
	stream := newSSEStream(t, resp)
	stream.waitFor(t, "question_required", 5*time.Second)

	time.Sleep(200 * time.Millisecond)
	if !ts.server.hasActiveRun(mustUUID(t, conversationID)) {
		t.Fatal("run ended without a user action")
	}
	if status, body := postQuestionAnswer(t, ts, login, conversationID, "ask-1", "web-0"); status != http.StatusNoContent {
		t.Fatalf("answer status = %d, body = %s", status, body)
	}
	events := stream.collect(t)
	if len(eventsOfTypeIn(events, "run_finished")) != 1 {
		t.Fatalf("run_finished = %+v", eventsOfTypeIn(events, "run_finished"))
	}
}

func TestQuestionDisconnectInterrupts(t *testing.T) {
	ts, login, _, _, conversationID := setupAssistantRun(t,
		[]provider.Response{askUserTurn("Which pod?", nil), textTurn("done")},
		[]assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "delete it")
	stream := newSSEStream(t, resp)
	stream.waitFor(t, "question_required", 5*time.Second)
	// Close the stream: the portal cancels the run context, which ends Ask.
	_ = resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !ts.server.hasActiveRun(mustUUID(t, conversationID)) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("run did not end after the question stream closed")
}

func TestConversationMessagesKeepsQuestionAnswer(t *testing.T) {
	ts, login, fakeProvider, _, conversationID := setupAssistantRun(t,
		[]provider.Response{
			askUserTurn("Which pod?", []string{"web-0", "web-1"}),
			textTurn("Deleting web-0."),
			textTurn("Sure."),
		}, []assistant.ExecResult{{ExitCode: 0}})
	resp := startAssistantRun(t, ts, login, conversationID, "delete the old pod")
	stream := newSSEStream(t, resp)
	stream.waitFor(t, "question_required", 5*time.Second)
	if status, body := postQuestionAnswer(t, ts, login, conversationID, "ask-1", "the first one"); status != http.StatusNoContent {
		t.Fatalf("answer status = %d, body = %s", status, body)
	}
	_ = stream.collect(t)

	// A later turn rebuilds history: the answer stays exactly as stored, not withheld
	// and not replaced by a cleared marker.
	messages, err := ts.server.conversationMessages(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("conversationMessages: %v", err)
	}
	found := false
	for _, message := range messages {
		for _, block := range message.Content {
			if block.Type == "tool_result" && strings.Contains(block.Text, "user answered: the first one") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("rebuilt history missing the answer: %+v", messages)
	}
	// The next chat turn still works and the provider sees the answer in history.
	resp = startAssistantRun(t, ts, login, conversationID, "thanks")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("follow-up status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	last := fakeProvider.requests[len(fakeProvider.requests)-1]
	if got := messageTextOf(last); !strings.Contains(got, "user answered: the first one") {
		t.Fatalf("follow-up request missing the earlier answer: %q", got)
	}
}

func eventsOfTypeIn(events []assistant.Event, eventType string) []assistant.Event {
	var result []assistant.Event
	for _, event := range events {
		if event.Type == eventType {
			result = append(result, event)
		}
	}
	return result
}
