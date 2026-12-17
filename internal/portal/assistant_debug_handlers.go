package portal

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

const (
	assistantDebugDefaultLimit = 50
	assistantDebugMaxLimit     = 200
)

type assistantDebugStateResponse struct {
	Enabled   bool    `json:"enabled"`
	StartedAt *string `json:"started_at"`
	Runs      int64   `json:"runs"`
	Calls     int64   `json:"calls"`
}

type assistantDebugRunResponse struct {
	ID                string `json:"id"`
	ConversationID    string `json:"conversation_id"`
	ConversationTitle string `json:"conversation_title"`
	UserID            string `json:"user_id"`
	UserDisplayName   string `json:"user_display_name"`
	UserEmail         string `json:"user_email"`
	ClusterID         string `json:"cluster_id"`
	Cluster           string `json:"cluster"`
	Kind              string `json:"kind"`
	Provider          string `json:"provider"`
	Model             string `json:"model"`
	CreatedAt         string `json:"created_at"`
	CallCount         int64  `json:"call_count"`
	ErrorCount        int64  `json:"error_count"`
	DurationMS        int64  `json:"duration_ms"`
}

type assistantDebugCallSummaryResponse struct {
	ID         string `json:"id"`
	Step       int    `json:"step"`
	Error      string `json:"error"`
	Result     string `json:"result"`
	DurationMS int    `json:"duration_ms"`
	CreatedAt  string `json:"created_at"`
}

type assistantDebugConversationResponse struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	UserID          string `json:"user_id"`
	UserDisplayName string `json:"user_display_name"`
	UserEmail       string `json:"user_email"`
	ClusterID       string `json:"cluster_id"`
	Cluster         string `json:"cluster"`
	RunCount        int64  `json:"run_count"`
	CallCount       int64  `json:"call_count"`
	LastCapturedAt  string `json:"last_captured_at"`
}

func formatTime(value time.Time) string {
	return value.UTC().Format(time.RFC3339)
}

func assistantDebugState(s *store.AssistantDebugSettings, counts store.AssistantDebugCounts) assistantDebugStateResponse {
	state := assistantDebugStateResponse{
		Enabled: s != nil && s.EnabledAt != nil,
		Runs:    counts.Runs,
		Calls:   counts.Calls,
	}
	if s != nil && s.EnabledAt != nil {
		started := formatTime(*s.EnabledAt)
		state.StartedAt = &started
	}
	return state
}

func assistantDebugRunToResponse(run *store.AssistantLLMDebugRun) assistantDebugRunResponse {
	return assistantDebugRunResponse{
		ID:                run.ID.String(),
		ConversationID:    run.ConversationID.String(),
		ConversationTitle: run.ConversationTitle,
		UserID:            run.UserID.String(),
		UserDisplayName:   run.UserDisplayName,
		UserEmail:         run.UserEmail,
		ClusterID:         run.ClusterID.String(),
		Cluster:           run.ClusterName,
		Kind:              run.Kind,
		Provider:          run.Provider,
		Model:             run.Model,
		CreatedAt:         formatTime(run.CreatedAt),
		CallCount:         run.CallCount,
		ErrorCount:        run.ErrorCount,
		DurationMS:        run.DurationMS,
	}
}

func (s *Server) loadAssistantDebugState(w http.ResponseWriter, r *http.Request) (assistantDebugStateResponse, bool) {
	settings, err := s.db.GetAssistantDebugSettings(r.Context())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "could not load LLM debug settings")
		return assistantDebugStateResponse{}, false
	}
	counts, err := s.db.CountAssistantLLMDebugCaptured(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not count captured runs")
		return assistantDebugStateResponse{}, false
	}
	return assistantDebugState(settings, counts), true
}

// handleGetAssistantDebugState returns whether capture is on and how much is stored.
func (s *Server) handleGetAssistantDebugState(w http.ResponseWriter, r *http.Request) {
	state, ok := s.loadAssistantDebugState(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// handleSetAssistantDebug turns capture on or off. Starting while on keeps the original
// start time; there is no automatic stop.
func (s *Server) handleSetAssistantDebug(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if request.Enabled == nil {
		writeError(w, http.StatusBadRequest, "enabled is required")
		return
	}
	user := userFrom(r.Context())
	if _, err := s.db.SetAssistantDebugEnabled(r.Context(), *request.Enabled, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "could not update LLM debug settings")
		return
	}
	state, ok := s.loadAssistantDebugState(w, r)
	if !ok {
		return
	}
	action := "assistant.debug.stop"
	if *request.Enabled {
		action = "assistant.debug.start"
	}
	s.audit(r.Context(), action, "assistant_debug", "", map[string]any{
		"enabled": *request.Enabled,
	})
	writeJSON(w, http.StatusOK, state)
}

func parseDebugLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	value := strings.TrimSpace(r.URL.Query().Get("limit"))
	if value == "" {
		return assistantDebugDefaultLimit, true
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		writeError(w, http.StatusBadRequest, "limit must be a positive integer")
		return 0, false
	}
	if parsed > assistantDebugMaxLimit {
		parsed = assistantDebugMaxLimit
	}
	return parsed, true
}

