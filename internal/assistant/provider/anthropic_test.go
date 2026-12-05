package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnthropicWithheldResultIsNotAnError(t *testing.T) {
	// A withheld tool result is informational text, not a failure. Its IsError flag must
	// not leak the fact that the real content existed or that the command failed.
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`+"\n\n")
		fmt.Fprint(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer server.Close()

	provider := NewAnthropic(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	if _, err := provider.Stream(context.Background(), Request{
		Messages: []Message{
			{Role: "assistant", Content: []Block{{Type: "tool_call", ToolCallID: "t1", ToolName: "run_command", Input: json.RawMessage(`{"command":"kubectl get secret db"}`)}}},
			{Role: "user", Content: []Block{{Type: "tool_result", ToolCallID: "t1", Text: "[output withheld: contains Secret data]", IsError: true}}},
		},
		MaxTokens: 16,
	}, func(string) {}); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	raw, _ := json.Marshal(request["messages"])
	if strings.Contains(string(raw), "is_error") {
		t.Fatalf("withheld result serialized with is_error: %s", raw)
	}
}

func TestAnthropicStreamTextAndToolCall(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "test-key" {
			t.Errorf("unexpected request: %s %v", r.URL.Path, r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for _, event := range []string{
			`event: message_start` + "\n" + `data: {"type":"message_start","message":{"usage":{"input_tokens":10}}}`,
			`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Checking "}}`,
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"pods"}}`,
			`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"run_command","input":{}}}`,
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"kubectl get pods\","}}`,
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"read_output\":true}"}}`,
			`event: content_block_stop` + "\n" + `data: {"type":"content_block_stop","index":1}`,
			`event: message_delta` + "\n" + `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`event: message_stop` + "\n" + `data: {"type":"message_stop"}`,
		} {
			fmt.Fprint(w, event+"\n\n")
			flusher.Flush()
		}
	}))
	defer server.Close()

	var deltas []string
	provider := NewAnthropic(Config{BaseURL: server.URL, APIKey: "test-key", Model: "claude-opus-5-5"})
	response, err := provider.Stream(context.Background(), Request{
		System:    "sys",
		Messages:  []Message{{Role: "user", Content: []Block{{Type: "text", Text: "why?"}}}},
		Tools:     []Tool{{Name: "run_command", Description: "run", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		MaxTokens: 1024,
	}, func(delta string) { deltas = append(deltas, delta) })
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if strings.Join(deltas, "") != "Checking pods" {
		t.Fatalf("deltas = %v", deltas)
	}
	if len(response.Content) != 2 || response.Content[1].Type != "tool_call" ||
		response.Content[1].ToolName != "run_command" ||
		!strings.Contains(string(response.Content[1].Input), "kubectl get pods") {
		t.Fatalf("content = %+v", response.Content)
	}
	if response.StopReason != "tool_use" {
		t.Fatalf("stop reason = %q", response.StopReason)
	}
	if fmt.Sprint(request["model"]) != "claude-opus-5-5" {
		t.Fatalf("model = %v", request["model"])
	}
}

func TestAnthropicSkipsEmptyTextBlocks(t *testing.T) {
	// A tool-only turn is stored with an empty text block. Sending it back omits `text`
	// and the provider rejects the whole conversation with "missing field `text`".
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`+"\n\n")
		fmt.Fprint(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer server.Close()

	provider := NewAnthropic(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	if _, err := provider.Stream(context.Background(), Request{
		Messages: []Message{
			{Role: "user", Content: []Block{{Type: "text", Text: "run"}}},
			{Role: "assistant", Content: []Block{
				{Type: "text", Text: ""},
				{Type: "tool_call", ToolCallID: "t1", ToolName: "run_command", Input: json.RawMessage(`{}`)},
			}},
			{Role: "user", Content: []Block{{Type: "tool_result", ToolCallID: "t1", Text: "NAME"}}},
		},
		MaxTokens: 16,
	}, func(string) {}); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	raw, _ := json.Marshal(request["messages"])
	if strings.Contains(string(raw), `{"type":"text"}`) {
		t.Fatalf("empty text block was sent: %s", raw)
	}
	if !strings.Contains(string(raw), `"tool_use"`) {
		t.Fatalf("tool call was lost: %s", raw)
	}
}

func TestAnthropicEmptyToolResultKeepsContent(t *testing.T) {
	// A command that succeeds with no output yields an empty result. `content` must still
	// be present, or the provider rejects the message the same way it rejects a missing
	// text field.
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`+"\n\n")
		fmt.Fprint(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer server.Close()

	provider := NewAnthropic(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	if _, err := provider.Stream(context.Background(), Request{
		Messages: []Message{
			{Role: "assistant", Content: []Block{{Type: "tool_call", ToolCallID: "t1", ToolName: "run_command", Input: json.RawMessage(`{}`)}}},
			{Role: "user", Content: []Block{{Type: "tool_result", ToolCallID: "t1", Text: ""}}},
		},
		MaxTokens: 16,
	}, func(string) {}); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	raw, _ := json.Marshal(request["messages"])
	if !strings.Contains(string(raw), `"content":""`) {
		t.Fatalf("empty tool result lost its content field: %s", raw)
	}
}

func TestAnthropicToolOnlyTurnHasNoEmptyTextBlock(t *testing.T) {
	// The stored conversation is what gets replayed later, so an empty text block must
	// not be created in the first place.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for _, event := range []string{
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"run_command","input":{}}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"kubectl get pods\"}"}}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`data: {"type":"message_stop"}`,
		} {
			fmt.Fprint(w, event+"\n\n")
			flusher.Flush()
		}
	}))
	defer server.Close()

	provider := NewAnthropic(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	response, err := provider.Stream(context.Background(), Request{
		Messages:  []Message{{Role: "user", Content: []Block{{Type: "text", Text: "run"}}}},
		MaxTokens: 16,
	}, func(string) {})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(response.Content) != 1 || response.Content[0].Type != "tool_call" {
		t.Fatalf("content = %+v, want one tool_call and no empty text block", response.Content)
	}
}

