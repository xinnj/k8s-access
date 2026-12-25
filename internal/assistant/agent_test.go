package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

func TestSystemPromptUsesTheConversationLanguage(t *testing.T) {
	prompt := SystemPrompt(PromptContext{})
	for _, want := range []string{
		"same language as the user's first message",
		"every reply",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestSystemPromptReservesDisplayForRequestedRawOutput(t *testing.T) {
	prompt := SystemPrompt(PromptContext{})
	for _, want := range []string{
		"read_output=true for every intermediate command",
		"only when the user asked to see the command's own raw output",
		"answer a question in prose, set read_output=true",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestSystemPromptListsGrants(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserEmail: "dev@example.com", ClusterName: "alpha", ClusterDescription: "prod",
		Groups: []string{"payment-team"},
		Grants: []GrantContext{{Group: "payment-team", Profile: "read", Namespaces: []string{"payment"}}},
	})
	for _, want := range []string{"dev@example.com", "alpha", "prod", "payment-team", "What the user may do", "Read", "payment"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "profile read") {
		t.Fatalf("prompt must not expose the profile name:\n%s", prompt)
	}
	if !strings.Contains(prompt, "untrusted") {
		t.Fatal("prompt must mark command output as untrusted")
	}
	if !strings.Contains(prompt, "read_output") {
		t.Fatal("prompt must document read_output")
	}
}

func TestSystemPromptAddsLogGuidance(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserEmail: "support@example.com", ClusterName: "prod",
		Grants: []GrantContext{{Group: "support", Profile: "log-search", Namespaces: []string{"my"}}},
		Logs: &LogContext{Enabled: true, AllowedNamespaces: []string{"my"},
			UserTimeZone: "Asia/Shanghai", Now: time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)},
	})
	for _, want := range []string{
		"search_logs", "kubectl logs", "historical", "cross-pod",
		"Namespaces you can search: my", "Asia/Shanghai", "2026-12-11T02:00:00Z",
		"untrusted", "cite the time, app and pod", "business terms",
		"structured level field",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}

	all := SystemPrompt(PromptContext{
		UserEmail: "support@example.com", ClusterName: "prod",
		Logs: &LogContext{Enabled: true, AllNamespaces: true,
			UserTimeZone: "Asia/Shanghai", Now: time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)},
	})
	if !strings.Contains(all, "Namespaces you can search: all collected namespaces") {
		t.Fatalf("all-namespaces prompt missing the scope:\n%s", all)
	}
}

