package portal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

// consoleAvailable reports whether commands can run at all: an executor socket and the
// internal gateway URL. It does not read the database, so a console works with no LLM.
func (s *Server) consoleAvailable(ctx context.Context) (bool, error) {
	return s.cfg.AssistantGatewayURL != "" && s.cfg.AssistantExecutorSocket != "", nil
}

// aiEnabled reports whether chat can run: the console, plus an enabled provider setting.
func (s *Server) aiEnabled(ctx context.Context) (bool, error) {
	configured, err := s.consoleAvailable(ctx)
	if err != nil || !configured {
		return false, err
	}
	settings, err := s.db.GetLLMSettings(ctx)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return settings.Enabled, nil
}

// aiAllowedFor reports whether this user may use AI at all. Administrators always may;
// everyone else needs a group with ai_access (D44, D45).
func (s *Server) aiAllowedFor(ctx context.Context, user *store.User) (bool, error) {
	if user == nil {
		return false, nil
	}
	if s.effectiveAdmin(user, sessionFrom(ctx)) {
		return true, nil
	}
	return s.db.UserHasGroupAIAccess(ctx, user.ID)
}

// aiEnabledFor combines the deployment-wide switch with the user's group permission.
func (s *Server) aiEnabledFor(ctx context.Context, user *store.User) (bool, error) {
	enabled, err := s.aiEnabled(ctx)
	if err != nil || !enabled {
		return false, err
	}
	return s.aiAllowedFor(ctx, user)
}

// requireAssistant wraps a handler with the AI-enabled check.
func (s *Server) requireAssistant(next http.HandlerFunc) http.Handler {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		console, err := s.consoleAvailable(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load assistant settings")
			return
		}
		if !console {
			writeError(w, http.StatusConflict, "the cluster console is not configured")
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
		allowed, err := s.aiAllowedFor(r.Context(), userFrom(r.Context()))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load assistant settings")
			return
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "AI is not enabled for your groups")
			return
		}
		next(w, r)
	})
}

// requireConsole wraps a handler with the console-availability check only. Conversation
// creation needs a place to keep typed commands; it does not need the model (D50).
func (s *Server) requireConsole(next http.HandlerFunc) http.Handler {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		console, err := s.consoleAvailable(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load assistant settings")
			return
		}
		if !console {
			writeError(w, http.StatusConflict, "the cluster console is not configured")
			return
		}
		next(w, r)
	})
}

func (s *Server) handleAssistantStatus(w http.ResponseWriter, r *http.Request) {
	settings, err := s.db.GetLLMSettings(r.Context())
	configured := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "could not load assistant settings")
		return
	}
	console, err := s.consoleAvailable(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load assistant settings")
		return
	}
	allowed, err := s.aiAllowedFor(r.Context(), userFrom(r.Context()))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load assistant settings")
		return
	}
	// An inaccessible provider row is still "configured"; the chip distinguishes "switched
	// off" from "not set up" (D48).
	aiOn := console && configured && allowed && settings.Enabled
	response := map[string]any{
		"enabled":           aiOn,
		"configured":        configured,
		"console_available": console,
		"ai_allowed":        allowed,
		"ai_enabled":        aiOn,
	}
	// The console shows the retention cap beside its conversation count; 0 is unlimited.
	// A read error omits the field rather than claim a wrong number.
	if limit, known := s.conversationLimit(r.Context()); known {
		response["conversation_limit"] = limit
	}
	writeJSON(w, http.StatusOK, response)
}

// conversationLimit is the per-user, per-cluster conversation cap (0 = unlimited). Like
// the retention worker, a missing settings row falls back to the migration default.
func (s *Server) conversationLimit(ctx context.Context) (int, bool) {
	settings, err := s.db.GetRetentionSettings(ctx)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return defaultConversationLimit, true
		}
		return 0, false
	}
	return settings.ConversationLimit, true
}

type assistantClusterResponse struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	LogsAvailable bool   `json:"logs_available"`
}

