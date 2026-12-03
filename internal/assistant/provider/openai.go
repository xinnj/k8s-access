package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// OpenAI calls any OpenAI-compatible chat completions API with streaming.
type OpenAI struct {
	cfg    Config
	client *http.Client
}

// NewOpenAI returns an OpenAI-compatible provider.
func NewOpenAI(cfg Config) *OpenAI {
	return &OpenAI{cfg: cfg, client: newHTTPClient(cfg)}
}

type openAIFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments,omitempty"`
}

type openAIToolCall struct {
	ID       string         `json:"id,omitempty"`
	Type     string         `json:"type,omitempty"`
	Function openAIFunction `json:"function"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openAITool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type openAIRequest struct {
	Model     string          `json:"model"`
	Messages  []openAIMessage `json:"messages"`
	Tools     []openAITool    `json:"tools,omitempty"`
	MaxTokens int             `json:"max_tokens"`
	Stream    bool            `json:"stream"`
}

// Stream implements Provider.
func (o *OpenAI) Stream(ctx context.Context, req Request, onText func(string)) (*Response, error) {
	body, err := json.Marshal(o.request(req))
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.anchor()+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("content-type", "application/json")
	httpReq.Header.Set("authorization", "Bearer "+o.cfg.APIKey)
	httpReq.Header.Set("accept", "text/event-stream")

	resp, err := o.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("call provider: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("provider returned %d: %s", resp.StatusCode, truncateBody(payload))
	}
	return readOpenAIStream(resp.Body, onText)
}

// Ping implements Provider.
func (o *OpenAI) Ping(ctx context.Context) error {
	body, err := json.Marshal(openAIRequest{
		Model:     o.cfg.Model,
		MaxTokens: 1,
		Messages:  []openAIMessage{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.anchor()+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("authorization", "Bearer "+o.cfg.APIKey)
	resp, err := o.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("provider returned %d: %s", resp.StatusCode, truncateBody(payload))
	}
	return nil
}

func (o *OpenAI) anchor() string {
	return strings.TrimRight(o.cfg.BaseURL, "/")
}

func (o *OpenAI) request(req Request) openAIRequest {
	messages := make([]openAIMessage, 0, len(req.Messages)+1)
	if req.System != "" {
		messages = append(messages, openAIMessage{Role: "system", Content: req.System})
	}
	for _, message := range req.Messages {
		// A user turn carrying only tool results becomes one "tool" message per result.
		textOnly := true
		for _, block := range message.Content {
			if block.Type != "tool_result" {
				textOnly = false
			}
		}
		if textOnly && len(message.Content) > 0 {
			for _, block := range message.Content {
				messages = append(messages, openAIMessage{
					Role: "tool", ToolCallID: block.ToolCallID, Content: block.Text,
				})
			}
			continue
		}
		var text strings.Builder
		var calls []openAIToolCall
		for _, block := range message.Content {
			switch block.Type {
			case "text":
				text.WriteString(block.Text)
			case "tool_call":
				calls = append(calls, openAIToolCall{
					ID: block.ToolCallID, Type: "function",
					Function: openAIFunction{Name: block.ToolName, Arguments: string(block.Input)},
				})
			case "tool_result":
				messages = append(messages, openAIMessage{
					Role: "tool", ToolCallID: block.ToolCallID, Content: block.Text,
				})
			}
		}
		if len(calls) > 0 || text.Len() > 0 {
			messages = append(messages, openAIMessage{
				Role: message.Role, Content: text.String(), ToolCalls: calls,
			})
		}
	}
	tools := make([]openAITool, 0, len(req.Tools))
	for _, tool := range req.Tools {
		entry := openAITool{Type: "function"}
		entry.Function.Name = tool.Name
		entry.Function.Description = tool.Description
		entry.Function.Parameters = tool.InputSchema
		tools = append(tools, entry)
	}
	return openAIRequest{
		Model:     o.cfg.Model,
		Messages:  messages,
		Tools:     tools,
		MaxTokens: req.MaxTokens,
		Stream:    true,
	}
}

type openAIChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int            `json:"index"`
				ID       string         `json:"id"`
				Function openAIFunction `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

func readOpenAIStream(body io.Reader, onText func(string)) (*Response, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	response := &Response{}
	var text strings.Builder
	type partial struct {
		id   string
		name string
		args strings.Builder
	}
	calls := map[int]*partial{}

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			break
		}
		var chunk openAIChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return nil, fmt.Errorf("decode stream chunk: %w", err)
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				text.WriteString(choice.Delta.Content)
				if onText != nil {
					onText(choice.Delta.Content)
				}
			}
			for _, delta := range choice.Delta.ToolCalls {
				call, ok := calls[delta.Index]
				if !ok {
					call = &partial{}
					calls[delta.Index] = call
				}
				if delta.ID != "" {
					call.id = delta.ID
				}
				if delta.Function.Name != "" {
					call.name = delta.Function.Name
				}
				call.args.WriteString(delta.Function.Arguments)
			}
			if choice.FinishReason != "" {
				response.StopReason = choice.FinishReason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read stream: %w", err)
	}
	if text.Len() > 0 {
		response.Content = append(response.Content, Block{Type: "text", Text: text.String()})
	}
	for index := 0; index < len(calls); index++ {
		call, ok := calls[index]
		if !ok {
			continue
		}
		input := json.RawMessage(call.args.String())
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		response.Content = append(response.Content, Block{
			Type: "tool_call", ToolCallID: call.id, ToolName: call.name, Input: input,
		})
	}
	return response, nil
}
