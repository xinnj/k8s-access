package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

// Event is one streamed agent event.
type Event struct {
	Type string `json:"type"` // text_delta, command_started, output_chunk,
	// command_finished, confirmation_required, command_denied, run_finished, error
	Seq       int64  `json:"seq,omitempty"`
	Text      string `json:"text,omitempty"`
	ToolRunID string `json:"tool_run_id,omitempty"`
	// The log-search events carry their own ids: the tool call they answer and the
	// stored assistant_log_searches row the card is rebuilt from.
	ToolCallID  string `json:"tool_call_id,omitempty"`
	LogSearchID string `json:"log_search_id,omitempty"`
	// ConversationID lets the client post a confirmation decision even when the command
	// created the conversation and the page has not learned its id yet.
	ConversationID string `json:"conversation_id,omitempty"`
	Command        string `json:"command,omitempty"`
	Kind           string `json:"kind,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Stream         string `json:"stream,omitempty"`
	// Data is chunk text. As []byte, encoding/json would base64 it on the wire; the
	// client appends it to the live card verbatim.
	Data     string `json:"data,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	// Classification and Initiator let the client draw a live card from command_started
	// before the stored tool run exists.
	Classification string `json:"classification,omitempty"`
	Initiator      string `json:"initiator,omitempty"`
	// Purpose is the step sentence the model wrote for this command. The console shows
	// it as an assistant message before the command card.
	Purpose string `json:"purpose,omitempty"`
	// Summary, TotalHits, Truncated, Status and Output belong to the log-search
	// events. Output is the capped formatted result, never raw log bytes.
	Summary   string `json:"summary,omitempty"`
	TotalHits int64  `json:"total_hits,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Status    string `json:"status,omitempty"`
	Output    string `json:"output,omitempty"`
	// ReadOutput tells the console whether this command is an intermediate step (true,
	// its output goes to the model) or the final result the user should see (false). The
	// console draws a live card only for the result, so intermediate cards never flash in
	// and out while a multi-step turn runs.
	ReadOutput bool `json:"read_output,omitempty"`
	// Follow marks a display-only follow (-f, -w). The console draws a live card for a
	// display command only when it is a follow: any other display command may still be an
	// intermediate step, and its card waits until the turn proves it was the last one.
	Follow bool `json:"follow,omitempty"`
	// Skill and SkillFile belong to the skill_loaded event: the skill loaded and the
	// supporting file path, empty when SKILL.md was loaded.
	Skill     string `json:"skill,omitempty"`
	SkillFile string `json:"skill_file,omitempty"`
	// The MCP events carry the stored assistant_mcp_calls id, the server, the original
	// tool name and the model's arguments JSON text. IsError and Seconds belong to
	// mcp_call_finished and wait_finished.
	MCPCallID string `json:"mcp_call_id,omitempty"`
	Server    string `json:"server,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
	Seconds   int    `json:"seconds,omitempty"`
	// Question, Options and Answer belong to the ask_user events: question_required
	// carries the question and its optional choices, question_answered the user's answer.
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
	Answer   string   `json:"answer,omitempty"`
}

// ConfirmRequest is a mutation awaiting the user's decision.
type ConfirmRequest struct {
	Command    string
	Argv       []string
	Kind       string
	Reason     string
	ToolCallID string
	// Mode is "analysis" when the user asked for analysis, so the confirmation row can
	// be reused for the executed run with the right mode.
	Mode string
	// SimilarityKey is the parsed command's similarity key for the allow-similar rule;
	// empty means no rule applies.
	SimilarityKey string
}

// Confirmer asks the user to approve or deny a mutation.
type Confirmer interface {
	Confirm(ctx context.Context, req ConfirmRequest) (toolRunID string, approved bool, err error)
}

// ToolSink records tool runs. Record returns the tool run id shown on the card.
// RecordExisting updates a run created by the confirmation step instead of inserting a
// second row for the same command.
type ToolSink interface {
	Record(ctx context.Context, call provider.Block, parsed *ParsedCommand, mode string) (toolRunID string, err error)
	RecordExisting(ctx context.Context, toolRunID string, call provider.Block, parsed *ParsedCommand, mode string) error
	Finish(ctx context.Context, toolRunID string, result ExecResult, output string, interrupted bool, reason string) error
}

