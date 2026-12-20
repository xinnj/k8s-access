package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

const (
	testMCPServerName   = "support"
	testMCPToolName     = "ask_agent"
	testMCPProviderName = "mcp_support_ask_agent"
)

type fakeMCPCallRecord struct {
	server string
	tool   string
	input  json.RawMessage
}

type fakeMCPCaller struct {
	result    MCPResult
	err       error
	block     bool
	started   chan struct{}
	startOnce sync.Once
	calls     []fakeMCPCallRecord
}

func (f *fakeMCPCaller) Call(ctx context.Context, server, tool string, input json.RawMessage) (MCPResult, error) {
	f.calls = append(f.calls, fakeMCPCallRecord{
		server: server, tool: tool, input: append(json.RawMessage(nil), input...),
	})
	if f.block {
		if f.started != nil {
			f.startOnce.Do(func() { close(f.started) })
		}
		<-ctx.Done()
		return MCPResult{}, ctx.Err()
	}
	return f.result, f.err
}

type fakeMCPRecord struct {
	call    provider.Block
	server  string
	tool    string
	args    json.RawMessage
	autoRun bool
}

type fakeMCPFinish struct {
	id      string
	status  string
	isError bool
	output  string
	reason  string
	ctxErr  error
}

type fakeMCPSink struct {
	records  []fakeMCPRecord
	running  []string
	finishes []fakeMCPFinish
	trace    *[]string
}

func (f *fakeMCPSink) Record(_ context.Context, call provider.Block, server, tool string, args json.RawMessage, autoRun bool) (string, error) {
	f.records = append(f.records, fakeMCPRecord{
		call: call, server: server, tool: tool,
		args: append(json.RawMessage(nil), args...), autoRun: autoRun,
	})
	if f.trace != nil {
		*f.trace = append(*f.trace, "sink:record")
	}
	return fmt.Sprintf("mcp-%d", len(f.records)), nil
}

func (f *fakeMCPSink) MarkRunning(_ context.Context, id string) error {
	f.running = append(f.running, id)
	if f.trace != nil {
		*f.trace = append(*f.trace, "sink:mark_running")
	}
	return nil
}

func (f *fakeMCPSink) Finish(ctx context.Context, id, status string, isError bool, output, reason string) error {
	f.finishes = append(f.finishes, fakeMCPFinish{
		id: id, status: status, isError: isError, output: output, reason: reason, ctxErr: ctx.Err(),
	})
	if f.trace != nil {
		*f.trace = append(*f.trace, "sink:finish:"+status)
	}
	return nil
}

type fakeMCPConfirmer struct {
	approved  bool
	reason    string
	err       error
	block     bool
	started   chan struct{}
	startOnce sync.Once
	calls     []MCPConfirmRequest
	trace     *[]string
}

func (f *fakeMCPConfirmer) Confirm(ctx context.Context, req MCPConfirmRequest) (bool, string, error) {
	f.calls = append(f.calls, req)
	if f.trace != nil {
		*f.trace = append(*f.trace, "confirmer:confirm")
	}
	if f.block {
		if f.started != nil {
			f.startOnce.Do(func() { close(f.started) })
		}
		<-ctx.Done()
		return false, "", ctx.Err()
	}
	return f.approved, f.reason, f.err
}

func mcpCallTurn(id, toolName, input string) provider.Response {
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{{
			Type: "tool_call", ToolCallID: id, ToolName: toolName, Input: json.RawMessage(input),
		}},
	}
}

func testMCPServer(autoRun, readOnly bool) MCPServer {
	return MCPServer{
		Name: testMCPServerName, AutoRun: autoRun,
		Tools: []MCPServerTool{{
			ProviderName: testMCPProviderName,
			Name:         testMCPToolName,
			Description:  "Ask the support assistant",
			InputSchema:  json.RawMessage(`{"type":"object"}`),
			ReadOnly:     readOnly,
		}},
	}
}

func newTestMCPTool(caller MCPCaller, sink MCPSink, confirmer MCPConfirmer, server MCPServer) *MCPTool {
	return &MCPTool{
		ConversationID: "conv-1",
		Servers:        []MCPServer{server},
		Caller:         caller,
		Sink:           sink,
		Confirmer:      confirmer,
	}
}

