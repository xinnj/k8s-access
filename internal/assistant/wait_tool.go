package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

const (
	WaitToolName        = "wait"
	maxWaitSeconds      = 60
	defaultMaxWaits     = 10
	defaultMaxWaitTotal = 5 * time.Minute
	maxTurnsWithMCP     = 20
)

const waitInvalidInput = "invalid wait input: seconds must be between 1 and 60"

// waitState tracks the waits of one run against the per-run caps.
type waitState struct {
	waits  int
	waited time.Duration
}

func waitToolDefinition() provider.Tool {
	return provider.Tool{
		Name: WaitToolName,
		Description: "Pause between calls to an asynchronous MCP tool (for example checking " +
			"a task status). Only use between polls, not to delay answering the user.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"seconds":{"type":"integer","minimum":1,"maximum":60,"description":"Seconds to wait (1-60)"}},"required":["seconds"],"additionalProperties":false}`),
	}
}

func runWait(ctx context.Context, cfg AgentConfig, call provider.Block, state *waitState, emit func(Event)) provider.Block {
	if cfg.MCP == nil {
		return toolResult(call.ToolCallID, "wait is not available in this run", true)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(call.Input, &object); err != nil || len(object) != 1 {
		return toolResult(call.ToolCallID, waitInvalidInput, true)
	}
	rawSeconds, ok := object["seconds"]
	if !ok {
		return toolResult(call.ToolCallID, waitInvalidInput, true)
	}
	var seconds int
	if err := json.Unmarshal(rawSeconds, &seconds); err != nil || seconds < 1 || seconds > maxWaitSeconds {
		return toolResult(call.ToolCallID, waitInvalidInput, true)
	}

	maxWaits := cfg.MCP.MaxWaits
	if maxWaits <= 0 {
		maxWaits = defaultMaxWaits
	}
	maxWait := cfg.MCP.MaxWait
	if maxWait <= 0 {
		maxWait = defaultMaxWaitTotal
	}
	state.waits++
	if state.waits > maxWaits {
		return toolResult(call.ToolCallID,
			fmt.Sprintf("wait limit reached for this run (%d waits)", maxWaits), true)
	}
	requested := time.Duration(seconds) * time.Second
	if state.waited+requested > maxWait {
		return toolResult(call.ToolCallID, "total wait limit reached for this run", true)
	}

	start := time.Now()
	timer := time.NewTimer(requested)
	defer timer.Stop()
	select {
	case <-timer.C:
		state.waited += requested
		emit(Event{Type: "wait_finished", ToolCallID: call.ToolCallID, Seconds: seconds, Status: "finished"})
		return toolResult(call.ToolCallID, fmt.Sprintf("waited %d seconds", seconds), false)
	case <-ctx.Done():
		elapsed := time.Since(start)
		state.waited += elapsed
		emit(Event{
			Type: "wait_finished", ToolCallID: call.ToolCallID,
			Seconds: int(elapsed / time.Second), Status: "interrupted",
		})
		return toolResult(call.ToolCallID, "wait interrupted", true)
	}
}