func TestSystemPromptOmitsLogGuidanceWhenDisabled(t *testing.T) {
	cases := []struct {
		name string
		logs *LogContext
	}{
		{name: "nil"},
		{name: "disabled", logs: &LogContext{
			Enabled: false, AllowedNamespaces: []string{"my"}, UserTimeZone: "Asia/Shanghai",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prompt := SystemPrompt(PromptContext{
				UserEmail: "support@example.com", ClusterName: "prod",
				Grants: []GrantContext{{Group: "support", Profile: "log-search", Namespaces: []string{"my"}}},
				Logs:   tc.logs,
			})
			for _, absent := range []string{"## Logs", "Namespaces you can search"} {
				if strings.Contains(prompt, absent) {
					t.Fatalf("prompt contains %q with log search disabled:\n%s", absent, prompt)
				}
			}
			if !strings.Contains(prompt, "## Log search") ||
				!strings.Contains(prompt, "Log search is not available") {
				t.Fatalf("prompt does not explain that log search is unavailable:\n%s", prompt)
			}
		})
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
	output   string
}

func (f *fakeExecutor) Execute(_ context.Context, req ExecRequest, onEvent func(ExecEvent)) (ExecResult, error) {
	f.requests = append(f.requests, req)
	if f.result.ExitCode == 0 && onEvent != nil {
		onEvent(ExecEvent{Type: "stdout", Data: []byte("NAME READY")})
	}
	if onEvent != nil {
		if f.output != "" {
			onEvent(ExecEvent{Type: "stdout", Data: []byte(f.output)})
		}
		if f.result.StderrTail != "" {
			onEvent(ExecEvent{Type: "stderr", Data: []byte(f.result.StderrTail)})
		}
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

func (f *fakeSink) Finish(context.Context, string, ExecResult, string, bool, string) error {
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

func TestAgentTellsTheConsoleWhichCommandIsTheResult(t *testing.T) {
	// The console hides the card of an intermediate command while it runs. read_output is
	// how it knows: true means the output goes to the model, false means it is the single
	// result the user should see.
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get pods","read_output":true,"purpose":"find the pod"}`)},
			{Type: "tool_call", ToolCallID: "c2", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl logs -f web","read_output":false,"purpose":"follow the logs"}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "done"}}},
	}}
	var started []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{result: ExecResult{ExitCode: 0}},
		Confirmer: &fakeConfirmer{approved: true}, Tools: &fakeSink{},
		Emit: func(e Event) {
			if e.Type == "command_started" {
				started = append(started, e)
			}
		},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "watch"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(started) != 2 {
		t.Fatalf("command_started events = %d, want 2", len(started))
	}
	if !started[0].ReadOutput || started[1].ReadOutput {
		t.Fatalf("read_output on command_started = [%v %v], want [true false]",
			started[0].ReadOutput, started[1].ReadOutput)
	}
}

func TestAgentCommandStartedReportsFollow(t *testing.T) {
	// The console draws a live card for a display command only when it is a follow. A
	// non-follow display command may still turn out to be an intermediate step; drawing
	// its card and hiding it when the next command starts is the flash to avoid.
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl logs deploy/api --follow=true","read_output":false,"purpose":"follow"}`)},
			{Type: "tool_call", ToolCallID: "c2", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get pods","read_output":false,"purpose":"show"}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "done"}}},
	}}
	var started []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{result: ExecResult{ExitCode: 0}},
		Confirmer: &fakeConfirmer{approved: true}, Tools: &fakeSink{},
		Emit: func(e Event) {
			if e.Type == "command_started" {
				started = append(started, e)
			}
		},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "watch"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(started) != 2 {
		t.Fatalf("command_started events = %d, want 2", len(started))
	}
	if !started[0].Follow || started[1].Follow {
		t.Fatalf("follow on command_started = [%v %v], want [true false]",
			started[0].Follow, started[1].Follow)
	}
}

func TestAgentNamesDisplayedOutputInsteadOfWithholdingIt(t *testing.T) {
	// A successful display run's output is shown in the card. Calling it "withheld" made
	// the model tell the user the gateway had blocked the output, and retry needlessly.
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get pods","read_output":false,"purpose":"show"}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "done"}}},
	}}
	var toolResultText string
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{result: ExecResult{ExitCode: 0}},
		Confirmer: &fakeConfirmer{approved: true}, Tools: &fakeSink{}, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "show"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	second := providerFake.requests[1]
	for _, block := range second.Messages[len(second.Messages)-1].Content {
		if block.Type == "tool_result" {
			toolResultText = block.Text
		}
	}
	if !strings.Contains(toolResultText, "displayed to the user") {
		t.Fatalf("tool result = %q, want the display named", toolResultText)
	}
	if strings.Contains(toolResultText, "withheld") {
		t.Fatalf("tool result = %q, must not read like a security block", toolResultText)
	}
}

func TestAgentFollowFormsUseFollowTimeoutAndRejectAnalysis(t *testing.T) {
	// Every pflag spelling of follow must be treated as follow: the long timeout applies,
	// and analysis mode is rejected before the command ever runs.
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl logs deploy/api --follow=true","read_output":false}`)},
			{Type: "tool_call", ToolCallID: "c2", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get pods --watch-only","read_output":true}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "done"}}},
	}}
	executorFake := &fakeExecutor{result: ExecResult{ExitCode: 0}}
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: &fakeConfirmer{approved: true},
		Tools: &fakeSink{}, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "watch"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(executorFake.requests) != 1 {
		t.Fatalf("exec calls = %d, want 1 (the analysis follow must be rejected)", len(executorFake.requests))
	}
	if !executorFake.requests[0].Follow {
		t.Fatal("follow command did not set ExecRequest.Follow")
	}
	if executorFake.requests[0].Timeout != 10*time.Minute {
		t.Fatalf("follow timeout = %v, want 10m", executorFake.requests[0].Timeout)
	}
}

func TestAgentWithholdsFailedSensitiveOutput(t *testing.T) {
	// A Secret read can fail after the API server has already streamed the object (an
	// RBAC webhook, a partial watch). The failure path must apply the same withholding
	// rule as success: sensitive output never reaches the provider, whatever the exit.
	for _, mode := range []string{"analysis", "display"} {
		providerFake := &fakeProvider{responses: []provider.Response{
			{StopReason: "tool_use", Content: []provider.Block{
				{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
					Input: json.RawMessage(`{"command":"kubectl get secret db -o yaml","read_output":` + boolLiteral(mode == "analysis") + `}`)},
			}},
			{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "failed."}}},
		}}
		executorFake := &fakeExecutor{
			result: ExecResult{ExitCode: 1, StderrTail: "Error from server: pASSWORD=hunter2 partial"},
			output: "apiVersion: v1\ndata:\n  password: c2VjcmV0\nError from server",
		}
		if _, err := RunAgent(context.Background(), AgentConfig{
			Provider: providerFake, Executor: executorFake, Confirmer: &fakeConfirmer{approved: true},
			Tools: &fakeSink{}, Emit: func(Event) {},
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
		if strings.Contains(toolResult.Text, "c2VjcmV0") || strings.Contains(toolResult.Text, "hunter2") {
			t.Fatalf("%s mode leaked failed sensitive output: %q", mode, toolResult.Text)
		}
		if toolResult.Text == "" {
			t.Fatalf("%s mode produced an empty tool result", mode)
		}
	}
}

