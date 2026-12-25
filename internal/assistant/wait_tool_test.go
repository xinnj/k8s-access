package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

const waitToolSchema = `{"type":"object","properties":{"seconds":{"type":"integer","minimum":1,"maximum":60,"description":"Seconds to wait (1-60)"}},"required":["seconds"],"additionalProperties":false}`

func waitTurn(id, input string) provider.Response {
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{{
			Type: "tool_call", ToolCallID: id, ToolName: WaitToolName, Input: json.RawMessage(input),
		}},
	}
}

func TestWaitOfferedOnlyWithMCPTools(t *testing.T) {
	t.Run("without MCP", func(t *testing.T) {
		executor := &fakeExecutor{}
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			waitTurn("c1", `{"seconds":1}`),
			answerTurn("done"),
		}, nil, executor, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if hasTool(fake.requests[0], WaitToolName) {
			t.Fatalf("wait tool offered without MCP: %s", toolNames(fake.requests[0].Tools))
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || results[0].Text != "wait is not available in this run" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(executor.requests) != 0 {
			t.Fatalf("executor requests = %d, want 0", len(executor.requests))
		}
	})

	t.Run("MCP with no tools", func(t *testing.T) {
		executor := &fakeExecutor{}
		mcp := &MCPTool{Servers: []MCPServer{{Name: "empty"}}}
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			waitTurn("c1", `{"seconds":1}`),
			answerTurn("done"),
		}, mcp, executor, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if hasTool(fake.requests[0], WaitToolName) {
			t.Fatalf("wait tool offered with no MCP tools: %s", toolNames(fake.requests[0].Tools))
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || results[0].Text != "wait is not available in this run" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(executor.requests) != 0 {
			t.Fatalf("executor requests = %d, want 0", len(executor.requests))
		}
	})

	t.Run("with MCP", func(t *testing.T) {
		mcp := newTestMCPTool(&fakeMCPCaller{result: MCPResult{Text: "ok"}}, &fakeMCPSink{}, nil, testMCPServer(true, false))
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			answerTurn("done"),
		}, mcp, nil, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		var wait *provider.Tool
		for i := range fake.requests[0].Tools {
			if fake.requests[0].Tools[i].Name == WaitToolName {
				wait = &fake.requests[0].Tools[i]
			}
		}
		if wait == nil {
			t.Fatalf("wait not offered with MCP: %s", toolNames(fake.requests[0].Tools))
		}
		wantDescription := "Pause between calls to an asynchronous MCP tool (for example checking a task status). Only use between polls, not to delay answering the user."
		if wait.Description != wantDescription {
			t.Fatalf("wait description = %q, want %q", wait.Description, wantDescription)
		}
		if string(wait.InputSchema) != waitToolSchema {
			t.Fatalf("wait schema = %s, want %s", wait.InputSchema, waitToolSchema)
		}
	})
}

func TestWaitOfferedBeforeMCPTools(t *testing.T) {
	mcp := newTestMCPTool(&fakeMCPCaller{result: MCPResult{Text: "ok"}}, &fakeMCPSink{}, nil, testMCPServer(true, false))
	fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
		answerTurn("done"),
	}, mcp, nil, nil)
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if got := toolNames(fake.requests[0].Tools); got != "run_command,wait,"+testMCPProviderName {
		t.Fatalf("tools = %s, want wait before the MCP tools", got)
	}
}

func TestRunAgentWaitSuccessAndEvent(t *testing.T) {
	mcp := newTestMCPTool(nil, nil, nil, testMCPServer(true, false))
	var events []Event
	start := time.Now()
	fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
		waitTurn("c1", `{"seconds":1}`),
		answerTurn("done"),
	}, mcp, nil, func(event Event) { events = append(events, event) })
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if elapsed < time.Second {
		t.Fatalf("elapsed = %v, want >= 1s", elapsed)
	}
	finished := eventsOfType(events, "wait_finished")
	if len(finished) != 1 {
		t.Fatalf("wait_finished = %+v", finished)
	}
	if finished[0].ToolCallID != "c1" || finished[0].Seconds != 1 || finished[0].Status != "finished" {
		t.Fatalf("wait_finished = %+v", finished[0])
	}
	results := lastToolResults(fake.requests[1])
	if len(results) != 1 || results[0].Text != "waited 1 seconds" || results[0].IsError {
		t.Fatalf("tool results = %+v", results)
	}
}

func TestWaitRejectsBadInput(t *testing.T) {
	inputs := []string{
		`{}`,
		`{"seconds":0}`,
		`{"seconds":61}`,
		`{"seconds":"10"}`,
		`{"seconds":1,"extra":true}`,
		`{"seconds":1.5}`,
		`null`,
		`[]`,
	}
	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			mcp := newTestMCPTool(nil, nil, nil, testMCPServer(true, false))
			var events []Event
			fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
				waitTurn("c1", input),
				answerTurn("done"),
			}, mcp, nil, func(event Event) { events = append(events, event) })
			if err != nil {
				t.Fatalf("RunAgent: %v", err)
			}
			results := lastToolResults(fake.requests[1])
			if len(results) != 1 ||
				results[0].Text != "invalid wait input: seconds must be between 1 and 60" ||
				!results[0].IsError {
				t.Fatalf("tool results = %+v", results)
			}
			if len(eventsOfType(events, "wait_finished")) != 0 {
				t.Fatalf("unexpected wait_finished for invalid input: %+v", events)
			}
		})
	}
}