// logsAvailable reports whether the user could search this cluster's logs: an enabled
// source plus a log-search scope. A wildcard or cluster-admin grant means every collected
// namespace, so `all` counts as a non-empty scope.
func (s *Server) logsAvailable(ctx context.Context, userID, clusterID uuid.UUID) (bool, error) {
	source, err := s.db.GetLogSource(ctx, clusterID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if !source.Enabled {
		return false, nil
	}
	namespaces, all, err := s.logScopeFor(ctx, userID, clusterID)
	if err != nil {
		return false, err
	}
	return all || len(namespaces) > 0, nil
}

func (s *Server) handleAssistantClusters(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	grants, err := s.db.ListUserClusterGrants(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load cluster access")
		return
	}
	seen := make(map[uuid.UUID]bool)
	clusters := make([]assistantClusterResponse, 0)
	for _, grant := range grants {
		if seen[grant.ClusterID] || grant.ClusterDisabled {
			continue
		}
		if grant.ValidationState != store.ValidationReady {
			continue
		}
		seen[grant.ClusterID] = true
		available, err := s.logsAvailable(r.Context(), user.ID, grant.ClusterID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load log search access")
			return
		}
		clusters = append(clusters, assistantClusterResponse{
			ID: grant.ClusterID.String(), Name: grant.ClusterName, Description: grant.Description,
			LogsAvailable: available,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"clusters": clusters})
}

type conversationResponse struct {
	ID             string `json:"id"`
	ClusterID      string `json:"cluster_id"`
	ClusterName    string `json:"cluster_name"`
	Title          string `json:"title"`
	CreatedAt      any    `json:"created_at"`
	UpdatedAt      any    `json:"updated_at"`
	LastActivityAt any    `json:"last_activity_at"`
}

func conversationToResponse(conversation *store.Conversation) conversationResponse {
	return conversationResponse{
		ID:             conversation.ID.String(),
		ClusterID:      conversation.ClusterID.String(),
		ClusterName:    conversation.ClusterName,
		Title:          conversation.Title,
		CreatedAt:      conversation.CreatedAt,
		UpdatedAt:      conversation.UpdatedAt,
		LastActivityAt: conversation.LastActivityAt,
	}
}

// logSearchResponse exposes one stored search to the console. The conversation and
// message ids stay internal; the console addresses a search through its tool call.
type logSearchResponse struct {
	ID           string          `json:"id"`
	ToolCallID   string          `json:"tool_call_id"`
	Query        json.RawMessage `json:"query"`
	Summary      string          `json:"summary"`
	Mode         string          `json:"mode"`
	Status       string          `json:"status"`
	TotalHits    *int64          `json:"total_hits"`
	ReturnedHits *int            `json:"returned_hits"`
	Truncated    bool            `json:"truncated"`
	Output       string          `json:"output"`
	CreatedAt    time.Time       `json:"created_at"`
	FinishedAt   *time.Time      `json:"finished_at"`
}

func logSearchToResponse(search *store.LogSearch) logSearchResponse {
	return logSearchResponse{
		ID:           search.ID.String(),
		ToolCallID:   search.ToolCallID,
		Query:        search.Query,
		Summary:      search.Summary,
		Mode:         search.Mode,
		Status:       search.Status,
		TotalHits:    search.TotalHits,
		ReturnedHits: search.ReturnedHits,
		Truncated:    search.Truncated,
		Output:       search.Output,
		CreatedAt:    search.CreatedAt,
		FinishedAt:   search.FinishedAt,
	}
}

// mcpCallResponse exposes one stored MCP call to the console. The conversation and
// message ids stay internal; the console addresses a call through its tool call.
type mcpCallResponse struct {
	ID          string          `json:"id"`
	ToolCallID  string          `json:"tool_call_id"`
	Server      string          `json:"server"`
	Tool        string          `json:"tool"`
	Arguments   json.RawMessage `json:"arguments"`
	AutoRun     bool            `json:"auto_run"`
	Status      string          `json:"status"`
	IsError     bool            `json:"is_error"`
	Output      string          `json:"output"`
	OutputBytes int64           `json:"output_bytes"`
	Reason      string          `json:"reason"`
	CreatedAt   time.Time       `json:"created_at"`
	StartedAt   *time.Time      `json:"started_at,omitempty"`
	FinishedAt  *time.Time      `json:"finished_at,omitempty"`
}

func mcpCallToResponse(call *store.MCPCall) mcpCallResponse {
	return mcpCallResponse{
		ID:          call.ID.String(),
		ToolCallID:  call.ToolCallID,
		Server:      call.ServerName,
		Tool:        call.ToolName,
		Arguments:   call.Arguments,
		AutoRun:     call.AutoRun,
		Status:      call.Status,
		IsError:     call.IsError,
		Output:      call.Output,
		OutputBytes: call.OutputBytes,
		Reason:      call.Reason,
		CreatedAt:   call.CreatedAt,
		StartedAt:   call.StartedAt,
		FinishedAt:  call.FinishedAt,
	}
}

func (s *Server) handleAssistantListConversations(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	var clusterID *uuid.UUID
	if value := strings.TrimSpace(r.URL.Query().Get("cluster_id")); value != "" {
		parsed, err := uuid.Parse(value)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid cluster_id")
			return
		}
		clusterID = &parsed
	}
	conversations, err := s.db.ListConversationsForUser(r.Context(), user.ID, clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list conversations")
		return
	}
	result := make([]conversationResponse, 0, len(conversations))
	for i := range conversations {
		result = append(result, conversationToResponse(&conversations[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": result})
}

func (s *Server) handleAssistantCreateConversation(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ClusterID string `json:"cluster_id"`
		Title     string `json:"title"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	clusterID, err := uuid.Parse(strings.TrimSpace(request.ClusterID))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cluster_id")
		return
	}
	user := userFrom(r.Context())
	hasAccess, err := s.db.UserHasClusterAccess(r.Context(), user.ID, clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check cluster access")
		return
	}
	if !hasAccess {
		writeError(w, http.StatusForbidden, "no access to this cluster")
		return
	}
	cluster, err := s.db.GetCluster(r.Context(), clusterID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return
	}
	if cluster.Disabled || cluster.ValidationState != store.ValidationReady {
		writeError(w, http.StatusConflict, "cluster is not ready")
		return
	}
	// A cluster without an assistant grant is forbidden even if some other grant
	// exists, because the conversation's commands run under the same RBAC.
	grants, err := s.db.ListUserClusterGrants(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check cluster access")
		return
	}
	hasGrant := false
	for _, grant := range grants {
		if grant.ClusterID == clusterID {
			hasGrant = true
			break
		}
	}
	if !hasGrant {
		writeError(w, http.StatusForbidden, "no access to this cluster")
		return
	}
	conversation, err := s.db.CreateConversation(r.Context(), store.CreateConversationParams{
		UserID: user.ID, ClusterID: clusterID, Title: strings.TrimSpace(request.Title),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create conversation")
		return
	}
	s.pruneConversationsAfterCreate(r.Context(), user.ID, clusterID, conversation.ID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"conversation": conversationToResponse(conversation),
	})
}

func (s *Server) handleAssistantGetConversation(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	conversation, err := s.db.GetConversationForUser(r.Context(), id, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load conversation")
		return
	}
	messages, err := s.db.ListMessages(r.Context(), conversation.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load messages")
		return
	}
	runs, err := s.db.ListToolRuns(r.Context(), conversation.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load tool runs")
		return
	}
	searches, err := s.db.ListLogSearches(r.Context(), conversation.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load log searches")
		return
	}
	logSearches := make([]logSearchResponse, 0, len(searches))
	for i := range searches {
		logSearches = append(logSearches, logSearchToResponse(&searches[i]))
	}
	calls, err := s.db.ListMCPCalls(r.Context(), conversation.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load MCP calls")
		return
	}
	mcpCalls := make([]mcpCallResponse, 0, len(calls))
	for i := range calls {
		mcpCalls = append(mcpCalls, mcpCallToResponse(&calls[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"conversation": conversationToResponse(conversation),
		"active_run":   s.hasActiveRun(conversation.ID),
		"messages":     messages,
		"tool_runs":    runs,
		"log_searches": logSearches,
		"mcp_calls":    mcpCalls,
	})
}

// handleAssistantRewind deletes everything after the run whose user message is named.
// Commands already applied to the cluster are not undone.
func (s *Server) handleAssistantRewind(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		RunMessageID string `json:"run_message_id"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	runMessageID, err := uuid.Parse(request.RunMessageID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "run_message_id must be a message id")
		return
	}
	user := userFrom(r.Context())
	conversation, err := s.db.GetConversationForUser(r.Context(), id, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load conversation")
		return
	}
	if err := s.runs.reserve(conversation.ID, user.ID); err != nil {
		if errors.Is(err, errRunActive) {
			writeError(w, http.StatusConflict, "the assistant is still working")
			return
		}
		writeError(w, http.StatusConflict, "could not rewind the conversation")
		return
	}
	defer s.runs.finish(conversation.ID)
	if err := s.db.RewindConversation(r.Context(), conversation.ID, runMessageID); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "message not found")
		case errors.Is(err, store.ErrNotRunMessage):
			writeError(w, http.StatusBadRequest, "run_message_id must be a user message")
		case errors.Is(err, store.ErrNothingToRewind):
			writeError(w, http.StatusBadRequest, "there is no later run to remove")
		default:
			writeError(w, http.StatusInternalServerError, "could not rewind the conversation")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAssistantUpdateConversation(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		Title *string `json:"title"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	user := userFrom(r.Context())
	conversation, err := s.db.UpdateConversation(r.Context(), id, user.ID, request.Title)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not update conversation")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversation": conversationToResponse(conversation)})
}

func (s *Server) handleAssistantDeleteConversation(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	conversation, err := s.db.GetConversationForUser(r.Context(), id, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load conversation")
		return
	}
	if err := s.db.DeleteConversationForUser(r.Context(), id, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "could not delete conversation")
		return
	}
	if _, err := s.db.Pool.Exec(r.Context(), `
		DELETE FROM kubeconfigs
		WHERE source = 'assistant' AND user_id = $1 AND cluster_id = $2`,
		user.ID, conversation.ClusterID); err != nil {
		s.logger.Warn("delete chat tokens failed", "error", err)
	}
	s.audit(r.Context(), "assistant.conversation.delete", "assistant_conversation", id.String(), map[string]any{
		"cluster": conversation.ClusterName,
	})
	w.WriteHeader(http.StatusNoContent)
}
