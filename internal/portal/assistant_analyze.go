package portal

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/store"
)

// analyzeExcerptBytes is the head and tail budget sent to the provider. It matches an
// analysis turn so the consent click buys exactly the same visibility, no more.
const analyzeExcerptBytes = 16 * 1024

// analyzePrompt builds the user turn that carries one command's output to the model.
func analyzePrompt(run *store.ToolRun) string {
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
	builder.WriteString("\n```\n\nWhat does the output tell you?")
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
	if conversation.Status != "active" {
		writeError(w, http.StatusConflict, "conversation is archived")
		return
	}
	providerImpl, err := s.assistantProvider(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, "assistant is not configured")
		return
	}

	s.startChatRun(w, r, conversation, user, analyzePrompt(run), providerImpl)
}