func parseOptionalUUIDQuery(w http.ResponseWriter, r *http.Request, name string) (*uuid.UUID, bool) {
	value := strings.TrimSpace(r.URL.Query().Get(name))
	if value == "" {
		return nil, true
	}
	id, err := uuid.Parse(value)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid "+name)
		return nil, false
	}
	return &id, true
}

// handleListAssistantDebugConversations returns captured conversations for the filter
// picker. The query matches title, user email, or display name.
func (s *Server) handleListAssistantDebugConversations(w http.ResponseWriter, r *http.Request) {
	limit := assistantDebugDefaultLimit
	if value := strings.TrimSpace(r.URL.Query().Get("limit")); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if parsed > 100 {
			parsed = 100
		}
		limit = parsed
	}
	conversations, err := s.db.ListAssistantLLMDebugConversations(
		r.Context(), r.URL.Query().Get("query"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list captured conversations")
		return
	}
	response := make([]assistantDebugConversationResponse, 0, len(conversations))
	for _, conversation := range conversations {
		response = append(response, assistantDebugConversationResponse{
			ID:              conversation.ID.String(),
			Title:           conversation.Title,
			UserID:          conversation.UserID.String(),
			UserDisplayName: conversation.UserDisplayName,
			UserEmail:       conversation.UserEmail,
			ClusterID:       conversation.ClusterID.String(),
			Cluster:         conversation.ClusterName,
			RunCount:        conversation.RunCount,
			CallCount:       conversation.CallCount,
			LastCapturedAt:  formatTime(conversation.LastCapturedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": response})
}

// handleListAssistantDebugRuns returns captured runs newest first with optional
// conversation and user filters.
func (s *Server) handleListAssistantDebugRuns(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseDebugLimit(w, r)
	if !ok {
		return
	}
	conversationID, ok := parseOptionalUUIDQuery(w, r, "conversation_id")
	if !ok {
		return
	}
	userID, ok := parseOptionalUUIDQuery(w, r, "user_id")
	if !ok {
		return
	}
	var before *time.Time
	if value := strings.TrimSpace(r.URL.Query().Get("before")); value != "" {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			writeError(w, http.StatusBadRequest, "before must be RFC3339")
			return
		}
		before = &parsed
	}
	runs, total, err := s.db.ListAssistantLLMDebugRuns(r.Context(), store.AssistantLLMDebugRunFilter{
		ConversationID: conversationID,
		UserID:         userID,
		Before:         before,
		Limit:          limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list captured runs")
		return
	}
	response := make([]assistantDebugRunResponse, 0, len(runs))
	for i := range runs {
		response = append(response, assistantDebugRunToResponse(&runs[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": response, "total": total})
}

// handleGetAssistantDebugRun returns one run summary and its call metadata, without the
// large request/response payloads.
func (s *Server) handleGetAssistantDebugRun(w http.ResponseWriter, r *http.Request) {
	runID, ok := parseUUID(w, r, "runID")
	if !ok {
		return
	}
	run, err := s.db.GetAssistantLLMDebugRun(r.Context(), runID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "captured run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load captured run")
		return
	}
	calls, err := s.db.ListAssistantLLMDebugCallSummaries(r.Context(), runID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list captured calls")
		return
	}
	callResponses := make([]assistantDebugCallSummaryResponse, 0, len(calls))
	for _, call := range calls {
		callResponses = append(callResponses, assistantDebugCallSummaryResponse{
			ID:         call.ID.String(),
			Step:       call.Step,
			Error:      call.Error,
			Result:     call.Result,
			DurationMS: call.DurationMS,
			CreatedAt:  formatTime(call.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"run":   assistantDebugRunToResponse(run),
		"calls": callResponses,
	})
}

// handleGetAssistantDebugCall returns one call's full recorded request and response.
func (s *Server) handleGetAssistantDebugCall(w http.ResponseWriter, r *http.Request) {
	callID, ok := parseUUID(w, r, "callID")
	if !ok {
		return
	}
	call, err := s.db.GetAssistantLLMDebugCall(r.Context(), callID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "captured call not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load captured call")
		return
	}
	s.audit(r.Context(), "assistant.debug.call.view", "assistant_debug_call", call.ID.String(), map[string]any{
		"run_id": call.RunID.String(),
		"step":   call.Step,
	})
	response := json.RawMessage(call.Response)
	if len(response) == 0 {
		response = nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"call": map[string]any{
			"id":          call.ID.String(),
			"run_id":      call.RunID.String(),
			"step":        call.Step,
			"error":       call.Error,
			"result":      call.Result,
			"duration_ms": call.DurationMS,
			"created_at":  formatTime(call.CreatedAt),
			"request":     call.Request,
			"response":    response,
		},
	})
}

// handleClearAssistantDebugCalls removes every captured run and call. Capture mode is
// unchanged, so if it is still on, later calls appear normally.
func (s *Server) handleClearAssistantDebugCalls(w http.ResponseWriter, r *http.Request) {
	cleared, err := s.db.ClearAssistantLLMDebugCalls(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not clear captured calls")
		return
	}
	s.audit(r.Context(), "assistant.debug.clear", "assistant_debug", "", map[string]any{
		"runs":  cleared.Runs,
		"calls": cleared.Calls,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"runs":  cleared.Runs,
		"calls": cleared.Calls,
	})
}
