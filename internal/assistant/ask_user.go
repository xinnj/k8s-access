package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

const (
	// AskUserToolName is the tool the model calls to ask the user a question mid-run.
	AskUserToolName = "ask_user"
	// defaultMaxQuestions caps ask_user calls per run, like the wait tool's cap.
	defaultMaxQuestions = 5
	maxQuestionRunes    = 500
	maxQuestionOptions  = 4
	minQuestionOptions  = 2
	maxOptionRunes      = 120
)

// AskRequest is one question awaiting the user's answer.
type AskRequest struct {
	ToolCallID string
	Question   string
	Options    []string
}

// Asker pauses the run and waits for the user's answer to one ask_user call.
// answered is false when the run was stopped or the connection dropped first.
type Asker interface {
	Ask(ctx context.Context, req AskRequest) (answer string, answered bool, err error)
}

// AskUserTool configures the ask_user tool for one run. Nil leaves the tool out.
type AskUserTool struct {
	Asker   Asker
	MaxAsks int // zero => defaultMaxQuestions
	// ConversationID lets the client post the answer even when the question arrived
	// before the page learned the conversation id.
	ConversationID string
}

type askUserInput struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

type questionState struct {
	asked int
}

func askUserToolDefinition() provider.Tool {
	return provider.Tool{
		Name: AskUserToolName,
		Description: "Ask the user one short clarifying question when the request is ambiguous " +
			"and the answer changes what you do next. Give 2-4 short options when the choices " +
			"are known; the user can always type any other answer. The result is " +
			"\"user answered: <text>\" or \"the user did not answer\". Do not use it to ask " +
			"permission for a mutation: the confirmation card handles that.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"question": {"type": "string", "description": "One short question for the user."},
				"options": {"type": "array", "items": {"type": "string"}, "minItems": 2, "maxItems": 4, "description": "Optional short choices; the user can also type any answer."}
			},
			"required": ["question"],
			"additionalProperties": false
		}`),
	}
}

// validateAskInput checks the model's ask_user arguments. The returned options are
// trimmed; the error names the problem for the model-facing tool_result.
func validateAskInput(input askUserInput) (question string, options []string, err error) {
	question = strings.TrimSpace(input.Question)
	if question == "" {
		return "", nil, fmt.Errorf("invalid ask_user input: question is required")
	}
	if utf8.RuneCountInString(question) > maxQuestionRunes {
		return "", nil, fmt.Errorf("invalid ask_user input: question is longer than %d characters", maxQuestionRunes)
	}
	if len(input.Options) == 0 {
		return question, nil, nil
	}
	if len(input.Options) < minQuestionOptions || len(input.Options) > maxQuestionOptions {
		return "", nil, fmt.Errorf("invalid ask_user input: options must be 2 to %d items", maxQuestionOptions)
	}
	seen := make(map[string]bool, len(input.Options))
	for _, raw := range input.Options {
		option := strings.TrimSpace(raw)
		if option == "" {
			return "", nil, fmt.Errorf("invalid ask_user input: options must not be empty")
		}
		if utf8.RuneCountInString(option) > maxOptionRunes {
			return "", nil, fmt.Errorf("invalid ask_user input: an option is longer than %d characters", maxOptionRunes)
		}
		if seen[option] {
			return "", nil, fmt.Errorf("invalid ask_user input: duplicate option %q", option)
		}
		seen[option] = true
		options = append(options, option)
	}
	return question, options, nil
}

func runAskUser(ctx context.Context, cfg AgentConfig, call provider.Block, state *questionState, emit func(Event)) provider.Block {
	if cfg.Ask == nil || cfg.Ask.Asker == nil {
		return toolResult(call.ToolCallID, "ask_user is not available in this run", true)
	}
	maxAsks := cfg.Ask.MaxAsks
	if maxAsks <= 0 {
		maxAsks = defaultMaxQuestions
	}
	state.asked++
	if state.asked > maxAsks {
		return toolResult(call.ToolCallID,
			fmt.Sprintf("question limit reached for this run (%d questions)", maxAsks), true)
	}
	var input askUserInput
	if err := json.Unmarshal(call.Input, &input); err != nil {
		return toolResult(call.ToolCallID, "invalid ask_user input", true)
	}
	question, options, err := validateAskInput(input)
	if err != nil {
		return toolResult(call.ToolCallID, err.Error(), true)
	}

	emit(Event{
		Type: "question_required", ConversationID: cfg.Ask.ConversationID,
		ToolCallID: call.ToolCallID, Question: question, Options: options,
	})
	answer, answered, err := cfg.Ask.Asker.Ask(ctx, AskRequest{
		ToolCallID: call.ToolCallID, Question: question, Options: options,
	})
	if err != nil || !answered {
		emit(Event{Type: "question_answered", ToolCallID: call.ToolCallID, Status: "interrupted"})
		return toolResult(call.ToolCallID, "the user did not answer", true)
	}
	emit(Event{Type: "question_answered", ToolCallID: call.ToolCallID, Answer: answer, Status: "answered"})
	return toolResult(call.ToolCallID, "user answered: "+answer, false)
}
