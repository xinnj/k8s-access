package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

const (
	MCPToolPrefix        = "mcp_"
	defaultMaxMCPCalls   = 20
	maxMCPArgumentsBytes = 128 * 1024
	mcpStoredOutputCap   = 256 * 1024
	mcpLiveOutputCap     = 64 * 1024
	mcpModelHeadBytes    = 16 * 1024
	mcpModelTailBytes    = 16 * 1024
	mcpReasonCap         = 1024
)

const (
	mcpOutputTruncatedMarker = "\n[output truncated]"
	mcpInterruptedReason     = "interrupted by the user"
)

// MCPServerTool is one cached tool of an effective MCP server.
type MCPServerTool struct {
	ProviderName string
	Name         string
	Description  string
	InputSchema  json.RawMessage
	ReadOnly     bool
}

// MCPServer is one effective MCP server offered to a run.
type MCPServer struct {
	Name        string
	Description string
	AutoRun     bool
	Tools       []MCPServerTool
}

// MCPResult is the flattened result of one MCP tool call.
type MCPResult struct {
	Text    string
	IsError bool
}

// MCPCaller calls one tool on one MCP server. server and tool are the original
// MCP names, not the provider-prefixed tool name.
type MCPCaller interface {
	Call(ctx context.Context, server, tool string, input json.RawMessage) (MCPResult, error)
}

// MCPSink stores one assistant_mcp_calls row per call.
type MCPSink interface {
	Record(ctx context.Context, call provider.Block, server, tool string, args json.RawMessage, autoRun bool) (id string, err error)
	MarkRunning(ctx context.Context, id string) error
	Finish(ctx context.Context, id, status string, isError bool, output, reason string) error
}

// MCPConfirmRequest is one MCP tool call awaiting the user's decision.
type MCPConfirmRequest struct {
	CallID     string
	ToolCallID string
	Server     string
	Tool       string
	Arguments  json.RawMessage
}

// MCPConfirmer waits for the user's decision; reason is "approved" or "denied".
type MCPConfirmer interface {
	Confirm(ctx context.Context, req MCPConfirmRequest) (approved bool, reason string, err error)
}

// MCPAllowance is optionally implemented by a confirmer to report calls the conversation
// already allows. runMCPCall then skips the confirmation event and the Confirmer call
// and runs the call directly.
type MCPAllowance interface {
	Allowed(ctx context.Context, server, tool string) bool
}

// MCPTool configures the MCP server tools for one agent run.
type MCPTool struct {
	ConversationID string
	Servers        []MCPServer
	Caller         MCPCaller
	Sink           MCPSink
	Confirmer      MCPConfirmer
	MaxCalls       int           // zero => 20
	MaxWaits       int           // zero => 10 (used by Task 5)
	MaxWait        time.Duration // zero => 5m (used by Task 5)
}

// MCPContext is one effective MCP server shown to the model in the system prompt.
type MCPContext struct {
	Name        string
	Description string
	Tools       []string
	AutoRun     bool
}