func TestAnthropicEmptyTextBlockStartIsDropped(t *testing.T) {
	// Some providers open a text content block and send no deltas before the next block.
	// Storing that empty block poisons every later turn: the replayed JSON omits `text`
	// and the provider rejects the whole conversation.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for _, event := range []string{
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"pong"}}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
			`data: {"type":"message_stop"}`,
		} {
			fmt.Fprint(w, event+"\n\n")
			flusher.Flush()
		}
	}))
	defer server.Close()

	provider := NewAnthropic(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	response, err := provider.Stream(context.Background(), Request{
		Messages:  []Message{{Role: "user", Content: []Block{{Type: "text", Text: "say pong"}}}},
		MaxTokens: 16,
	}, func(string) {})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	for _, block := range response.Content {
		if block.Type == "text" && block.Text == "" {
			t.Fatalf("content = %+v, want no empty text block", response.Content)
		}
	}
}

func TestAnthropicToolResultRoundTrip(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}`+"\n\n")
		fmt.Fprint(w, `data: {"type":"message_stop"}`+"\n\n")
	}))
	defer server.Close()

	provider := NewAnthropic(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	_, err := provider.Stream(context.Background(), Request{
		Messages: []Message{
			{Role: "user", Content: []Block{{Type: "text", Text: "run"}}},
			{Role: "assistant", Content: []Block{{Type: "tool_call", ToolCallID: "t1", ToolName: "run_command", Input: json.RawMessage(`{"command":"kubectl get pods"}`)}}},
			{Role: "user", Content: []Block{{Type: "tool_result", ToolCallID: "t1", Text: "NAME"}}},
		},
		MaxTokens: 16,
	}, func(string) {})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	raw, _ := json.Marshal(request["messages"])
	if !strings.Contains(string(raw), `"tool_result"`) || !strings.Contains(string(raw), `"tool_use_id":"t1"`) {
		t.Fatalf("messages = %s", raw)
	}
}