func runAgentWithMCP(ctx context.Context, responses []provider.Response, mcp *MCPTool, executor Executor, emit func(Event)) (*fakeProvider, []provider.Message, error) {
	fake := &fakeProvider{responses: responses}
	if emit == nil {
		emit = func(Event) {}
	}
	added, err := RunAgent(ctx, AgentConfig{
		Provider: fake,
		System:   "system",
		Messages: initialMessages(),
		Executor: executor,
		MCP:      mcp,
		Emit:     emit,
	})
	return fake, added, err
}

func traceIndex(trace []string, want string) int {
	for i, entry := range trace {
		if entry == want {
			return i
		}
	}
	return -1
}

func TestRunAgentOffersMCPTools(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`)
	mcp := &MCPTool{
		ConversationID: "conv-1",
		Servers: []MCPServer{{
			Name: "support",
			Tools: []MCPServerTool{
				{ProviderName: "mcp_support_ask_agent", Name: "ask_agent", Description: "Ask the support assistant", InputSchema: schema},
				{ProviderName: "mcp_support_ping", Name: "ping", Description: ""},
			},
		}},
	}
	fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
		answerTurn("done"),
	}, mcp, nil, nil)
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	req := fake.requests[0]
	var ask, ping *provider.Tool
	for i := range req.Tools {
		switch req.Tools[i].Name {
		case "mcp_support_ask_agent":
			ask = &req.Tools[i]
		case "mcp_support_ping":
			ping = &req.Tools[i]
		}
	}
	if ask == nil {
		t.Fatalf("mcp_support_ask_agent not offered: %s", toolNames(req.Tools))
	}
	if ask.Description != "MCP server support: Ask the support assistant" {
		t.Fatalf("ask_agent description = %q", ask.Description)
	}
	if string(ask.InputSchema) != string(schema) {
		t.Fatalf("ask_agent schema = %s, want %s", ask.InputSchema, schema)
	}
	if ping == nil {
		t.Fatalf("mcp_support_ping not offered: %s", toolNames(req.Tools))
	}
	if ping.Description != "MCP server support tool ping" {
		t.Fatalf("ping description = %q", ping.Description)
	}
	if string(ping.InputSchema) != `{"type":"object"}` {
		t.Fatalf("ping schema = %s, want the default object schema", ping.InputSchema)
	}
}

func TestRunAgentMCPAutoRunCall(t *testing.T) {
	input := `{"query":"status"}`
	caller := &fakeMCPCaller{result: MCPResult{Text: "in_progress"}}
	sink := &fakeMCPSink{}
	confirmer := &fakeMCPConfirmer{approved: true}
	mcp := newTestMCPTool(caller, sink, confirmer, testMCPServer(true, false))
	var events []Event
	fake, added, err := runAgentWithMCP(context.Background(), []provider.Response{
		mcpCallTurn("c1", testMCPProviderName, input),
		answerTurn("The task is running."),
	}, mcp, nil, func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(confirmer.calls) != 0 {
		t.Fatalf("Confirm calls = %+v, want none", confirmer.calls)
	}
	if len(eventsOfType(events, "mcp_confirmation_required")) != 0 {
		t.Fatalf("unexpected mcp_confirmation_required: %+v", events)
	}
	if len(sink.records) != 1 {
		t.Fatalf("Record calls = %d, want 1", len(sink.records))
	}
	record := sink.records[0]
	if !record.autoRun || record.server != testMCPServerName || record.tool != testMCPToolName ||
		string(record.args) != input {
		t.Fatalf("Record = %+v", record)
	}
	if len(sink.running) != 0 {
		t.Fatalf("MarkRunning calls = %v, want none", sink.running)
	}
	started := eventsOfType(events, "mcp_call_started")
	finished := eventsOfType(events, "mcp_call_finished")
	if len(started) != 1 || len(finished) != 1 {
		t.Fatalf("started = %+v, finished = %+v", started, finished)
	}
	if indexOfEvent(events, "mcp_call_started") > indexOfEvent(events, "mcp_call_finished") {
		t.Fatalf("events out of order: %+v", events)
	}
	if started[0].ToolCallID != "c1" || started[0].MCPCallID != "mcp-1" ||
		started[0].Server != testMCPServerName || started[0].Tool != testMCPToolName ||
		started[0].Arguments != input {
		t.Fatalf("mcp_call_started = %+v", started[0])
	}
	if finished[0].ToolCallID != "c1" || finished[0].MCPCallID != "mcp-1" ||
		finished[0].Server != testMCPServerName || finished[0].Tool != testMCPToolName ||
		finished[0].Status != "finished" || finished[0].Output != "in_progress" || finished[0].IsError {
		t.Fatalf("mcp_call_finished = %+v", finished[0])
	}
	results := lastToolResults(fake.requests[1])
	if len(results) != 1 || results[0].Text != "in_progress" || results[0].IsError {
		t.Fatalf("tool results = %+v", results)
	}
	if len(sink.finishes) != 1 {
		t.Fatalf("Finish calls = %d, want 1", len(sink.finishes))
	}
	fin := sink.finishes[0]
	if fin.id != "mcp-1" || fin.status != "finished" || fin.isError || fin.output != "in_progress" ||
		fin.reason != "" || fin.ctxErr != nil {
		t.Fatalf("Finish = %+v", fin)
	}
	if len(caller.calls) != 1 || caller.calls[0].server != testMCPServerName ||
		caller.calls[0].tool != testMCPToolName || string(caller.calls[0].input) != input {
		t.Fatalf("Caller calls = %+v", caller.calls)
	}
	if len(added) == 0 {
		t.Fatal("no messages returned")
	}
	last := added[len(added)-1]
	if last.Role != "assistant" || len(last.Content) != 1 || last.Content[0].Text != "The task is running." {
		t.Fatalf("last returned message = %+v", last)
	}
}

func indexOfEvent(events []Event, eventType string) int {
	for i, event := range events {
		if event.Type == eventType {
			return i
		}
	}
	return -1
}

func TestRunAgentMCPReadOnlyBypassesConfirmation(t *testing.T) {
	caller := &fakeMCPCaller{result: MCPResult{Text: "ok"}}
	sink := &fakeMCPSink{}
	confirmer := &fakeMCPConfirmer{approved: false}
	mcp := newTestMCPTool(caller, sink, confirmer, testMCPServer(false, true))
	var events []Event
	fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
		mcpCallTurn("c1", testMCPProviderName, `{}`),
		answerTurn("done"),
	}, mcp, nil, func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(confirmer.calls) != 0 {
		t.Fatalf("Confirm calls = %+v, want none", confirmer.calls)
	}
	if len(eventsOfType(events, "mcp_confirmation_required")) != 0 {
		t.Fatalf("unexpected confirmation event: %+v", events)
	}
	if len(caller.calls) != 1 {
		t.Fatalf("Caller calls = %d, want 1", len(caller.calls))
	}
	if len(sink.records) != 1 || !sink.records[0].autoRun {
		t.Fatalf("Record calls = %+v, want autoRun=true", sink.records)
	}
	results := lastToolResults(fake.requests[1])
	if len(results) != 1 || results[0].Text != "ok" || results[0].IsError {
		t.Fatalf("tool results = %+v", results)
	}
}

func TestRunAgentMCPConfirmationApproveDenyExpire(t *testing.T) {
	input := `{"agent":"sre"}`

	t.Run("approve", func(t *testing.T) {
		var trace []string
		caller := &fakeMCPCaller{result: MCPResult{Text: "in_progress"}}
		sink := &fakeMCPSink{trace: &trace}
		confirmer := &fakeMCPConfirmer{approved: true, trace: &trace}
		mcp := newTestMCPTool(caller, sink, confirmer, testMCPServer(false, false))
		var events []Event
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", testMCPProviderName, input),
			answerTurn("done"),
		}, mcp, nil, func(event Event) {
			events = append(events, event)
			trace = append(trace, "event:"+event.Type)
		})
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(sink.records) != 1 || sink.records[0].autoRun {
			t.Fatalf("Record calls = %+v, want autoRun=false", sink.records)
		}
		if len(confirmer.calls) != 1 {
			t.Fatalf("Confirm calls = %d, want 1", len(confirmer.calls))
		}
		confirm := confirmer.calls[0]
		if confirm.CallID != "mcp-1" || confirm.ToolCallID != "c1" ||
			confirm.Server != testMCPServerName || confirm.Tool != testMCPToolName ||
			string(confirm.Arguments) != input {
			t.Fatalf("Confirm request = %+v", confirm)
		}
		required := eventsOfType(events, "mcp_confirmation_required")
		if len(required) != 1 {
			t.Fatalf("mcp_confirmation_required = %+v", required)
		}
		if required[0].ConversationID != "conv-1" || required[0].ToolCallID != "c1" ||
			required[0].MCPCallID != "mcp-1" || required[0].Server != testMCPServerName ||
			required[0].Tool != testMCPToolName || required[0].Arguments != input {
			t.Fatalf("mcp_confirmation_required = %+v", required[0])
		}
		started := eventsOfType(events, "mcp_call_started")
		finished := eventsOfType(events, "mcp_call_finished")
		if len(started) != 1 || len(finished) != 1 {
			t.Fatalf("started = %+v, finished = %+v", started, finished)
		}
		if len(sink.running) != 1 || sink.running[0] != "mcp-1" {
			t.Fatalf("MarkRunning calls = %v, want [mcp-1]", sink.running)
		}
		mark := traceIndex(trace, "sink:mark_running")
		start := traceIndex(trace, "event:mcp_call_started")
		if mark < 0 || start < 0 || mark > start {
			t.Fatalf("MarkRunning must run before mcp_call_started: trace = %v", trace)
		}
		confirmIndex := traceIndex(trace, "confirmer:confirm")
		requiredIndex := traceIndex(trace, "event:mcp_confirmation_required")
		if requiredIndex < 0 || confirmIndex < 0 || requiredIndex > confirmIndex {
			t.Fatalf("confirmation event must precede Confirm: trace = %v", trace)
		}
		if len(caller.calls) != 1 {
			t.Fatalf("Caller calls = %d, want 1", len(caller.calls))
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || results[0].Text != "in_progress" || results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(sink.finishes) != 1 || sink.finishes[0].status != "finished" {
			t.Fatalf("Finish calls = %+v", sink.finishes)
		}
	})

	for _, tc := range []struct {
		name   string
		reason string
	}{
		{name: "deny", reason: "denied"},
		{name: "expire", reason: "expired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := &fakeMCPCaller{result: MCPResult{Text: "should not run"}}
			sink := &fakeMCPSink{}
			confirmer := &fakeMCPConfirmer{approved: false, reason: tc.reason}
			mcp := newTestMCPTool(caller, sink, confirmer, testMCPServer(false, false))
			var events []Event
			fake, added, err := runAgentWithMCP(context.Background(), []provider.Response{
				mcpCallTurn("c1", testMCPProviderName, input),
				answerTurn("The user declined."),
			}, mcp, nil, func(event Event) { events = append(events, event) })
			if err != nil {
				t.Fatalf("RunAgent: %v", err)
			}
			if len(confirmer.calls) != 1 {
				t.Fatalf("Confirm calls = %d, want 1", len(confirmer.calls))
			}
			if len(caller.calls) != 0 {
				t.Fatalf("Caller calls = %d, want 0", len(caller.calls))
			}
			if len(sink.running) != 0 {
				t.Fatalf("MarkRunning calls = %v, want none", sink.running)
			}
			required := eventsOfType(events, "mcp_confirmation_required")
			if len(required) != 1 || required[0].ConversationID != "conv-1" ||
				required[0].MCPCallID != "mcp-1" || required[0].Arguments != input {
				t.Fatalf("mcp_confirmation_required = %+v", required)
			}
			if len(eventsOfType(events, "mcp_call_started")) != 0 {
				t.Fatalf("unexpected mcp_call_started: %+v", events)
			}
			finished := eventsOfType(events, "mcp_call_finished")
			if len(finished) != 1 {
				t.Fatalf("mcp_call_finished = %+v", finished)
			}
			if finished[0].ToolCallID != "c1" || finished[0].MCPCallID != "mcp-1" ||
				finished[0].Server != testMCPServerName || finished[0].Tool != testMCPToolName ||
				finished[0].Status != "denied" || finished[0].Reason != tc.reason || finished[0].IsError {
				t.Fatalf("mcp_call_finished = %+v", finished[0])
			}
			if len(sink.finishes) != 1 {
				t.Fatalf("Finish calls = %d, want 1", len(sink.finishes))
			}
			fin := sink.finishes[0]
			if fin.id != "mcp-1" || fin.status != "denied" || fin.isError || fin.output != "" ||
				fin.reason != tc.reason || fin.ctxErr != nil {
				t.Fatalf("Finish = %+v", fin)
			}
			results := lastToolResults(fake.requests[1])
			if len(results) != 1 || results[0].Text != "user denied" || !results[0].IsError {
				t.Fatalf("tool results = %+v", results)
			}
			last := added[len(added)-1]
			if last.Role != "assistant" || last.Content[0].Text != "The user declined." {
				t.Fatalf("run did not end with assistant prose: %+v", last)
			}
		})
	}

	t.Run("interrupted", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := make(chan struct{})
		caller := &fakeMCPCaller{result: MCPResult{Text: "should not run"}}
		sink := &fakeMCPSink{}
		confirmer := &fakeMCPConfirmer{block: true, started: started}
		mcp := newTestMCPTool(caller, sink, confirmer, testMCPServer(false, false))
		var events []Event
		type runResult struct {
			fake  *fakeProvider
			added []provider.Message
			err   error
		}
		done := make(chan runResult, 1)
		go func() {
			fake, added, err := runAgentWithMCP(ctx, []provider.Response{
				mcpCallTurn("c1", testMCPProviderName, input),
				answerTurn("Stopped."),
			}, mcp, nil, func(event Event) { events = append(events, event) })
			done <- runResult{fake: fake, added: added, err: err}
		}()
		<-started
		cancel()
		result := <-done
		if result.err != nil {
			t.Fatalf("RunAgent: %v", result.err)
		}
		if len(caller.calls) != 0 {
			t.Fatalf("Caller calls = %d, want 0", len(caller.calls))
		}
		if len(sink.running) != 0 {
			t.Fatalf("MarkRunning calls = %v, want none", sink.running)
		}
		if len(eventsOfType(events, "mcp_call_started")) != 0 {
			t.Fatalf("unexpected mcp_call_started: %+v", events)
		}
		finished := eventsOfType(events, "mcp_call_finished")
		if len(finished) != 1 || finished[0].Status != "interrupted" ||
			finished[0].ToolCallID != "c1" || finished[0].MCPCallID != "mcp-1" {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		if len(sink.finishes) != 1 {
			t.Fatalf("Finish calls = %d, want 1", len(sink.finishes))
		}
		fin := sink.finishes[0]
		if fin.id != "mcp-1" || fin.status != "interrupted" || fin.isError || fin.ctxErr != nil {
			t.Fatalf("Finish = %+v", fin)
		}
		results := lastToolResults(result.fake.requests[1])
		if len(results) != 1 || results[0].Text != "tool call interrupted" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
	})
}

// cancelOnMarkRunningSink cancels the run context inside MarkRunning, so a
// Stop lands between the user's approval and the row entering running.
type cancelOnMarkRunningSink struct {
	*fakeMCPSink
	cancel context.CancelFunc
}

func (s *cancelOnMarkRunningSink) MarkRunning(ctx context.Context, _ string) error {
	s.cancel()
	return ctx.Err()
}

func TestRunAgentMCPCanceledBeforeMarkRunningIsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	caller := &fakeMCPCaller{result: MCPResult{Text: "should not run"}}
	base := &fakeMCPSink{}
	sink := &cancelOnMarkRunningSink{fakeMCPSink: base, cancel: cancel}
	confirmer := &fakeMCPConfirmer{approved: true}
	mcp := newTestMCPTool(caller, sink, confirmer, testMCPServer(false, false))
	var events []Event
	fake, _, err := runAgentWithMCP(ctx, []provider.Response{
		mcpCallTurn("c1", testMCPProviderName, `{}`),
		answerTurn("Stopped."),
	}, mcp, nil, func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(caller.calls) != 0 {
		t.Fatalf("Caller calls = %d, want 0", len(caller.calls))
	}
	if len(eventsOfType(events, "mcp_call_started")) != 0 {
		t.Fatalf("unexpected mcp_call_started: %+v", events)
	}
	finished := eventsOfType(events, "mcp_call_finished")
	if len(finished) != 1 || finished[0].Status != "interrupted" || finished[0].ToolCallID != "c1" ||
		finished[0].MCPCallID != "mcp-1" || finished[0].Reason != mcpInterruptedReason {
		t.Fatalf("mcp_call_finished = %+v", finished)
	}
	if len(base.finishes) != 1 {
		t.Fatalf("Finish calls = %d, want 1", len(base.finishes))
	}
	fin := base.finishes[0]
	if fin.id != "mcp-1" || fin.status != "interrupted" || fin.isError || fin.output != "" ||
		fin.reason != mcpInterruptedReason || fin.ctxErr != nil {
		t.Fatalf("Finish = %+v", fin)
	}
	results := lastToolResults(fake.requests[1])
	if len(results) != 1 || results[0].Text != "tool call interrupted" || !results[0].IsError {
		t.Fatalf("tool results = %+v", results)
	}
}

func TestRunAgentMCPCallerErrorAndInterrupted(t *testing.T) {
	t.Run("error", func(t *testing.T) {
		caller := &fakeMCPCaller{err: errors.New("boom")}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, &fakeMCPConfirmer{approved: true}, testMCPServer(true, false))
		var events []Event
		fake, added, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", testMCPProviderName, `{}`),
			answerTurn("The MCP server failed."),
		}, mcp, nil, func(event Event) { events = append(events, event) })
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(sink.finishes) != 1 {
			t.Fatalf("Finish calls = %d, want 1", len(sink.finishes))
		}
		fin := sink.finishes[0]
		if fin.status != "failed" || !fin.isError || fin.output != "" || fin.reason != "boom" {
			t.Fatalf("Finish = %+v", fin)
		}
		finished := eventsOfType(events, "mcp_call_finished")
		if len(finished) != 1 || finished[0].Status != "failed" || !finished[0].IsError ||
			finished[0].Reason != "boom" || finished[0].Output != "" {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || results[0].Text != "MCP server support failed: boom" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		last := added[len(added)-1]
		if last.Role != "assistant" || last.Content[0].Text != "The MCP server failed." {
			t.Fatalf("run did not end with assistant prose: %+v", last)
		}
	})

	t.Run("long error capped", func(t *testing.T) {
		long := strings.Repeat("x", 3*mcpReasonCap)
		caller := &fakeMCPCaller{err: errors.New(long)}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, nil, testMCPServer(true, false))
		var events []Event
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", testMCPProviderName, `{}`),
			answerTurn("failed"),
		}, mcp, nil, func(event Event) { events = append(events, event) })
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		fin := sink.finishes[0]
		if len(fin.reason) > mcpReasonCap {
			t.Fatalf("reason length = %d, want <= %d", len(fin.reason), mcpReasonCap)
		}
		finished := eventsOfType(events, "mcp_call_finished")
		if len(finished) != 1 || len(finished[0].Reason) > mcpReasonCap {
			t.Fatalf("mcp_call_finished reason not capped: %+v", finished)
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || results[0].Text != "MCP server support failed: "+fin.reason ||
			len(results[0].Text) > len("MCP server support failed: ")+mcpReasonCap {
			t.Fatalf("tool results = %+v", results)
		}
	})

	t.Run("interrupted", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := make(chan struct{})
		caller := &fakeMCPCaller{block: true, started: started}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, nil, testMCPServer(true, false))
		var events []Event
		type runResult struct {
			fake *fakeProvider
			err  error
		}
		done := make(chan runResult, 1)
		go func() {
			fake, _, err := runAgentWithMCP(ctx, []provider.Response{
				mcpCallTurn("c1", testMCPProviderName, `{}`),
				answerTurn("Stopped."),
			}, mcp, nil, func(event Event) { events = append(events, event) })
			done <- runResult{fake: fake, err: err}
		}()
		<-started
		cancel()
		result := <-done
		if result.err != nil {
			t.Fatalf("RunAgent: %v", result.err)
		}
		if len(caller.calls) != 1 {
			t.Fatalf("Caller calls = %d, want 1", len(caller.calls))
		}
		if len(sink.finishes) != 1 {
			t.Fatalf("Finish calls = %d, want 1", len(sink.finishes))
		}
		fin := sink.finishes[0]
		if fin.status != "interrupted" || fin.isError || fin.ctxErr != nil {
			t.Fatalf("Finish = %+v", fin)
		}
		finished := eventsOfType(events, "mcp_call_finished")
		if len(finished) != 1 || finished[0].Status != "interrupted" {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		results := lastToolResults(result.fake.requests[1])
		if len(results) != 1 || results[0].Text != "tool call interrupted" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
	})
}

func TestRunAgentMCPOutputCapsAndErrorResult(t *testing.T) {
	t.Run("caps large output", func(t *testing.T) {
		big := strings.Repeat("a", 300*1024)
		caller := &fakeMCPCaller{result: MCPResult{Text: big}}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, nil, testMCPServer(true, false))
		var events []Event
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", testMCPProviderName, `{}`),
			answerTurn("done"),
		}, mcp, nil, func(event Event) { events = append(events, event) })
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(sink.finishes) != 1 {
			t.Fatalf("Finish calls = %d, want 1", len(sink.finishes))
		}
		fin := sink.finishes[0]
		if len(fin.output) > mcpStoredOutputCap {
			t.Fatalf("stored output length = %d, want <= %d", len(fin.output), mcpStoredOutputCap)
		}
		if !strings.HasSuffix(fin.output, "[output truncated]") {
			t.Fatalf("stored output does not end with truncation marker: %q", fin.output[len(fin.output)-40:])
		}
		finished := eventsOfType(events, "mcp_call_finished")
		if len(finished) != 1 || len(finished[0].Output) > mcpLiveOutputCap {
			t.Fatalf("mcp_call_finished output length = %d, want <= %d",
				len(finished[0].Output), mcpLiveOutputCap)
		}
		if !strings.HasSuffix(finished[0].Output, "[output truncated]") {
			t.Fatal("event output does not end with truncation marker")
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(results[0].Text) > mcpModelHeadBytes+mcpModelTailBytes+128 {
			t.Fatalf("model copy length = %d, want head+tail plus marker", len(results[0].Text))
		}
		tail := fin.output[len(fin.output)-mcpModelTailBytes:]
		if !strings.HasPrefix(results[0].Text, fin.output[:mcpModelHeadBytes]) ||
			!strings.HasSuffix(results[0].Text, tail) ||
			!strings.Contains(results[0].Text, "truncated") {
			t.Fatal("model copy is not a head+tail excerpt")
		}
	})

	t.Run("error result", func(t *testing.T) {
		caller := &fakeMCPCaller{result: MCPResult{Text: "bad", IsError: true}}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, nil, testMCPServer(true, false))
		var events []Event
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", testMCPProviderName, `{}`),
			answerTurn("done"),
		}, mcp, nil, func(event Event) { events = append(events, event) })
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		fin := sink.finishes[0]
		if fin.status != "finished" || !fin.isError || fin.output != "bad" {
			t.Fatalf("Finish = %+v", fin)
		}
		finished := eventsOfType(events, "mcp_call_finished")
		if len(finished) != 1 || !finished[0].IsError || finished[0].Status != "finished" ||
			finished[0].Output != "bad" {
			t.Fatalf("mcp_call_finished = %+v", finished)
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || !results[0].IsError || results[0].Text != "bad" {
			t.Fatalf("tool results = %+v", results)
		}
	})
}

func TestCapMCPOutputIsRuneSafe(t *testing.T) {
	text := strings.Repeat("界", 100000) // 300000 bytes, above the 256 KiB cap
	out := capMCPOutput(text, mcpStoredOutputCap)
	if len(out) > mcpStoredOutputCap {
		t.Fatalf("length = %d, want <= %d", len(out), mcpStoredOutputCap)
	}
	if !utf8.ValidString(out) {
		t.Fatal("capped output is not valid UTF-8")
	}
	if !strings.HasSuffix(out, "[output truncated]") {
		t.Fatal("capped output missing truncation marker")
	}
	if got := capMCPOutput("ok", mcpStoredOutputCap); got != "ok" {
		t.Fatalf("short output changed: %q", got)
	}
}

func TestRunAgentMCPCapsUnknownAndInvalidInput(t *testing.T) {
	t.Run("call limit", func(t *testing.T) {
		content := make([]provider.Block, 0, 21)
		for i := 0; i < 21; i++ {
			content = append(content, provider.Block{
				Type: "tool_call", ToolCallID: fmt.Sprintf("c%d", i+1),
				ToolName: testMCPProviderName, Input: json.RawMessage(`{}`),
			})
		}
		caller := &fakeMCPCaller{result: MCPResult{Text: "ok"}}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, nil, testMCPServer(true, false))
		executor := &fakeExecutor{}
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			{StopReason: "tool_use", Content: content},
			answerTurn("done"),
		}, mcp, executor, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(caller.calls) != 20 {
			t.Fatalf("Caller calls = %d, want 20", len(caller.calls))
		}
		if len(sink.records) != 20 {
			t.Fatalf("Record calls = %d, want 20", len(sink.records))
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 21 {
			t.Fatalf("tool results = %d, want 21", len(results))
		}
		for i := 0; i < 20; i++ {
			if results[i].Text != "ok" || results[i].IsError {
				t.Fatalf("result %d = %+v", i, results[i])
			}
		}
		if results[20].Text != "MCP tool call limit reached for this run (20 calls)" || !results[20].IsError {
			t.Fatalf("21st result = %+v", results[20])
		}
		if len(executor.requests) != 0 {
			t.Fatalf("executor requests = %d, want 0", len(executor.requests))
		}
	})

	t.Run("unknown tool", func(t *testing.T) {
		caller := &fakeMCPCaller{result: MCPResult{Text: "should not run"}}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, nil, testMCPServer(true, false))
		executor := &fakeExecutor{}
		var events []Event
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", "mcp_other_tool", `{}`),
			answerTurn("done"),
		}, mcp, executor, func(event Event) { events = append(events, event) })
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 ||
			results[0].Text != "this MCP tool is not available for this conversation" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(caller.calls) != 0 || len(sink.records) != 0 || len(executor.requests) != 0 {
			t.Fatalf("caller = %d, rows = %d, executor = %d, want all 0",
				len(caller.calls), len(sink.records), len(executor.requests))
		}
		if len(eventsOfType(events, "mcp_call_started")) != 0 {
			t.Fatalf("unexpected mcp_call_started: %+v", events)
		}
	})

	t.Run("unknown tool without MCP", func(t *testing.T) {
		executor := &fakeExecutor{}
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", "mcp_other_tool", `{}`),
			answerTurn("done"),
		}, nil, executor, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 ||
			results[0].Text != "this MCP tool is not available for this conversation" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(executor.requests) != 0 {
			t.Fatalf("executor requests = %d, want 0", len(executor.requests))
		}
	})

	t.Run("invalid input", func(t *testing.T) {
		caller := &fakeMCPCaller{result: MCPResult{Text: "should not run"}}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, nil, testMCPServer(true, false))
		var events []Event
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", testMCPProviderName, `[]`),
			answerTurn("done"),
		}, mcp, nil, func(event Event) { events = append(events, event) })
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || results[0].Text != "invalid MCP tool input" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(caller.calls) != 0 || len(sink.records) != 0 {
			t.Fatalf("caller = %d, rows = %d, want 0", len(caller.calls), len(sink.records))
		}
		if len(eventsOfType(events, "mcp_call_started")) != 0 {
			t.Fatalf("unexpected event for invalid input: %+v", events)
		}
	})

	t.Run("arguments too large", func(t *testing.T) {
		raw, err := json.Marshal(map[string]string{"data": strings.Repeat("a", maxMCPArgumentsBytes)})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if len(raw) <= maxMCPArgumentsBytes {
			t.Fatalf("test input length = %d, want > %d", len(raw), maxMCPArgumentsBytes)
		}
		caller := &fakeMCPCaller{result: MCPResult{Text: "should not run"}}
		sink := &fakeMCPSink{}
		mcp := newTestMCPTool(caller, sink, nil, testMCPServer(true, false))
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			mcpCallTurn("c1", testMCPProviderName, string(raw)),
			answerTurn("done"),
		}, mcp, nil, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 ||
			results[0].Text != "MCP tool arguments are too large (max 128 KiB)" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(caller.calls) != 0 || len(sink.records) != 0 {
			t.Fatalf("caller = %d, rows = %d, want 0", len(caller.calls), len(sink.records))
		}
	})
}
