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

func TestOpenAIWithheldResultHasNoErrorState(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		fmt.Fprint(w, "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	provider := NewOpenAI(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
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
	if strings.Contains(string(raw), `"is_error"`) || strings.Contains(string(raw), "c2VjcmV0") {
		t.Fatalf("withheld result exposed state: %s", raw)
	}
	if !strings.Contains(string(raw), `"role":"tool"`) {
		t.Fatalf("withheld result not a tool message: %s", raw)
	}
}

func TestOpenAIStreamTextAndToolCalls(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected request: %s %v", r.URL.Path, r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for _, chunk := range []string{
			`{"choices":[{"delta":{"content":"Checking "}}]}`,
			`{"choices":[{"delta":{"content":"pods"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"run_command","arguments":"{\"command\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"kubectl get pods\"}"}}]}}]}`,
			`{"choices":[{"finish_reason":"tool_calls"}]}`,
			`[DONE]`,
		} {
			fmt.Fprint(w, "data: "+chunk+"\n\n")
			flusher.Flush()
		}
	}))
	defer server.Close()

	var deltas []string
	provider := NewOpenAI(Config{BaseURL: server.URL, APIKey: "test-key", Model: "gpt-4o"})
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
	if len(response.Content) != 2 || response.Content[1].ToolName != "run_command" ||
		!strings.Contains(string(response.Content[1].Input), "kubectl get pods") {
		t.Fatalf("content = %+v", response.Content)
	}
	if response.StopReason != "tool_calls" {
		t.Fatalf("stop reason = %q", response.StopReason)
	}
	if fmt.Sprint(request["model"]) != "gpt-4o" || request["stream"] != true {
		t.Fatalf("request = %v", request)
	}
}

func TestOpenAIToolRoundTrip(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		fmt.Fprint(w, "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	provider := NewOpenAI(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	if _, err := provider.Stream(context.Background(), Request{
		System: "sys",
		Messages: []Message{
			{Role: "user", Content: []Block{{Type: "text", Text: "run"}}},
			{Role: "assistant", Content: []Block{{Type: "tool_call", ToolCallID: "t1", ToolName: "run_command", Input: json.RawMessage(`{"command":"kubectl get pods"}`)}}},
			{Role: "user", Content: []Block{{Type: "tool_result", ToolCallID: "t1", Text: "NAME"}}},
		},
		MaxTokens: 16,
	}, func(string) {}); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	raw, _ := json.Marshal(request["messages"])
	if !strings.Contains(string(raw), `"role":"tool"`) || !strings.Contains(string(raw), `"tool_call_id":"t1"`) {
		t.Fatalf("messages = %s", raw)
	}
	if !strings.Contains(string(raw), `"role":"system"`) {
		t.Fatalf("system message missing: %s", raw)
	}
}
