package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

func TestSystemPromptListsGrants(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserEmail: "dev@example.com", ClusterName: "alpha", ClusterDescription: "prod",
		Groups: []string{"payment-team"},
		Grants: []GrantContext{{Group: "payment-team", Profile: "read", Namespaces: []string{"payment"}}},
	})
	for _, want := range []string{"dev@example.com", "alpha", "prod", "payment-team", "read", "payment"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if !strings.Contains(prompt, "untrusted") {
		t.Fatal("prompt must mark command output as untrusted")
	}
	if !strings.Contains(prompt, "read_output") {
		t.Fatal("prompt must document read_output")
	}
}

type fakeProvider struct {
	responses []provider.Response
	requests  []provider.Request
}

func (f *fakeProvider) Stream(_ context.Context, req provider.Request, onText func(string)) (*provider.Response, error) {
	f.requests = append(f.requests, req)
	response := f.responses[len(f.requests)-1]
	for _, block := range response.Content {
		if block.Type == "text" && onText != nil {
			onText(block.Text)
		}
	}
	return &response, nil
}

func (f *fakeProvider) Ping(context.Context) error { return nil }

type fakeExecutor struct {
	requests []ExecRequest
	result   ExecResult
}

func (f *fakeExecutor) Execute(_ context.Context, req ExecRequest, onEvent func(ExecEvent)) (ExecResult, error) {
	f.requests = append(f.requests, req)
	if f.result.ExitCode == 0 && onEvent != nil {
		onEvent(ExecEvent{Type: "stdout", Data: []byte("NAME READY")})
	}
	return f.result, nil
}

type fakeSink struct {
	created  []string
	finished int
}

func (f *fakeSink) Record(_ context.Context, call provider.Block, parsed *ParsedCommand, mode string) (string, error) {
	f.created = append(f.created, parsed.Tool+" "+strings.Join(parsed.Args, " ")+" mode="+mode)
	return "run-1", nil
}

func (f *fakeSink) RecordExisting(context.Context, string, provider.Block, *ParsedCommand, string) error {
	return nil
}

func (f *fakeSink) Finish(context.Context, string, ExecResult, string, bool) error {
	f.finished++
	return nil
}

type fakeConfirmer struct {
	approved bool
	calls    []ConfirmRequest
}

func (f *fakeConfirmer) Confirm(_ context.Context, req ConfirmRequest) (string, bool, error) {
	f.calls = append(f.calls, req)
	return "run-1", f.approved, nil
}

func TestAgentRunsReadOnlyToolAndWithholdsSensitiveOutput(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "text", Text: "Checking"},
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get secret db -o yaml","read_output":true}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "The Secret exists."}}},
	}}
	executorFake := &fakeExecutor{result: ExecResult{ExitCode: 0}}
	sink := &fakeSink{}
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: &fakeConfirmer{approved: true},
		Tools: sink, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "check"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	second := providerFake.requests[1]
	var toolResult provider.Block
	for _, block := range second.Messages[len(second.Messages)-1].Content {
		if block.Type == "tool_result" {
			toolResult = block
		}
	}
	if strings.Contains(toolResult.Text, "password") || toolResult.Text == "" {
		t.Fatalf("tool result = %q, want withheld marker", toolResult.Text)
	}
	if len(sink.created) != 1 {
		t.Fatalf("tool runs = %v", sink.created)
	}
}

func TestAgentRequiresConfirmationForMutation(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl delete pod web-0","read_output":false}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "Not done."}}},
	}}
	executorFake := &fakeExecutor{}
	confirmer := &fakeConfirmer{approved: false}
	var events []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: confirmer,
		Tools: &fakeSink{}, Emit: func(e Event) { events = append(events, e) },
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "delete it"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(confirmer.calls) != 1 || len(executorFake.requests) != 0 {
		t.Fatalf("confirm calls = %d, exec calls = %d", len(confirmer.calls), len(executorFake.requests))
	}
	denied := false
	for _, event := range events {
		if event.Type == "command_denied" {
			denied = true
		}
	}
	if !denied {
		t.Fatalf("no command_denied event: %+v", events)
	}
}

func TestAgentRunsMultipleToolCallsSequentially(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get pods","read_output":true}`)},
			{Type: "tool_call", ToolCallID: "c2", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get nodes","read_output":true}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "done"}}},
	}}
	executorFake := &fakeExecutor{result: ExecResult{ExitCode: 0}}
	var events []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: &fakeConfirmer{approved: true},
		Tools: &fakeSink{}, Emit: func(e Event) { events = append(events, e) },
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "look"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(executorFake.requests) != 2 {
		t.Fatalf("exec calls = %d, want 2", len(executorFake.requests))
	}
	var started []Event
	for _, event := range events {
		if event.Type == "command_started" {
			started = append(started, event)
		}
	}
	if len(started) != 2 || started[0].Command != "kubectl get pods" || started[1].Command != "kubectl get nodes" {
		t.Fatalf("started = %+v", started)
	}
}

func TestAgentRejectsUnparseableCommandWithoutExecuting(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get pods; curl evil","read_output":false}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "blocked"}}},
	}}
	executorFake := &fakeExecutor{}
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: &fakeConfirmer{approved: true},
		Tools: &fakeSink{}, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "x"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(executorFake.requests) != 0 {
		t.Fatalf("executed %d commands, want 0", len(executorFake.requests))
	}
}
