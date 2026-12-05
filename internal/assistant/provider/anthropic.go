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

// Anthropic calls the Anthropic Messages API with server-sent events.
type Anthropic struct {
	cfg    Config
	client *http.Client
}

// NewAnthropic returns an Anthropic Messages API provider.
func NewAnthropic(cfg Config) *Anthropic {
	return &Anthropic{cfg: cfg, client: newHTTPClient(cfg)}
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	// Content is a pointer so a tool_result with empty output still serializes
	// "content":"" instead of dropping the field the provider requires.
	Content *string `json:"content,omitempty"`
	IsError bool    `json:"is_error,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	Tools     []anthropicTool    `json:"tools,omitempty"`
	Stream    bool               `json:"stream"`
}

// Stream implements Provider.
func (a *Anthropic) Stream(ctx context.Context, req Request, onText func(string)) (*Response, error) {
	body, err := json.Marshal(a.request(req, true))
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.anchor()+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("content-type", "application/json")
	httpReq.Header.Set("x-api-key", a.cfg.APIKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	httpReq.Header.Set("accept", "text/event-stream")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("call provider: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("provider returned %d: %s", resp.StatusCode, truncateBody(payload))
	}
	return readAnthropicStream(resp.Body, onText)
}

// Ping implements Provider.
func (a *Anthropic) Ping(ctx context.Context) error {
	body, err := json.Marshal(anthropicRequest{
		Model:     a.cfg.Model,
		MaxTokens: 1,
		Messages:  []anthropicMessage{{Role: "user", Content: []anthropicBlock{{Type: "text", Text: "ping"}}}},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.anchor()+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-api-key", a.cfg.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := a.client.Do(req)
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

func (a *Anthropic) anchor() string {
	return strings.TrimRight(a.cfg.BaseURL, "/")
}

func (a *Anthropic) request(req Request, stream bool) anthropicRequest {
	messages := make([]anthropicMessage, 0, len(req.Messages))
	for _, message := range req.Messages {
		blocks := make([]anthropicBlock, 0, len(message.Content))
		for _, block := range message.Content {
			switch block.Type {
			case "text":
				// A stored tool-only turn can carry an empty text block. Sending it would
				// omit `text` and the provider rejects the whole conversation.
				if block.Text == "" {
					continue
				}
				blocks = append(blocks, anthropicBlock{Type: "text", Text: block.Text})
			case "tool_call":
				blocks = append(blocks, anthropicBlock{
					Type: "tool_use", ID: block.ToolCallID, Name: block.ToolName, Input: block.Input,
				})
			case "tool_result":
				content := block.Text
				blocks = append(blocks, anthropicBlock{
					Type: "tool_result", ToolUseID: block.ToolCallID,
					Content: &content,
					// A withheld result carries no content and must not look failed.
					IsError: block.IsError && !isWithheld(block.Text),
				})
			}
		}
		messages = append(messages, anthropicMessage{Role: message.Role, Content: blocks})
	}
	tools := make([]anthropicTool, 0, len(req.Tools))
	for _, tool := range req.Tools {
		tools = append(tools, anthropicTool{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema,
		})
	}
	return anthropicRequest{
		Model:     a.cfg.Model,
		MaxTokens: req.MaxTokens,
		System:    req.System,
		Messages:  messages,
		Tools:     tools,
		Stream:    stream,
	}
}

type anthropicEvent struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
		Text string `json:"text"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
}

func readAnthropicStream(body io.Reader, onText func(string)) (*Response, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	response := &Response{}
	type partial struct {
		id   string
		name string
		json strings.Builder
	}
	blocks := map[int]*partial{}

	// Assemble content in block order: index 0, 1, ... Text accumulates into its slot;
	// tool calls keep their own slot and are decoded at the end.
	type slot struct {
		text string
		tool *partial
	}
	order := map[int]*slot{}
	var build []Block

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		var event anthropicEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return nil, fmt.Errorf("decode stream event: %w", err)
		}
		switch event.Type {
		case "content_block_start":
			if event.ContentBlock.Type == "tool_use" {
				tool := &partial{id: event.ContentBlock.ID, name: event.ContentBlock.Name}
				blocks[event.Index] = tool
				order[event.Index] = &slot{tool: tool}
			} else {
				order[event.Index] = &slot{}
			}
		case "content_block_delta":
			switch event.Delta.Type {
			case "text_delta":
				if s, ok := order[event.Index]; ok {
					s.text += event.Delta.Text
				}
				if onText != nil {
					onText(event.Delta.Text)
				}
			case "input_json_delta":
				if p, ok := blocks[event.Index]; ok {
					p.json.WriteString(event.Delta.PartialJSON)
				}
			}
		case "message_delta":
			if event.Delta.StopReason != "" {
				response.StopReason = event.Delta.StopReason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read stream: %w", err)
	}
	// Assemble content in index order.
	for index := 0; index < len(order); index++ {
		s, ok := order[index]
		if !ok {
			continue
		}
		if s.tool != nil {
			input := json.RawMessage(s.tool.json.String())
			if len(input) == 0 {
				input = json.RawMessage("{}")
			}
			build = append(build, Block{
				Type: "tool_call", ToolCallID: s.tool.id, ToolName: s.tool.name, Input: input,
			})
			continue
		}
		// A provider may open a text block and send no deltas for it. Storing that empty
		// block makes every later turn unserializable, so it never enters the transcript.
		if s.text == "" {
			continue
		}
		build = append(build, Block{Type: "text", Text: s.text})
	}
	response.Content = build
	return response, nil
}

func appendText(blocks []Block, index int, delta string) []Block {
	for i := range blocks {
		if i == index && blocks[i].Type == "text" {
			blocks[i].Text += delta
			return blocks
		}
	}
	switch {
	case index < len(blocks):
		blocks = append(blocks, Block{})
		copy(blocks[index+1:], blocks[index:])
		blocks[index] = Block{Type: "text", Text: delta}
	default:
		blocks = append(blocks, Block{Type: "text", Text: delta})
	}
	return blocks
}
