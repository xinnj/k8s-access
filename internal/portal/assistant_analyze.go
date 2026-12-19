package portal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/store"
)

// analyzeExcerptBytes is the head and tail budget sent to the provider. It matches an
// analysis turn so the consent click buys exactly the same visibility, no more.
const analyzeExcerptBytes = 16 * 1024

const (
	// analyzeDefaultQuestion is what a blank composer sends.
	analyzeDefaultQuestion = "What does the output tell you?"
	// analyzeQuestionMaxRunes bounds one typed requirement so a paste cannot fill the
	// prompt. Runes, not bytes, so a non-Latin question gets the same allowance.
	analyzeQuestionMaxRunes = 2000
)

var errQuestionTooLong = errors.New("question is too long")

// analyzeQuestion trims the requirement and applies the default and the cap.
func analyzeQuestion(raw string) (string, error) {
	question := strings.TrimSpace(raw)
	if question == "" {
		return analyzeDefaultQuestion, nil
	}
	if utf8.RuneCountInString(question) > analyzeQuestionMaxRunes {
		return "", errQuestionTooLong
	}
	return question, nil
}

// analyzePrompt builds the user turn that carries one command's output and the user's
// requirement to the model. The question is already normalized.
func analyzePrompt(run *store.ToolRun, question string) string {
	excerpt := assistant.Excerpt(run.Output, analyzeExcerptBytes, analyzeExcerptBytes)
	exit := "unknown"
	if run.ExitCode != nil {
		exit = fmt.Sprintf("%d", *run.ExitCode)
	}
	var builder strings.Builder
	builder.WriteString("I ran this command in the cluster console and want your help with the output.\n\n")
	builder.WriteString("Command:\n```\n")
	builder.WriteString(run.Command)
	builder.WriteString("\n```\n\nOutput (exit code ")
	builder.WriteString(exit)
	builder.WriteString("):\n```\n")
	builder.WriteString(excerpt)
	builder.WriteString("\n```\n\n")
	if question == analyzeDefaultQuestion {
		builder.WriteString(analyzeDefaultQuestion)
	} else {
		builder.WriteString("My question: ")
		builder.WriteString(question)
	}
	return builder.String()
}

// handleAssistantAnalyze turns one typed command's stored output into a chat turn. The
// stored run is not modified (D39): the output enters the conversation once, as the text of
// a new user message, and later turns see it only as ordinary history.
func (s *Server) handleAssistantAnalyze(w http.ResponseWriter, r *http.Request) {
	conversationID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	runID, ok := parseUUID(w, r, "runID")
	if !ok {
		return
	}
	// The body is optional: older clients post nothing and get the default question.
	var request struct {
		Question string `json:"question"`
		Language string `json:"language"`
		Skill    string `json:"skill"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	question, err := analyzeQuestion(request.Question)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	language, err := assistantLanguage(request.Language)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid language")
		return
	}
	user := userFrom(r.Context())

	run, err := s.db.GetToolRunForUser(r.Context(), runID, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "tool run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the command")
		return
	}
	if run.ConversationID != conversationID {
		writeError(w, http.StatusNotFound, "tool run not found")
		return
	}
	// The UI hides the action on sensitive runs; this is the boundary (D41).
	if run.Sensitive {
		writeError(w, http.StatusForbidden, "sensitive output cannot be sent to the AI")
		return
	}
	enabled, err := s.aiEnabled(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load assistant settings")
		return
	}
	if !enabled {
		writeError(w, http.StatusConflict, "AI is disabled by an administrator")
		return
	}
	allowed, err := s.aiAllowedFor(r.Context(), user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load assistant settings")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "AI is not enabled for your groups")
		return
	}
	conversation, err := s.db.GetConversationForUser(r.Context(), conversationID, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load conversation")
		return
	}
	// Analyze is a cost-bearing provider call, so it shares the chat budget (D31). The
	// check sits after the eligibility checks so a refused request costs no quota.
	if !s.messageLimiter.Allow(user.ID.String()) {
		writeError(w, http.StatusTooManyRequests, "too many assistant messages; try again in a minute")
		return
	}
	providerImpl, meta, err := s.assistantProvider(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, "assistant is not configured")
		return
	}

	// Analyze has no browser timezone to pass; the log prompt then defaults to UTC.
	s.startChatRun(w, r, conversation, user, analyzePrompt(run, question), question, "", language, providerImpl, "analyze", meta, strings.TrimSpace(request.Skill))
}