const (
	// DefaultMaxTurns is the tool-turn cap for one chat run without MCP tools. One turn
	// is one model response plus its tool calls.
	DefaultMaxTurns = 20
	// MaxTurnsWithMCP is the tool-turn cap when MCP tools are offered: polling an
	// asynchronous MCP tool with wait and a status call needs more turns.
	MaxTurnsWithMCP = 30
)

// TurnBudget resolves the turn cap for a run: a positive configured value wins;
// otherwise the default, raised when MCP tools are offered.
func TurnBudget(configured int, mcpOffered bool) int {
	if configured > 0 {
		return configured
	}
	if mcpOffered {
		return MaxTurnsWithMCP
	}
	return DefaultMaxTurns
}

// turnLimitNotice tells the user the run stopped at the turn cap before the model gave
// a final answer. The conversation history is kept, so a new message continues from here.
const turnLimitNotice = "I reached the limit of %d tool turns and stopped before giving a final answer. Send another message if you want me to continue."

// AgentConfig configures one agent run.
type AgentConfig struct {
	Provider  provider.Provider
	System    string
	Messages  []provider.Message
	Executor  Executor
	Confirmer Confirmer
	Tools     ToolSink
	// Logs enables the search_logs tool. Nil keeps the tool list unchanged.
	Logs *LogTool
	// Skills enables the load_skill tool. Nil keeps the tool list unchanged.
	Skills *SkillTool
	// MCP enables the configured MCP server tools. Nil keeps the tool list unchanged.
	MCP *MCPTool
	// Ask enables the ask_user tool. Nil keeps the tool list unchanged.
	Ask *AskUserTool
	// Policy is what the user's grants allow the model to run; the zero value keeps
	// the default (exec/attach rejected). Computed from live grants and never taken
	// from the model.
	Policy   CommandPolicy
	Emit     func(Event)
	MaxTurns int
	// MaxTokens is the per-response output cap; zero means 4096.
	MaxTokens int
	// Timeout bounds one command; FollowTimeout bounds a follow command; IdleTimeout
	// stops a command that produces no output. Zero values use the defaults.
	Timeout       time.Duration
	FollowTimeout time.Duration
	IdleTimeout   time.Duration
}