func runMCPCall(ctx context.Context, cfg AgentConfig, call provider.Block, offered map[string]offeredMCPTool, calls *int, emit func(Event)) provider.Block {
	if cfg.MCP == nil {
		return toolResult(call.ToolCallID, "this MCP tool is not available for this conversation", true)
	}
	entry, ok := offered[call.ToolName]
	if !ok {
		return toolResult(call.ToolCallID, "this MCP tool is not available for this conversation", true)
	}
	server, tool := entry.server, entry.tool

	if len(call.Input) > maxMCPArgumentsBytes {
		return toolResult(call.ToolCallID, "MCP tool arguments are too large (max 128 KiB)", true)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(call.Input, &object); err != nil || object == nil {
		return toolResult(call.ToolCallID, "invalid MCP tool input", true)
	}
	args := call.Input

	maxCalls := cfg.MCP.MaxCalls
	if maxCalls <= 0 {
		maxCalls = defaultMaxMCPCalls
	}
	*calls++
	if *calls > maxCalls {
		return toolResult(call.ToolCallID,
			fmt.Sprintf("MCP tool call limit reached for this run (%d calls)", maxCalls), true)
	}

	sink := cfg.MCP.Sink
	// Storing the outcome must survive the Stop that canceled the call: a canceled
	// context would make the store's UPDATE fail and leave the row running.
	finishCtx := context.WithoutCancel(ctx)
	autoRun := server.AutoRun || tool.ReadOnly
	allowed := false
	if !autoRun && cfg.MCP.Confirmer != nil {
		if allowance, ok := cfg.MCP.Confirmer.(MCPAllowance); ok {
			allowed = allowance.Allowed(ctx, server.Name, tool.Name)
		}
	}
	id := ""
	if autoRun {
		if sink != nil {
			var err error
			id, err = sink.Record(ctx, call, server.Name, tool.Name, args, true)
			if err != nil {
				return toolResult(call.ToolCallID, fmt.Sprintf("could not record MCP tool call: %v", err), true)
			}
		}
	} else {
		if cfg.MCP.Confirmer == nil {
			return toolResult(call.ToolCallID, "user denied: no confirmation channel", true)
		}
		if sink != nil {
			var err error
			id, err = sink.Record(ctx, call, server.Name, tool.Name, args, false)
			if err != nil {
				return toolResult(call.ToolCallID, fmt.Sprintf("could not record MCP tool call: %v", err), true)
			}
		}
		if !allowed {
			emit(Event{
				Type: "mcp_confirmation_required", ConversationID: cfg.MCP.ConversationID,
				ToolCallID: call.ToolCallID, MCPCallID: id, Server: server.Name, Tool: tool.Name,
				Arguments: string(args),
			})
			approved, reason, err := cfg.MCP.Confirmer.Confirm(ctx, MCPConfirmRequest{
				CallID: id, ToolCallID: call.ToolCallID, Server: server.Name, Tool: tool.Name,
				Arguments: args,
			})
			if err != nil {
				if ctx.Err() != nil {
					return finishMCPInterrupted(finishCtx, sink, call, id, server, tool, emit)
				}
				reason := finishMCPFailed(finishCtx, sink, call, id, server, tool, err.Error(), emit)
				return toolResult(call.ToolCallID, "confirmation failed: "+reason, true)
			}
			if !approved {
				if sink != nil {
					_ = sink.Finish(finishCtx, id, "denied", false, "", reason)
				}
				emit(Event{
					Type: "mcp_call_finished", ToolCallID: call.ToolCallID, MCPCallID: id,
					Server: server.Name, Tool: tool.Name, Status: "denied", Reason: reason,
				})
				return toolResult(call.ToolCallID, "user denied", true)
			}
		}
		if sink != nil {
			if err := sink.MarkRunning(ctx, id); err != nil {
				if ctx.Err() != nil {
					return finishMCPInterrupted(finishCtx, sink, call, id, server, tool, emit)
				}
				reason := finishMCPFailed(finishCtx, sink, call, id, server, tool, err.Error(), emit)
				return toolResult(call.ToolCallID, "could not start MCP tool call: "+reason, true)
			}
		}
	}
	emit(Event{
		Type: "mcp_call_started", ToolCallID: call.ToolCallID, MCPCallID: id,
		Server: server.Name, Tool: tool.Name, Arguments: string(args),
	})

	if cfg.MCP.Caller == nil {
		reason := finishMCPFailed(finishCtx, sink, call, id, server, tool, "MCP caller is not configured", emit)
		return toolResult(call.ToolCallID, "MCP server "+server.Name+" failed: "+reason, true)
	}
	result, err := cfg.MCP.Caller.Call(ctx, server.Name, tool.Name, args)
	if err != nil {
		if ctx.Err() != nil {
			return finishMCPInterrupted(finishCtx, sink, call, id, server, tool, emit)
		}
		reason := finishMCPFailed(finishCtx, sink, call, id, server, tool, err.Error(), emit)
		return toolResult(call.ToolCallID, "MCP server "+server.Name+" failed: "+reason, true)
	}

	output := capMCPOutput(result.Text, mcpStoredOutputCap)
	if sink != nil {
		_ = sink.Finish(finishCtx, id, "finished", result.IsError, output, "")
	}
	emit(Event{
		Type: "mcp_call_finished", ToolCallID: call.ToolCallID, MCPCallID: id,
		Server: server.Name, Tool: tool.Name, Status: "finished",
		IsError: result.IsError, Output: capMCPOutput(output, mcpLiveOutputCap),
	})
	return toolResult(call.ToolCallID,
		Excerpt(output, mcpModelHeadBytes, mcpModelTailBytes), result.IsError)
}

// finishMCPFailed records a failed call, emits the finished event and returns the
// capped reason for the model-facing message.
func finishMCPFailed(finishCtx context.Context, sink MCPSink, call provider.Block, id string, server MCPServer, tool MCPServerTool, rawReason string, emit func(Event)) string {
	reason := capText(rawReason, mcpReasonCap)
	if sink != nil {
		_ = sink.Finish(finishCtx, id, "failed", true, "", reason)
	}
	emit(Event{
		Type: "mcp_call_finished", ToolCallID: call.ToolCallID, MCPCallID: id,
		Server: server.Name, Tool: tool.Name, Status: "failed", IsError: true, Reason: reason,
	})
	return reason
}

// finishMCPInterrupted records a call canceled by the user's Stop or a disconnect.
func finishMCPInterrupted(finishCtx context.Context, sink MCPSink, call provider.Block, id string, server MCPServer, tool MCPServerTool, emit func(Event)) provider.Block {
	if sink != nil {
		_ = sink.Finish(finishCtx, id, "interrupted", false, "", mcpInterruptedReason)
	}
	emit(Event{
		Type: "mcp_call_finished", ToolCallID: call.ToolCallID, MCPCallID: id,
		Server: server.Name, Tool: tool.Name, Status: "interrupted", Reason: mcpInterruptedReason,
	})
	return toolResult(call.ToolCallID, "tool call interrupted", true)
}

// capMCPOutput caps text to maxBytes rune-safely, leaving room for the truncation
// marker when it cuts.
func capMCPOutput(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	if maxBytes <= len(mcpOutputTruncatedMarker) {
		return truncateUTF8(text, maxBytes)
	}
	return truncateUTF8(text, maxBytes-len(mcpOutputTruncatedMarker)) + mcpOutputTruncatedMarker
}

// capText cuts text rune-safely to at most maxBytes bytes.
func capText(text string, maxBytes int) string {
	return truncateUTF8(text, maxBytes)
}
