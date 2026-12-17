package portal

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

// predictionMaxTokens is the fallback budget. The configured max output tokens are used
// when available: reasoning models spend tokens before their first content block, and a
// small budget returns an empty prediction.
const predictionMaxTokens = 1024

// handleAssistantPredict returns one likely next user message for a conversation. It is
// advisory: a provider failure returns no prediction, because the composer shows the text
// as a placeholder and must never block typing.
func (s *Server) handleAssistantPredict(w http.ResponseWriter, r *http.Request) {
	conversationID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	language, err := assistantLanguage(r.URL.Query().Get("language"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid language")
		return
	}
	user := userFrom(r.Context())
	if _, err := s.db.GetConversationForUser(r.Context(), conversationID, user.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load conversation")
		return
	}
	// The context builder applies the normal rules: typed and display-only output is
	// withheld (D30), and sensitive output never enters the prompt.
	messages, err := s.conversationMessages(r.Context(), conversationID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load the conversation")
		return
	}
	// Only an answer from the model can suggest the next user step.
	if len(messages) == 0 || messages[len(messages)-1].Role != "assistant" {
		writeJSON(w, http.StatusOK, map[string]string{"prediction": ""})
		return
	}
	if !s.messageLimiter.Allow(user.ID.String()) {
		writeError(w, http.StatusTooManyRequests, "too many assistant messages; try again in a minute")
		return
	}
	providerImpl, _, err := s.assistantProvider(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, "assistant is not configured")
		return
	}

	// The tail is enough; older turns add cost without changing the likely next message.
	if len(messages) > 20 {
		messages = messages[len(messages)-20:]
	}
	messages = append(messages, provider.Message{
		Role:    "user",
		Content: []provider.Block{{Type: "text", Text: "Predict my next message."}},
	})
	maxTokens := predictionMaxTokens
	if settings, err := s.db.GetLLMSettings(r.Context()); err == nil && settings.MaxOutputTokens > 0 {
		maxTokens = settings.MaxOutputTokens
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	response, err := providerImpl.Stream(ctx, provider.Request{
		System:    assistant.PredictionPromptFor(language),
		Messages:  messages,
		MaxTokens: maxTokens,
	}, nil)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"prediction": ""})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"prediction": cleanPrediction(responseText(response))})
}

// responseText joins the text blocks of one provider reply.
func responseText(response *provider.Response) string {
	if response == nil {
		return ""
	}
	var b strings.Builder
	for _, block := range response.Content {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

// cleanPrediction keeps the first line, drops wrapping quotes, and bounds the length so a
// runaway model cannot fill the composer's placeholder.
func cleanPrediction(text string) string {
	text = strings.TrimSpace(text)
	if index := strings.IndexByte(text, '\n'); index >= 0 {
		text = strings.TrimSpace(text[:index])
	}
	text = strings.Trim(text, "`\"'")
	const maxLength = 160
	if len(text) > maxLength {
		text = strings.TrimSpace(text[:maxLength])
	}
	return text
}
