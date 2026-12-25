package assistant

import (
	"context"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

type allowingMCPConfirmer struct {
	fakeMCPConfirmer
	allowed bool
}

func (a *allowingMCPConfirmer) Allowed(_ context.Context, _, _ string) bool { return a.allowed }

func TestRunMCPCallSkipsConfirmationWhenAllowed(t *testing.T) {
	confirmer := &allowingMCPConfirmer{allowed: true}
	sink := &fakeMCPSink{}
	caller := &fakeMCPCaller{result: MCPResult{Text: "ok"}}
	mcp := newTestMCPTool(caller, sink, confirmer, testMCPServer(false, false))
	fake := &fakeProvider{responses: []provider.Response{
		mcpCallTurn("c1", testMCPProviderName, `{}`),
		answerTurn("done"),
	}}
	var events []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: fake, System: "system", Messages: initialMessages(), MCP: mcp,
		Emit: func(e Event) { events = append(events, e) },
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(eventsOfType(events, "mcp_confirmation_required")) != 0 {
		t.Fatalf("unexpected mcp_confirmation_required: %+v", events)
	}
	if len(confirmer.calls) != 0 {
		t.Fatalf("Confirm called for an allowed call: %+v", confirmer.calls)
	}
	if len(caller.calls) != 1 {
		t.Fatalf("caller calls = %d, want 1", len(caller.calls))
	}
	if len(sink.records) != 1 || sink.records[0].autoRun {
		t.Fatalf("records = %+v, want one non-autoRun record", sink.records)
	}
	if len(sink.running) != 1 || sink.running[0] != "mcp-1" {
		t.Fatalf("MarkRunning calls = %v, want [mcp-1]", sink.running)
	}
	if len(eventsOfType(events, "mcp_call_started")) != 1 || len(eventsOfType(events, "mcp_call_finished")) != 1 {
		t.Fatalf("events = %+v", events)
	}
}
