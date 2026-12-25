package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

func TestTurnBudget(t *testing.T) {
	cases := []struct {
		name       string
		configured int
		mcpOffered bool
		want       int
	}{
		{"default without MCP", 0, false, DefaultMaxTurns},
		{"default with MCP", 0, true, MaxTurnsWithMCP},
		{"configured wins without MCP", 5, false, 5},
		{"configured wins with MCP", 5, true, 5},
		{"negative configured uses default", -1, false, DefaultMaxTurns},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TurnBudget(tc.configured, tc.mcpOffered); got != tc.want {
				t.Fatalf("TurnBudget(%d, %v) = %d, want %d", tc.configured, tc.mcpOffered, got, tc.want)
			}
		})
	}
}

func readCommandTurn(id string) provider.Response {
	input, _ := json.Marshal(map[string]any{
		"command": "kubectl get pods", "read_output": true, "purpose": "check",
	})
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{{
			Type: "tool_call", ToolCallID: id, ToolName: "run_command", Input: input,
		}},
	}
}

// Hitting the cap leaves the user with the tool results and no answer. The run ends
// with an explicit notice naming the budget instead of a silent stop.
func TestRunAgentTurnLimitAddsNotice(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		readCommandTurn("c1"), readCommandTurn("c2"),
	}}
	executorFake := &fakeExecutor{result: ExecResult{ExitCode: 0}}
	var events []Event
	added, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Tools: &fakeSink{},
		MaxTurns: 2, Emit: func(e Event) { events = append(events, e) },
		Messages: initialMessages(),
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(providerFake.requests) != 2 {
		t.Fatalf("provider calls = %d, want 2", len(providerFake.requests))
	}
	if len(executorFake.requests) != 2 {
		t.Fatalf("executor calls = %d, want 2", len(executorFake.requests))
	}
	last := added[len(added)-1]
	if last.Role != "assistant" || len(last.Content) != 1 || last.Content[0].Type != "text" {
		t.Fatalf("last added message = %+v, want an assistant text notice", last)
	}
	if !strings.Contains(last.Content[0].Text, "2 tool turns") {
		t.Fatalf("notice = %q, want the turn budget named", last.Content[0].Text)
	}
	delta, finished := "", false
	for _, event := range events {
		if event.Type == "text_delta" && strings.Contains(event.Text, "2 tool turns") {
			delta = event.Text
		}
		if event.Type == "run_finished" {
			finished = true
		}
	}
	if delta == "" {
		t.Fatalf("no text_delta notice emitted: %+v", events)
	}
	if !finished {
		t.Fatal("run_finished not emitted")
	}
}

// A normal finish does not add the turn-limit notice.
func TestRunAgentFinishesWithoutTurnLimitNotice(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		readCommandTurn("c1"), answerTurn("done"),
	}}
	var events []Event
	added, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{result: ExecResult{ExitCode: 0}},
		Tools: &fakeSink{}, MaxTurns: 2,
		Emit:     func(e Event) { events = append(events, e) },
		Messages: initialMessages(),
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	for _, event := range events {
		if event.Type == "text_delta" && strings.Contains(event.Text, "tool turns") {
			t.Fatalf("normal finish emitted a turn-limit notice: %q", event.Text)
		}
	}
	if len(added) != 3 {
		t.Fatalf("added messages = %d, want 3: %+v", len(added), added)
	}
	last := added[len(added)-1]
	if last.Role != "assistant" || len(last.Content) != 1 || last.Content[0].Text != "done" {
		t.Fatalf("last added message = %+v, want the model's answer", last)
	}
}
