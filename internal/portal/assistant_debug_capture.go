package portal

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

// debugCaptureTimeout bounds the single mode lookup and write each provider call makes.
// Capture is best effort: a slow database must not delay the chat or eat into the model's
// timeout.
const debugCaptureTimeout = 2 * time.Second

// debugCaptureStore is the part of the store the capture wrapper needs.
type debugCaptureStore interface {
	GetAssistantDebugSettings(ctx context.Context) (*store.AssistantDebugSettings, error)
	SaveAssistantLLMDebugCall(ctx context.Context, call store.NewAssistantLLMDebugCall) error
}

// captureRequest is the versioned wire shape stored for one provider request. It copies
// only the fields meant to be captured; the provider types keep their own JSON shape
// because saved conversation messages are serialized from them.
type captureRequest struct {
	Version   int           `json:"version"`
	System    string        `json:"system"`
	Messages  []captureMsg  `json:"messages"`
	Tools     []captureTool `json:"tools"`
	MaxTokens int           `json:"max_tokens"`
}

type captureMsg struct {
	Role    string       `json:"role"`
	Content []captureBlk `json:"content"`
}

type captureBlk struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolName   string          `json:"tool_name,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	IsError    bool            `json:"is_error,omitempty"`
}

type captureTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type captureResponse struct {
	Version    int          `json:"version"`
	Content    []captureBlk `json:"content"`
	StopReason string       `json:"stop_reason"`
}

func captureRequestOf(req provider.Request) captureRequest {
	messages := make([]captureMsg, 0, len(req.Messages))
	for _, message := range req.Messages {
		messages = append(messages, captureMsg{
			Role:    message.Role,
			Content: captureBlocks(message.Content),
		})
	}
	tools := make([]captureTool, 0, len(req.Tools))
	for _, tool := range req.Tools {
		tools = append(tools, captureTool{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: append(json.RawMessage(nil), tool.InputSchema...),
		})
	}
	return captureRequest{
		Version:   1,
		System:    req.System,
		Messages:  messages,
		Tools:     tools,
		MaxTokens: req.MaxTokens,
	}
}

func captureResponseOf(response *provider.Response) captureResponse {
	if response == nil {
		return captureResponse{Version: 1, Content: []captureBlk{}, StopReason: ""}
	}
	return captureResponse{
		Version:    1,
		Content:    captureBlocks(response.Content),
		StopReason: response.StopReason,
	}
}

func captureBlocks(blocks []provider.Block) []captureBlk {
	out := make([]captureBlk, 0, len(blocks))
	for _, block := range blocks {
		out = append(out, captureBlk{
			Type:       block.Type,
			Text:       block.Text,
			ToolCallID: block.ToolCallID,
			ToolName:   block.ToolName,
			Input:      append(json.RawMessage(nil), block.Input...),
			IsError:    block.IsError,
		})
	}
	return out
}

// debugCaptureProvider wraps one run's provider, recording each call while the admin
// debug mode is on. Capture failures are logged without content and never change the
// run's result.
type debugCaptureProvider struct {
	provider provider.Provider
	store    debugCaptureStore
	logger   *slog.Logger

	conversationID uuid.UUID
	runID          uuid.UUID
	kind           string
	providerName   string
	model          string

	mu   sync.Mutex
	step int
}

func newDebugCaptureProvider(wrapped provider.Provider, captureStore debugCaptureStore, logger *slog.Logger,
	conversationID, runID uuid.UUID, kind, providerName, model string) *debugCaptureProvider {
	return &debugCaptureProvider{
		provider:       wrapped,
		store:          captureStore,
		logger:         logger,
		conversationID: conversationID,
		runID:          runID,
		kind:           kind,
		providerName:   providerName,
		model:          model,
	}
}

// Stream increments the step for every provider call, captured or not, and records the
// call only if debug mode was on when the call started.
func (p *debugCaptureProvider) Stream(ctx context.Context, req provider.Request, onText func(string)) (*provider.Response, error) {
	p.mu.Lock()
	p.step++
	step := p.step
	p.mu.Unlock()

	capture := p.modeEnabled(ctx)
	var requestJSON json.RawMessage
	if capture {
		encoded, err := json.Marshal(captureRequestOf(req))
		if err != nil {
			p.logger.Warn("llm debug capture marshal failed", "error", err)
			capture = false
		} else {
			requestJSON = encoded
		}
	}

	started := time.Now()
	response, streamErr := p.provider.Stream(ctx, req, onText)
	elapsed := time.Since(started)
	if !capture {
		return response, streamErr
	}

	call := store.NewAssistantLLMDebugCall{
		RunID:          p.runID,
		ConversationID: p.conversationID,
		Kind:           p.kind,
		Provider:       p.providerName,
		Model:          p.model,
		Step:           step,
		Request:        requestJSON,
		DurationMS:     int(elapsed / time.Millisecond),
		StartedAt:      started.UTC(),
	}
	if streamErr != nil {
		call.Error = streamErr.Error()
	}
	if response != nil {
		if responseHasToolCall(response) {
			call.Result = "tool_call"
		} else {
			call.Result = "answer"
		}
		encoded, err := json.Marshal(captureResponseOf(response))
		if err != nil {
			p.logger.Warn("llm debug capture response marshal failed", "error", err)
		} else {
			call.Response = encoded
		}
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), debugCaptureTimeout)
	defer cancel()
	if err := p.store.SaveAssistantLLMDebugCall(writeCtx, call); err != nil {
		p.logger.Warn("llm debug capture write failed", "step", step, "error", err)
	}
	return response, streamErr
}

// Ping passes through; test-connection calls are not captured.
func (p *debugCaptureProvider) Ping(ctx context.Context) error {
	return p.provider.Ping(ctx)
}

// responseHasToolCall reports whether the reply asked to run a tool, which is the
// difference between an intermediate step and the model's final answer.
func responseHasToolCall(response *provider.Response) bool {
	if response == nil {
		return false
	}
	for _, block := range response.Content {
		if block.Type == "tool_call" {
			return true
		}
	}
	return false
}

// withDebugCapture wraps a run's provider so the admin debug mode can record the exact
// request and reply each call exchanges. The run gets one ID; the wrapper increments a
// step per provider call, captured or not.
func (s *Server) withDebugCapture(inner provider.Provider, conversationID uuid.UUID, kind string, meta assistantProviderMeta) provider.Provider {
	return newDebugCaptureProvider(inner, s.db, s.logger, conversationID, uuid.New(), kind, meta.Provider, meta.Model)
}

// modeEnabled checks the capture switch with its own short timeout. A lookup failure is
// treated as off so a database problem never blocks the model call.
func (p *debugCaptureProvider) modeEnabled(ctx context.Context) bool {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), debugCaptureTimeout)
	defer cancel()
	settings, err := p.store.GetAssistantDebugSettings(readCtx)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false
		}
		p.logger.Warn("llm debug mode read failed", "error", err)
		return false
	}
	return settings != nil && settings.EnabledAt != nil
}
