package portal

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

// relevanceExcerptBytes bounds each text side of the relevance check. The check reads only
// the last exchange and the new input; the full history never enters this request.
const relevanceExcerptBytes = 2 * 1024

// relevanceTimeout bounds the check's provider call. A check that takes longer fails open.
const relevanceTimeout = 15 * time.Second

// suggestNewConversation asks the model whether the new message belongs to a different
// topic than the current conversation's previous exchange. It returns false whenever it
// cannot tell (no history, provider failure, unparseable answer), so the run starts in the
// current conversation as before. It never stores anything.
func (s *Server) suggestNewConversation(ctx context.Context, conversationID uuid.UUID, content string) bool {
	previous, ok := s.previousExchange(ctx, conversationID)
	if !ok {
		return false
	}
	providerImpl, _, err := s.assistantProvider(ctx)
	if err != nil {
		return false
	}
	maxTokens := predictionMaxTokens
	if settings, err := s.db.GetLLMSettings(ctx); err == nil && settings.MaxOutputTokens > 0 {
		maxTokens = settings.MaxOutputTokens
	}
	checkCtx, cancel := context.WithTimeout(ctx, relevanceTimeout)
	defer cancel()
	userText := "Previous exchange: " + assistant.Excerpt(previous, relevanceExcerptBytes, 0) +
		"\nNew input: " + assistant.Excerpt(content, relevanceExcerptBytes, 0)
	response, err := providerImpl.Stream(checkCtx, provider.Request{
		System:    assistant.RelevancePrompt,
		Messages:  []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: userText}}}},
		MaxTokens: maxTokens,
	}, nil)
	if err != nil {
		return false
	}
	return parseRelevanceAnswer(responseText(response))
}

// parseRelevanceAnswer reads the one-word relevance verdict. Anything that is not clearly
// "new" is treated as "same" so a malformed answer never interrupts the user. Surrounding
// punctuation and quotes are ignored: a model may write "new.", `new` or **new**.
func parseRelevanceAnswer(text string) bool {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(text)))
	if len(fields) == 0 {
		return false
	}
	word := strings.Trim(fields[0], "`*\"'“”‘’.,;:!?。，：；")
	return word == "new"
}

// storedBlock covers both the provider's capitalised JSON fields and the console's
// lowercase ones; stored messages contain a mix.
type storedBlock struct {
	Type    string `json:"type"`
	TypeCap string `json:"Type"`
	Text    string `json:"text"`
	TextCap string `json:"Text"`
}

func blockKind(block storedBlock) string {
	if block.Type != "" {
		return block.Type
	}
	return block.TypeCap
}

func blockText(block storedBlock) string {
	if block.Text != "" {
		return block.Text
	}
	return block.TextCap
}

// previousExchange returns the last stored user message and the first assistant text
// reply after it, joined as one short string. It reads only assistant_messages: tool
// runs, log searches and MCP calls are not needed for a topic comparison, and skipping
// them keeps the check small even on a long conversation.
func (s *Server) previousExchange(ctx context.Context, conversationID uuid.UUID) (string, bool) {
	messages, err := s.db.ListMessages(ctx, conversationID)
	if err != nil {
		return "", false
	}
	lastUser := -1
	userText := ""
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		if text := messageText(messages[i].Content); text != "" {
			lastUser = i
			userText = text
			break
		}
	}
	if lastUser < 0 {
		return "", false
	}
	assistantText := ""
	for i := lastUser + 1; i < len(messages); i++ {
		if messages[i].Role != "assistant" {
			continue
		}
		if text := messageText(messages[i].Content); text != "" {
			assistantText = text
			break
		}
	}
	if assistantText == "" {
		return "", false
	}
	return userText + "\n" + assistantText, true
}

// messageText joins the text blocks of one stored message. Tool calls and tool results
// are ignored: only the human/assistant prose describes the topic.
func messageText(raw json.RawMessage) string {
	var blocks []storedBlock
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if blockKind(block) != "text" {
			continue
		}
		if text := strings.TrimSpace(blockText(block)); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}
