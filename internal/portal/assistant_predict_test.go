package portal

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestAssistantPrediction(t *testing.T) {
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("There are pods."),
		textTurn("kubectl describe pod api-7f9"),
	}, nil)
	run := startAssistantRun(t, ts, login, conversationID, "what pods exist?")
	if run.StatusCode != http.StatusOK {
		t.Fatalf("chat status = %d", run.StatusCode)
	}
	_ = readBody(t, run)

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/predict", nil, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("predict status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	var body struct {
		Prediction string `json:"prediction"`
	}
	decodeJSON(t, resp, &body)
	if body.Prediction != "kubectl describe pod api-7f9" {
		t.Fatalf("prediction = %q", body.Prediction)
	}
	if fake.calls != 2 {
		t.Fatalf("provider calls = %d, want chat + prediction", fake.calls)
	}
	if !strings.Contains(fake.requests[1].System, "predict") {
		t.Fatalf("prediction request system prompt = %q", fake.requests[1].System)
	}
	// Reasoning models spend tokens before their first content block; a tiny budget
	// yields an empty prediction.
	if fake.requests[1].MaxTokens < 1024 {
		t.Fatalf("prediction max tokens = %d, want at least 1024", fake.requests[1].MaxTokens)
	}
}

func TestAssistantPredictionWithoutAModelTurn(t *testing.T) {
	// A conversation with no messages has nothing to predict, and costs no provider call.
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("unused"),
	}, nil)
	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/predict", nil, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("predict status = %d", resp.StatusCode)
	}
	var body struct {
		Prediction string `json:"prediction"`
	}
	decodeJSON(t, resp, &body)
	if body.Prediction != "" {
		t.Fatalf("prediction = %q, want empty", body.Prediction)
	}
	if fake.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", fake.calls)
	}

	// A typed command leaves a user message last; the model has not answered it.
	if _, err := ts.db.AppendMessage(context.Background(), store.NewMessage{
		ConversationID: mustUUID(t, conversationID),
		Role:           "user",
		Content:        mustJSON([]map[string]string{{"type": "text", "text": "kubectl get pods"}}),
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	resp = ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/predict", nil, login.CSRFToken)
	decodeJSON(t, resp, &body)
	if body.Prediction != "" || fake.calls != 0 {
		t.Fatalf("prediction = %q, calls = %d; want empty and no call", body.Prediction, fake.calls)
	}
}

func TestAssistantPredictionWithholdsDisplayOnlyOutput(t *testing.T) {
	// D30: a display-only run's output never enters the model context, including the
	// prediction request.
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		toolTurnDisplay("kubectl get secret db"),
		textTurn("Shown above."),
		textTurn("kubectl describe pod api-7f9"),
	}, []assistant.ExecResult{{ExitCode: 0}})
	run := startAssistantRun(t, ts, login, conversationID, "show me the secret")
	_ = readBody(t, run)

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/predict", nil, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("predict status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if len(fake.requests) != 3 {
		t.Fatalf("provider calls = %d, want 3", len(fake.requests))
	}
	for _, message := range fake.requests[2].Messages {
		for _, block := range message.Content {
			if strings.Contains(block.Text, "NAME READY") {
				t.Fatalf("prediction request leaked output: %q", block.Text)
			}
		}
	}
}

func TestAssistantPredictionRequiresAuth(t *testing.T) {
	ts := newAPITestServer(t, nil)
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations/00000000-0000-0000-0000-000000000000/predict", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous predict status = %d, want 401", resp.StatusCode)
	}
	_ = readBody(t, resp)
}

func TestAssistantPredictionLanguage(t *testing.T) {
	ts, login, fake, _, conversationID := setupAssistantRun(t, []provider.Response{
		textTurn("There are pods."),
		textTurn("kubectl get pods"),
	}, nil)
	run := startAssistantRun(t, ts, login, conversationID, "what pods exist?")
	if run.StatusCode != http.StatusOK {
		t.Fatalf("chat status = %d", run.StatusCode)
	}
	_ = readBody(t, run)

	resp := ts.doJSON(t, http.MethodPost,
		"/api/v1/me/assistant/conversations/"+conversationID+"/predict?language=zh-CN", nil, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("predict status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	_ = readBody(t, resp)
	if len(fake.requests) < 2 {
		t.Fatalf("provider calls = %d, want chat + prediction", len(fake.requests))
	}
	if !strings.Contains(fake.requests[1].System, "Simplified Chinese") {
		t.Fatalf("prediction request system prompt = %q", fake.requests[1].System)
	}
}