// RunAgent runs the tool loop until the model stops calling tools. It returns the
// messages it appended (the assistant and tool turns), so the caller can persist them.
func RunAgent(ctx context.Context, cfg AgentConfig) ([]provider.Message, error) {
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 4096
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	if cfg.FollowTimeout <= 0 {
		cfg.FollowTimeout = 10 * time.Minute
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 5 * time.Minute
	}
	messages := cfg.Messages
	var added []provider.Message
	emit := cfg.Emit
	if emit == nil {
		emit = func(Event) {}
	}
	tools := []provider.Tool{runCommandTool()}
	if cfg.Logs != nil {
		if cfg.Logs.MaxSearches <= 0 {
			cfg.Logs.MaxSearches = defaultMaxLogSearches
		}
		tools = append(tools, logToolDefinition())
	}
	if cfg.Skills != nil && len(cfg.Skills.Skills) > 0 {
		tools = append(tools, skillToolDefinition())
	}
	if cfg.Ask != nil && cfg.Ask.Asker != nil {
		tools = append(tools, askUserToolDefinition())
	}
	mcpTools, offeredMCP := offerMCPTools(cfg.MCP)
	mcpOfferedCount := len(offeredMCP)
	if mcpOfferedCount > 0 {
		// Spec §8.1 lists wait before the MCP tools.
		tools = append(tools, waitToolDefinition())
	}
	tools = append(tools, mcpTools...)
	maxTurns := TurnBudget(cfg.MaxTurns, mcpOfferedCount > 0)
	searches := 0
	mcpCalls := 0
	var skillState skillLoadState
	var waits waitState
	var questions questionState
	logSearchUnavailable := false
	exhaustedTurns := false

	for turn := 0; turn < maxTurns; turn++ {
		var turnText strings.Builder
		response, err := cfg.Provider.Stream(ctx, provider.Request{
			System:    cfg.System,
			Messages:  messages,
			Tools:     tools,
			MaxTokens: cfg.MaxTokens,
		}, func(delta string) {
			turnText.WriteString(delta)
			emit(Event{Type: "text_delta", Text: delta})
		})
		if err != nil {
			// Keep text the user already saw when the model call is interrupted (Stop,
			// disconnect, or a provider failure).
			if text := turnText.String(); text != "" {
				added = append(added, provider.Message{
					Role: "assistant", Content: []provider.Block{{Type: "text", Text: text}},
				})
			}
			return added, err
		}
		if len(response.Content) == 0 {
			break
		}
		assistantMessage := provider.Message{Role: "assistant", Content: response.Content}
		messages = append(messages, assistantMessage)
		added = append(added, assistantMessage)

		var calls []provider.Block
		for _, block := range response.Content {
			if block.Type == "tool_call" {
				calls = append(calls, block)
			}
		}
		if len(calls) == 0 {
			break
		}

		var results []provider.Block
		for _, call := range calls {
			if call.ToolName == WaitToolName {
				if mcpOfferedCount == 0 {
					results = append(results, toolResult(call.ToolCallID,
						"wait is not available in this run", true))
					continue
				}
				results = append(results, runWait(ctx, cfg, call, &waits, emit))
				continue
			}
			if _, ok := offeredMCP[call.ToolName]; ok {
				results = append(results, runMCPCall(ctx, cfg, call, offeredMCP, &mcpCalls, emit))
				continue
			}
			if strings.HasPrefix(call.ToolName, MCPToolPrefix) {
				results = append(results, toolResult(call.ToolCallID,
					"this MCP tool is not available for this conversation", true))
				continue
			}
			if call.ToolName == SkillToolName {
				results = append(results, runLoadSkill(ctx, cfg, call, &skillState, emit))
				continue
			}
			if call.ToolName == AskUserToolName {
				results = append(results, runAskUser(ctx, cfg, call, &questions, emit))
				continue
			}
			if call.ToolName == logToolName {
				if cfg.Logs == nil {
					logSearchUnavailable = true
				}
				results = append(results, runLogSearch(ctx, cfg, call, &searches, emit))
				continue
			}
			results = append(results, runOneCommand(ctx, cfg, call, emit))
		}
		toolMessage := provider.Message{Role: "user", Content: results}
		messages = append(messages, toolMessage)
		added = append(added, toolMessage)
		if turn == maxTurns-1 {
			// The model asked for tools on its last allowed turn, so it never got to
			// answer. The loop ends below; the notice tells the user why.
			exhaustedTurns = true
		}
	}
	// A model can call search_logs even when it was not offered (for example after asking
	// for logs without a log-search grant). If it then returns no prose, the user would see
	// an empty turn; leave an explicit explanation instead.
	if logSearchUnavailable && !hasAssistantText(added) {
		const fallback = "Log search is not available for this cluster or your access. I can check logs for a named pod with a kubectl logs command instead. An administrator can grant you log-search access."
		emit(Event{Type: "text_delta", Text: fallback})
		fallbackMessage := provider.Message{
			Role:    "assistant",
			Content: []provider.Block{{Type: "text", Text: fallback}},
		}
		messages = append(messages, fallbackMessage)
		added = append(added, fallbackMessage)
	}
	// Hitting the cap must not look like a finished answer: say so, and keep the
	// conversation open so another message can continue from the same history.
	if exhaustedTurns {
		notice := fmt.Sprintf(turnLimitNotice, maxTurns)
		emit(Event{Type: "text_delta", Text: notice})
		noticeMessage := provider.Message{
			Role:    "assistant",
			Content: []provider.Block{{Type: "text", Text: notice}},
		}
		messages = append(messages, noticeMessage)
		added = append(added, noticeMessage)
	}
	emit(Event{Type: "run_finished"})
	return added, nil
}

// hasAssistantText reports whether the run produced any visible assistant prose.
func hasAssistantText(messages []provider.Message) bool {
	for _, message := range messages {
		if message.Role != "assistant" {
			continue
		}
		for _, block := range message.Content {
			if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
				return true
			}
		}
	}
	return false
}

// offeredMCPTool pairs an offered provider tool name with its server and tool.
type offeredMCPTool struct {
	server MCPServer
	tool   MCPServerTool
}

