package portal

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func (s *Server) audit(ctx context.Context, action, targetType, targetID string, detail map[string]any) {
	var actorID *uuid.UUID
	if actor := userFrom(ctx); actor != nil {
		id := actor.ID
		actorID = &id
	}
	if _, err := s.db.InsertAudit(ctx, store.AuditParams{
		ActorUserID: actorID,
		Action:      action,
		TargetType:  targetType,
		TargetID:    targetID,
		Detail:      detail,
	}); err != nil {
		s.logger.Warn("audit insert failed", "action", action, "error", err)
	}
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if parsed > 1000 {
			parsed = 1000
		}
		limit = parsed
	}
	events, err := s.db.ListAudit(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list audit events")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handlePruneAudit(w http.ResponseWriter, r *http.Request) {
	value := r.URL.Query().Get("before")
	if value == "" {
		writeError(w, http.StatusBadRequest, "before is required (RFC3339)")
		return
	}
	before, err := time.Parse(time.RFC3339, value)
	if err != nil {
		writeError(w, http.StatusBadRequest, "before must be RFC3339")
		return
	}
	deleted, err := s.db.DeleteAuditBefore(r.Context(), before)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not prune audit events")
		return
	}
	s.audit(r.Context(), "audit.prune", "audit", "", map[string]any{
		"before": before.UTC().Format(time.RFC3339),
		"count":  deleted,
	})
	writeJSON(w, http.StatusOK, map[string]int64{"deleted": deleted})
}
