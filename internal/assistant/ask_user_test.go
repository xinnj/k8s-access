package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

type fakeAsker struct {
	calls    []AskRequest
	answer   string
	answered bool
	err      error
	// onAsk runs before Ask returns, for inspecting events mid-pause.
	onAsk func(req AskRequest)
}

func (f *fakeAsker) Ask(_ context.Context, req AskRequest) (string, bool, error) {
	f.calls = append(f.calls, req)
	if f.onAsk != nil {
		f.onAsk(req)
	}
	return f.answer, f.answered, f.err
}

func askUserTurn(id, input string) provider.Response {
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{{
			Type: "tool_call", ToolCallID: id, ToolName: AskUserToolName, Input: json.RawMessage(input),
		}},
	}
}

func runAgentWithAsk(t *testing.T, responses []provider.Response, ask *AskUserTool, emit func(Event)) (*fakeProvider, []provider.Message, error) {
	t.Helper()
	fake := &fakeProvider{responses: responses}
	if emit == nil {
		emit = func(Event) {}
	}
	added, err := RunAgent(context.Background(), AgentConfig{
		Provider: fake,
		System:   "system",
		Messages: initialMessages(),
		Executor: &fakeExecutor{},
		Ask:      ask,
		Emit:     emit,
	})
	return fake, added, err
}