// offerMCPTools returns every configured MCP tool definition and the offered
// map keyed by provider tool name.
func offerMCPTools(mcp *MCPTool) ([]provider.Tool, map[string]offeredMCPTool) {
	offered := make(map[string]offeredMCPTool)
	if mcp == nil {
		return nil, offered
	}
	var tools []provider.Tool
	for _, server := range mcp.Servers {
		for _, tool := range server.Tools {
			description := "MCP server " + server.Name + ": " + tool.Description
			if tool.Description == "" {
				description = "MCP server " + server.Name + " tool " + tool.Name
			}
			schema := tool.InputSchema
			if len(bytes.TrimSpace(schema)) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tools = append(tools, provider.Tool{
				Name:        tool.ProviderName,
				Description: description,
				InputSchema: schema,
			})
			offered[tool.ProviderName] = offeredMCPTool{server: server, tool: tool}
		}
	}
	return tools, offered
}

func runCommandTool() provider.Tool {
	return provider.Tool{
		Name:        "run_command",
		Description: "Run one kubectl or helm command as the signed-in user.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"command": {"type": "string", "description": "kubectl or helm command line in argv form; no shell syntax"},
				"read_output": {"type": "boolean", "description": "true for every command whose output you need, and for any question you answer in prose; false only when the user asked to see the command's own raw output (a live log or watch, or an explicit request for the command's output)"},
				"purpose": {"type": "string", "description": "one sentence written to the user before this command, in the conversation's language; for an intermediate command say what you are doing and why, for the final command summarize what you found and what you are about to do"}
			},
			"required": ["command", "read_output", "purpose"],
			"additionalProperties": false
		}`),
	}
}

type runCommandInput struct {
	Command    string `json:"command"`
	ReadOutput bool   `json:"read_output"`
	Purpose    string `json:"purpose"`
}

func runOneCommand(ctx context.Context, cfg AgentConfig, call provider.Block, emit func(Event)) provider.Block {
	var input runCommandInput
	if err := json.Unmarshal(call.Input, &input); err != nil || strings.TrimSpace(input.Command) == "" {
		return toolResult(call.ToolCallID, "invalid tool input", true)
	}
	parsed, err := ParseCommandWithPolicy(input.Command, cfg.Policy)
	if err != nil {
		emit(Event{Type: "command_finished", Command: input.Command, Reason: err.Error(), ExitCode: -1})
		return toolResult(call.ToolCallID, fmt.Sprintf("rejected: %v", err), true)
	}

	mode := "display"
	if input.ReadOutput {
		mode = "analysis"
	}
	confirmedRunID := ""
	if parsed.Verdict.Kind == KindMutation {
		if cfg.Confirmer == nil {
			return toolResult(call.ToolCallID, "user denied: no confirmation channel", true)
		}
		toolRunID, approved, err := cfg.Confirmer.Confirm(ctx, ConfirmRequest{
			Command: input.Command, Argv: append([]string{parsed.Tool}, parsed.Args...),
			Kind: "mutation", Reason: parsed.Verdict.Reason, ToolCallID: call.ToolCallID,
			Mode: mode, SimilarityKey: parsed.SimilarityKey,
		})
		if err != nil {
			return toolResult(call.ToolCallID, fmt.Sprintf("confirmation failed: %v", err), true)
		}
		if !approved {
			emit(Event{Type: "command_denied", ToolRunID: toolRunID, Command: input.Command})
			return toolResult(call.ToolCallID, "user denied", true)
		}
		// The confirmation row becomes the executed run: update it instead of creating
		// a second row for the same command.
		confirmedRunID = toolRunID
	}

	if input.ReadOutput && parsed.Follow {
		return toolResult(call.ToolCallID, "rejected: follow mode is display-only and cannot be analyzed", true)
	}

	toolRunID := confirmedRunID
	if cfg.Tools != nil {
		if toolRunID == "" {
			toolRunID, err = cfg.Tools.Record(ctx, call, parsed, mode)
		} else if err := cfg.Tools.RecordExisting(ctx, toolRunID, call, parsed, mode); err != nil {
			return toolResult(call.ToolCallID, fmt.Sprintf("could not record command: %v", err), true)
		}
		if err != nil {
			return toolResult(call.ToolCallID, fmt.Sprintf("could not record command: %v", err), true)
		}
	}

	emit(Event{Type: "command_started", ToolRunID: toolRunID, Command: input.Command,
		Kind: parsed.Verdict.Reason, Classification: classificationName(parsed.Verdict.Kind),
		Initiator: "assistant", Purpose: strings.TrimSpace(input.Purpose), ReadOutput: input.ReadOutput,
		Follow: parsed.Follow})
	capture := NewCapture(1 << 20)
	follow := parsed.Follow
	timeout := cfg.Timeout
	if follow {
		timeout = cfg.FollowTimeout
	}
	result, err := cfg.Executor.Execute(ctx, ExecRequest{
		Argv:        append([]string{parsed.Tool}, parsed.Args...),
		Kubeconfig:  nil,
		Timeout:     timeout,
		IdleTimeout: cfg.IdleTimeout,
		Follow:      follow,
	}, func(event ExecEvent) {
		if event.Type == "reset" {
			// A retried attempt starts clean: drop the failed attempt's bytes and tell
			// the card to do the same.
			capture.Reset()
			emit(Event{Type: "output_reset"})
			return
		}
		if event.Type == "stdout" || event.Type == "stderr" {
			_, _ = capture.Write(event.Data)
			emit(Event{Type: "output_chunk", Stream: event.Type, Data: string(event.Data)})
		}
	})
	if err != nil {
		interrupted := ctx.Err() != nil
		reason := err.Error()
		toolMessage := fmt.Sprintf("command failed to run: %v", err)
		if errors.Is(err, ErrUserStopped) {
			// A follow the user ended with Stop is not a failure: its output stays in
			// their card, and retrying it would just restart the same watch.
			interrupted = true
			reason = "stopped by the user"
			toolMessage = "the user stopped this run. The output it produced stays in " +
				"their command card and is not sent to you; do not retry unless the user asks."
		}
		emit(Event{Type: "command_finished", ToolRunID: toolRunID, Command: input.Command, Reason: reason, ExitCode: -1})
		if cfg.Tools != nil {
			_ = cfg.Tools.Finish(ctx, toolRunID, ExecResult{ExitCode: -1}, capture.Output(), interrupted, "")
		}
		return toolResult(call.ToolCallID, toolMessage, true)
	}

	output := capture.Output()
	finishReason := ""
	if result.ExitCode != 0 && result.Reason == "idle" {
		finishReason = "idle"
	}
	emit(Event{Type: "command_finished", ToolRunID: toolRunID, Command: input.Command, ExitCode: result.ExitCode, Reason: finishReason})
	if cfg.Tools != nil {
		_ = cfg.Tools.Finish(ctx, toolRunID, result, output, ctx.Err() != nil, finishReason)
	}
	if result.ExitCode != 0 {
		// The failure branch follows the same consent rule as success: sensitive output
		// never reaches the provider, and display mode sees metadata only. A failed
		// command can still have streamed Secret data before it failed.
		if parsed.Verdict.Sensitive {
			return toolResult(call.ToolCallID, fmt.Sprintf("exit code %d; %s", result.ExitCode, WithheldMarker), true)
		}
		if mode != "analysis" {
			return toolResult(call.ToolCallID, DisplayedResult(result.ExitCode), true)
		}
		tail := result.StderrTail
		if tail == "" {
			tail = output
		}
		return toolResult(call.ToolCallID, fmt.Sprintf("exit code %d: %s", result.ExitCode, tail), true)
	}

	if parsed.Verdict.Sensitive {
		return toolResult(call.ToolCallID, WithheldMarker, false)
	}
	if mode != "analysis" {
		// The user sees this output in the card. Say so plainly; "withheld" made the
		// model report a security block and retry the command.
		return toolResult(call.ToolCallID, DisplayedResult(result.ExitCode), false)
	}
	modelCopy := ModelCopy(output, parsed.Verdict, mode)
	if modelCopy == "" {
		return toolResult(call.ToolCallID, "[command produced no output]", false)
	}
	return toolResult(call.ToolCallID, Excerpt(modelCopy, 16*1024, 16*1024), false)
}

func toolResult(toolCallID, text string, isError bool) provider.Block {
	return provider.Block{Type: "tool_result", ToolCallID: toolCallID, Text: text, IsError: isError}
}
