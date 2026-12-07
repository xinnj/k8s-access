package portal

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

// maxAuditRetentionDays bounds the audit window. Runes are days here; the bound keeps the
// date arithmetic far from any overflow and rejects absurd pastes.
const maxAuditRetentionDays = 3650

// pruneConversationsAfterCreate enforces the conversation cap as soon as a conversation is
// created. The new row itself is never deleted, even if a concurrent touch ranks it
// outside the newest N. A retention failure never fails the request that created it.
func (s *Server) pruneConversationsAfterCreate(ctx context.Context, userID, clusterID, keepID uuid.UUID) {
	settings, err := s.db.GetRetentionSettings(ctx)
	if err != nil {
		s.logger.Warn("load retention settings failed", "error", err)
		return
	}
	if settings.ConversationLimit <= 0 {
		return
	}
	if _, err := s.db.PruneConversationsForUserCluster(context.WithoutCancel(ctx),
		userID, clusterID, settings.ConversationLimit, keepID); err != nil {
		s.logger.Warn("conversation cap prune failed", "error", err)
	}
}

type retentionSettingsResponse struct {
	AuditDays         int    `json:"audit_days"`
	ConversationLimit int    `json:"conversation_limit"`
	UpdatedAt         string `json:"updated_at"`
}

func retentionSettingsToResponse(settings *store.RetentionSettings) retentionSettingsResponse {
	return retentionSettingsResponse{
		AuditDays:         settings.AuditDays,
		ConversationLimit: settings.ConversationLimit,
		UpdatedAt:         settings.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// handleGetRetentionSettings returns the platform-wide policy.
func (s *Server) handleGetRetentionSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.db.GetRetentionSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load retention settings")
		return
	}
	writeJSON(w, http.StatusOK, retentionSettingsToResponse(settings))
}

// handleUpdateRetentionSettings writes both values and records the old and new policy.
func (s *Server) handleUpdateRetentionSettings(w http.ResponseWriter, r *http.Request) {
	var request struct {
		AuditDays         *int `json:"audit_days"`
		ConversationLimit *int `json:"conversation_limit"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if request.AuditDays == nil || request.ConversationLimit == nil {
		writeError(w, http.StatusBadRequest, "audit_days and conversation_limit are required")
		return
	}
	if *request.AuditDays < 0 || *request.ConversationLimit < 0 {
		writeError(w, http.StatusBadRequest, "retention values must be zero or greater")
		return
	}
	if *request.AuditDays > maxAuditRetentionDays {
		writeError(w, http.StatusBadRequest, "audit_days must be 3650 or less")
		return
	}

	before, err := s.db.GetRetentionSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load retention settings")
		return
	}
	updated, err := s.db.UpdateRetentionSettings(r.Context(),
		*request.AuditDays, *request.ConversationLimit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not update retention settings")
		return
	}
	s.audit(r.Context(), "retention.update", "retention", "1", map[string]any{
		"old_audit_days":         before.AuditDays,
		"old_conversation_limit": before.ConversationLimit,
		"audit_days":             updated.AuditDays,
		"conversation_limit":     updated.ConversationLimit,
	})
	writeJSON(w, http.StatusOK, retentionSettingsToResponse(updated))
}