func boolLiteral(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func TestAgentReportsWhichLimitStoppedACommand(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl get pods","read_output":false}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "done"}}},
	}}
	// The sidecar names why it stopped on its exit event; that reason is what the card
	// shows. The old stderr prefix this test used was never written by the sidecar.
	executorFake := &fakeExecutor{result: ExecResult{ExitCode: -1, Reason: "idle"}}
	var events []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: &fakeConfirmer{approved: true},
		Tools: &fakeSink{}, Emit: func(e Event) { events = append(events, e) },
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "check"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	finished := false
	for _, event := range events {
		if event.Type == "command_finished" && strings.Contains(event.Reason, "idle") {
			finished = true
		}
	}
	if !finished {
		t.Fatalf("command_finished did not say why it stopped: %+v", events)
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

// Without a pod-exec policy the agent rejects exec and never asks the user to approve.
func TestAgentExecRejectedWithoutPolicy(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl exec -n next redis-master-0 -- redis-cli ping","read_output":true}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "Not allowed."}}},
	}}
	executorFake := &fakeExecutor{}
	confirmer := &fakeConfirmer{approved: true}
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: confirmer,
		Tools: &fakeSink{}, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "check redis"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(confirmer.calls) != 0 || len(executorFake.requests) != 0 {
		t.Fatalf("confirm calls = %d, exec calls = %d, want 0 and 0", len(confirmer.calls), len(executorFake.requests))
	}
	second := providerFake.requests[1]
	var toolResult string
	for _, block := range second.Messages[len(second.Messages)-1].Content {
		if block.Type == "tool_result" {
			toolResult = block.Text
		}
	}
	if !strings.Contains(toolResult, `command is not allowed`) {
		t.Fatalf("tool result = %q, want the rejected message", toolResult)
	}
}

// With the policy, exec is a mutation: it waits for the user's approval before running.
func TestAgentExecWithPolicyConfirmsThenRuns(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl exec -n next redis-master-0 -- redis-cli ping","read_output":true}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "PONG."}}},
	}}
	executorFake := &fakeExecutor{result: ExecResult{ExitCode: 0}}
	confirmer := &fakeConfirmer{approved: true}
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: confirmer,
		Policy: CommandPolicy{AllowPodExec: true},
		Tools:  &fakeSink{}, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "check redis"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(confirmer.calls) != 1 || len(executorFake.requests) != 1 {
		t.Fatalf("confirm calls = %d, exec calls = %d, want 1 and 1", len(confirmer.calls), len(executorFake.requests))
	}
	if confirmer.calls[0].Reason != "runs a command inside a pod" {
		t.Fatalf("confirm reason = %q", confirmer.calls[0].Reason)
	}
	if got := confirmer.calls[0].Argv; len(got) < 2 || got[0] != "kubectl" || got[1] != "exec" {
		t.Fatalf("confirm argv = %v", got)
	}
}

// A denied exec never reaches the executor.
func TestAgentExecWithPolicyDeniedDoesNotRun(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
				Input: json.RawMessage(`{"command":"kubectl exec -n next redis-master-0 -- redis-cli ping","read_output":true}`)},
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "Denied."}}},
	}}
	executorFake := &fakeExecutor{}
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: &fakeConfirmer{approved: false},
		Policy: CommandPolicy{AllowPodExec: true},
		Tools:  &fakeSink{}, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "check redis"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(executorFake.requests) != 0 {
		t.Fatalf("exec calls = %d, want 0", len(executorFake.requests))
	}
}

func TestAgentConfirmRequestCarriesSimilarityKey(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{{
			Type: "tool_call", ToolCallID: "c1", ToolName: "run_command",
			Input: json.RawMessage(`{"command":"kubectl delete pod web-0 -n default","read_output":false}`),
		}}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "done"}}},
	}}
	confirmer := &fakeConfirmer{approved: true}
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{result: ExecResult{ExitCode: 0}},
		Confirmer: confirmer, Tools: &fakeSink{}, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "delete pod"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(confirmer.calls) != 1 || confirmer.calls[0].SimilarityKey != "cmd:kubectl|delete|pod|default" {
		t.Fatalf("confirm calls = %+v", confirmer.calls)
	}
}