func TestAskUserOfferedOnlyWithAsker(t *testing.T) {
	t.Run("no asker", func(t *testing.T) {
		fake, _, err := runAgentWithAsk(t, []provider.Response{answerTurn("done")}, nil, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if hasTool(fake.requests[0], AskUserToolName) {
			t.Fatalf("ask_user offered without an asker: %s", toolNames(fake.requests[0].Tools))
		}
	})

	t.Run("with asker", func(t *testing.T) {
		fake, _, err := runAgentWithAsk(t, []provider.Response{answerTurn("done")},
			&AskUserTool{Asker: &fakeAsker{}}, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if !hasTool(fake.requests[0], AskUserToolName) {
			t.Fatalf("ask_user not offered: %s", toolNames(fake.requests[0].Tools))
		}
		// run_command stays first; ask_user sits with the other optional tools.
		names := toolNames(fake.requests[0].Tools)
		if !strings.HasPrefix(names, "run_command,ask_user") {
			t.Fatalf("tools = %s", names)
		}
	})
}

func TestRunAgentAskUserReturnsAnswer(t *testing.T) {
	asker := &fakeAsker{answer: "web-0", answered: true}
	var events []Event
	fake, _, err := runAgentWithAsk(t, []provider.Response{
		askUserTurn("c1", `{"question":"Which pod should I delete?","options":["web-0","web-1"]}`),
		answerTurn("Deleting web-0."),
	}, &AskUserTool{Asker: asker, ConversationID: "conv-1"}, func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(asker.calls) != 1 {
		t.Fatalf("Ask calls = %d, want 1", len(asker.calls))
	}
	call := asker.calls[0]
	if call.ToolCallID != "c1" || call.Question != "Which pod should I delete?" ||
		len(call.Options) != 2 || call.Options[0] != "web-0" || call.Options[1] != "web-1" {
		t.Fatalf("Ask request = %+v", call)
	}
	results := lastToolResults(fake.requests[1])
	if len(results) != 1 || results[0].Text != "user answered: web-0" || results[0].IsError {
		t.Fatalf("tool results = %+v", results)
	}
	required := eventsOfType(events, "question_required")
	if len(required) != 1 || required[0].ConversationID != "conv-1" ||
		required[0].ToolCallID != "c1" || required[0].Question != "Which pod should I delete?" ||
		len(required[0].Options) != 2 {
		t.Fatalf("question_required = %+v", required)
	}
	answered := eventsOfType(events, "question_answered")
	if len(answered) != 1 || answered[0].Status != "answered" || answered[0].Answer != "web-0" ||
		answered[0].ToolCallID != "c1" {
		t.Fatalf("question_answered = %+v", answered)
	}
}

func TestRunAgentAskUserWithoutAnswer(t *testing.T) {
	asker := &fakeAsker{answered: false}
	var events []Event
	fake, _, err := runAgentWithAsk(t, []provider.Response{
		askUserTurn("c1", `{"question":"Which namespace?"}`),
		answerTurn("I could not continue without an answer."),
	}, &AskUserTool{Asker: asker}, func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	results := lastToolResults(fake.requests[1])
	if len(results) != 1 || results[0].Text != "the user did not answer" || !results[0].IsError {
		t.Fatalf("tool results = %+v", results)
	}
	answered := eventsOfType(events, "question_answered")
	if len(answered) != 1 || answered[0].Status != "interrupted" {
		t.Fatalf("question_answered = %+v", answered)
	}
}

func TestRunAgentAskUserErrorBecomesInterrupted(t *testing.T) {
	asker := &fakeAsker{err: context.Canceled}
	var events []Event
	fake, _, err := runAgentWithAsk(t, []provider.Response{
		askUserTurn("c1", `{"question":"Which pod?"}`),
		answerTurn("Stopped."),
	}, &AskUserTool{Asker: asker}, func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	results := lastToolResults(fake.requests[1])
	if len(results) != 1 || results[0].Text != "the user did not answer" || !results[0].IsError {
		t.Fatalf("tool results = %+v", results)
	}
	answered := eventsOfType(events, "question_answered")
	if len(answered) != 1 || answered[0].Status != "interrupted" {
		t.Fatalf("question_answered = %+v", answered)
	}
	if answered[0].Answer != "" {
		t.Fatalf("interrupted answer = %q, want empty", answered[0].Answer)
	}
}

func TestRunAgentAskUserInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{"empty question", `{"question":"   "}`, "question is required"},
		{"long question", `{"question":"` + strings.Repeat("x", maxQuestionRunes+1) + `"}`, "longer than"},
		{"one option", `{"question":"Which?","options":["only"]}`, "2 to 4"},
		{"five options", `{"question":"Which?","options":["a","b","c","d","e"]}`, "2 to 4"},
		{"empty option", `{"question":"Which?","options":["a","   "]}`, "must not be empty"},
		{"long option", `{"question":"Which?","options":["` + strings.Repeat("y", maxOptionRunes+1) + `","b"]}`, "longer than"},
		{"duplicate option", `{"question":"Which?","options":["a","a"]}`, "duplicate"},
		{"bad json", `{"question":`, "invalid ask_user input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asker := &fakeAsker{answer: "unused", answered: true}
			fake, _, err := runAgentWithAsk(t, []provider.Response{
				askUserTurn("c1", tc.input),
				answerTurn("done"),
			}, &AskUserTool{Asker: asker}, nil)
			if err != nil {
				t.Fatalf("RunAgent: %v", err)
			}
			if len(asker.calls) != 0 {
				t.Fatalf("Ask called for invalid input: %+v", asker.calls)
			}
			results := lastToolResults(fake.requests[1])
			if len(results) != 1 || !results[0].IsError || !strings.Contains(results[0].Text, tc.want) {
				t.Fatalf("tool results = %+v, want error containing %q", results, tc.want)
			}
		})
	}
}

func TestRunAgentAskUserTrimmedOptions(t *testing.T) {
	asker := &fakeAsker{answer: "web-1", answered: true}
	_, _, err := runAgentWithAsk(t, []provider.Response{
		askUserTurn("c1", `{"question":" Which pod? ","options":[" web-0 ","web-1"]}`),
		answerTurn("done"),
	}, &AskUserTool{Asker: asker}, nil)
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(asker.calls) != 1 || asker.calls[0].Question != "Which pod?" ||
		asker.calls[0].Options[0] != "web-0" || asker.calls[0].Options[1] != "web-1" {
		t.Fatalf("Ask request = %+v", asker.calls)
	}
}

func TestRunAgentAskUserCap(t *testing.T) {
	asker := &fakeAsker{answer: "yes", answered: true}
	responses := []provider.Response{
		askUserTurn("c1", `{"question":"One?"}`),
		askUserTurn("c2", `{"question":"Two?"}`),
		askUserTurn("c3", `{"question":"Three?"}`),
		answerTurn("done"),
	}
	fake, _, err := runAgentWithAsk(t, responses, &AskUserTool{Asker: asker, MaxAsks: 2}, nil)
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(asker.calls) != 2 {
		t.Fatalf("Ask calls = %d, want 2", len(asker.calls))
	}
	results := lastToolResults(fake.requests[3])
	if len(results) != 1 || !results[0].IsError || results[0].Text != "question limit reached for this run (2 questions)" {
		t.Fatalf("tool results = %+v", results)
	}
}

func TestRunAgentAskUserUnavailableWithoutAsker(t *testing.T) {
	fake, _, err := runAgentWithAsk(t, []provider.Response{
		askUserTurn("c1", `{"question":"Which pod?"}`),
		answerTurn("done"),
	}, nil, nil)
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	results := lastToolResults(fake.requests[1])
	if len(results) != 1 || !results[0].IsError || results[0].Text != "ask_user is not available in this run" {
		t.Fatalf("tool results = %+v", results)
	}
}

// The question event must be published before Ask blocks: that is the only way the
// browser learns the question.
func TestRunAgentAskUserEventPrecedesAsk(t *testing.T) {
	asker := &fakeAsker{answer: "web-0", answered: true}
	var events []Event
	asker.onAsk = func(req AskRequest) {
		required := eventsOfType(events, "question_required")
		if len(required) != 1 || required[0].Question != "Which pod?" {
			t.Errorf("question_required before Ask = %+v", required)
		}
		if req.ToolCallID != "c1" {
			t.Errorf("Ask ToolCallID = %q", req.ToolCallID)
		}
	}
	_, _, err := runAgentWithAsk(t, []provider.Response{
		askUserTurn("c1", `{"question":"Which pod?"}`),
		answerTurn("done"),
	}, &AskUserTool{Asker: asker}, func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
}

func TestRunAgentAskUserAsksBeforeMutationInSameTurn(t *testing.T) {
	// The model may put ask_user and run_command in one response; the calls run in
	// order, so the question is answered before the mutation reaches the confirmer.
	var order []string
	asker := &fakeAsker{answer: "yes", answered: true, onAsk: func(AskRequest) {
		order = append(order, "ask")
	}}
	confirmer := &orderedConfirmer{approved: true, onConfirm: func() {
		order = append(order, "confirm")
	}}
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: AskUserToolName,
				Input: json.RawMessage(`{"question":"Delete web-0?"}`)},
			{Type: "tool_call", ToolCallID: "c2", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl delete pod web-0","read_output":false,"purpose":"delete"}`)},
		}},
		answerTurn("Deleted."),
	}}
	_, err := RunAgent(context.Background(), AgentConfig{
		Provider:  providerFake,
		System:    "system",
		Messages:  initialMessages(),
		Executor:  &fakeExecutor{},
		Confirmer: confirmer,
		Tools:     &fakeSink{},
		Ask:       &AskUserTool{Asker: asker},
		Emit:      func(Event) {},
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if strings.Join(order, ",") != "ask,confirm" {
		t.Fatalf("call order = %v, want ask before confirm", order)
	}
}

type orderedConfirmer struct {
	approved  bool
	onConfirm func()
}

func (c *orderedConfirmer) Confirm(_ context.Context, _ ConfirmRequest) (string, bool, error) {
	if c.onConfirm != nil {
		c.onConfirm()
	}
	return "run-1", c.approved, nil
}

func TestValidateAskInputAcceptsValidOptions(t *testing.T) {
	if _, options, err := validateAskInput(askUserInput{Question: "ok", Options: []string{"a", "b"}}); err != nil || len(options) != 2 {
		t.Fatalf("valid input = %v, %v", options, err)
	}
	if _, _, err := validateAskInput(askUserInput{Question: ""}); err == nil {
		t.Fatal("expected an error for empty question")
	}
}
