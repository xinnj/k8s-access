// Package provider adapts the assistant's provider-neutral request model to the
// Anthropic Messages API and to OpenAI-compatible chat completion APIs.
package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Block is one content block in a conversation.
type Block struct {
	Type       string // "text", "tool_call", "tool_result"
	Text       string
	ToolCallID string
	ToolName   string
	Input      json.RawMessage
	IsError    bool
}

// Message is one conversation turn. Roles are "user" and "assistant".
type Message struct {
	Role    string
	Content []Block
}

// Tool is one callable tool.
type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// Request is one provider call.
type Request struct {
	System    string
	Messages  []Message
	Tools     []Tool
	MaxTokens int
}

// Response is a provider reply.
type Response struct {
	Content    []Block
	StopReason string // "end_turn", "tool_use", "tool_calls", "max_tokens"
}

// Provider is a streaming LLM API.
type Provider interface {
	// Stream calls the provider and invokes onText for each text delta.
	Stream(ctx context.Context, req Request, onText func(string)) (*Response, error)
	// Ping sends one minimal request to validate the configuration.
	Ping(ctx context.Context) error
}

// Config is the connection configuration for one provider.
type Config struct {
	BaseURL string
	APIKey  string
	Model   string
	Timeout time.Duration
}

func (c Config) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 120 * time.Second
}

func newHTTPClient(cfg Config) *http.Client {
	return &http.Client{Timeout: cfg.timeout()}
}

// withheldPrefix marks tool results whose content was withheld by policy. They are
// informational text, never errors, so adapters flatten IsError on them.
const withheldPrefix = "[output withheld"

func isWithheld(text string) bool {
	return strings.HasPrefix(text, withheldPrefix)
}

func truncateBody(body []byte) string {
	const max = 512
	if len(body) > max {
		return string(body[:max]) + "..."
	}
	return string(body)
}