func TestWaitCaps(t *testing.T) {
	t.Run("max waits", func(t *testing.T) {
		mcp := newTestMCPTool(nil, nil, nil, testMCPServer(true, false))
		mcp.MaxWaits = 2
		var events []Event
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			waitTurn("c1", `{"seconds":1}`),
			waitTurn("c2", `{"seconds":1}`),
			waitTurn("c3", `{"seconds":1}`),
			answerTurn("done"),
		}, mcp, nil, func(event Event) { events = append(events, event) })
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		for i, id := range []string{"c1", "c2"} {
			results := lastToolResults(fake.requests[i+1])
			if len(results) != 1 || results[0].Text != "waited 1 seconds" || results[0].IsError {
				t.Fatalf("result for %s = %+v", id, results)
			}
		}
		results := lastToolResults(fake.requests[3])
		if len(results) != 1 ||
			results[0].Text != "wait limit reached for this run (2 waits)" || !results[0].IsError {
			t.Fatalf("third result = %+v", results)
		}
		if finished := eventsOfType(events, "wait_finished"); len(finished) != 2 {
			t.Fatalf("wait_finished = %+v, want 2", finished)
		}
	})

	t.Run("max total wait", func(t *testing.T) {
		mcp := newTestMCPTool(nil, nil, nil, testMCPServer(true, false))
		mcp.MaxWait = time.Second
		var events []Event
		start := time.Now()
		fake, _, err := runAgentWithMCP(context.Background(), []provider.Response{
			waitTurn("c1", `{"seconds":2}`),
			answerTurn("done"),
		}, mcp, nil, func(event Event) { events = append(events, event) })
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if elapsed >= time.Second {
			t.Fatalf("wait slept before rejecting: %v", elapsed)
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || results[0].Text != "total wait limit reached for this run" || !results[0].IsError {
			t.Fatalf("tool results = %+v", results)
		}
		if len(eventsOfType(events, "wait_finished")) != 0 {
			t.Fatalf("unexpected wait_finished: %+v", events)
		}
	})
}

func TestWaitCancelledByStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mcp := newTestMCPTool(nil, nil, nil, testMCPServer(true, false))
	var events []Event
	type runResult struct {
		fake *fakeProvider
		err  error
	}
	done := make(chan runResult, 1)
	start := time.Now()
	go func() {
		fake, _, err := runAgentWithMCP(ctx, []provider.Response{
			waitTurn("c1", `{"seconds":60}`),
			answerTurn("Stopped."),
		}, mcp, nil, func(event Event) { events = append(events, event) })
		done <- runResult{fake: fake, err: err}
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	result := <-done
	elapsed := time.Since(start)
	if result.err != nil {
		t.Fatalf("RunAgent: %v", result.err)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("wait did not stop promptly: %v", elapsed)
	}
	finished := eventsOfType(events, "wait_finished")
	if len(finished) != 1 {
		t.Fatalf("wait_finished = %+v", finished)
	}
	if finished[0].ToolCallID != "c1" || finished[0].Status != "interrupted" || finished[0].Seconds != 0 {
		t.Fatalf("wait_finished = %+v", finished[0])
	}
	results := lastToolResults(result.fake.requests[1])
	if len(results) != 1 || results[0].Text != "wait interrupted" || !results[0].IsError {
		t.Fatalf("tool results = %+v", results)
	}
}

func TestRunAgentMaxTurnsWithMCP(t *testing.T) {
	responses := func() []provider.Response {
		list := make([]provider.Response, MaxTurnsWithMCP)
		for i := range list {
			list[i] = provider.Response{
				StopReason: "tool_use",
				Content: []provider.Block{{
					Type: "tool_call", ToolCallID: fmt.Sprintf("c%d", i+1), ToolName: "run_command",
					Input: json.RawMessage(`{"command":"kubectl get pods","read_output":true}`),
				}},
			}
		}
		return list
	}

	t.Run("with MCP", func(t *testing.T) {
		mcp := newTestMCPTool(nil, nil, nil, testMCPServer(true, false))
		fake, _, err := runAgentWithMCP(context.Background(), responses(), mcp,
			&fakeExecutor{result: ExecResult{ExitCode: 0}}, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(fake.requests) != MaxTurnsWithMCP {
			t.Fatalf("provider calls = %d, want %d", len(fake.requests), MaxTurnsWithMCP)
		}
	})

	t.Run("without MCP", func(t *testing.T) {
		fake, _, err := runAgentWithMCP(context.Background(), responses(), nil,
			&fakeExecutor{result: ExecResult{ExitCode: 0}}, nil)
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(fake.requests) != DefaultMaxTurns {
			t.Fatalf("provider calls = %d, want %d", len(fake.requests), DefaultMaxTurns)
		}
	})

	t.Run("explicit MaxTurns wins", func(t *testing.T) {
		mcp := newTestMCPTool(nil, nil, nil, testMCPServer(true, false))
		fake := &fakeProvider{responses: responses()}
		_, err := RunAgent(context.Background(), AgentConfig{
			Provider: fake, System: "system", Messages: initialMessages(),
			Executor: &fakeExecutor{result: ExecResult{ExitCode: 0}}, MCP: mcp, MaxTurns: 3,
		})
		if err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(fake.requests) != 3 {
			t.Fatalf("provider calls = %d, want 3", len(fake.requests))
		}
	})
}
