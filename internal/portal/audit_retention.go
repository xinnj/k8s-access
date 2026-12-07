package portal

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

const (
	retentionInterval = time.Hour
	// Fallbacks when the settings row cannot be read. They match the migration defaults.
	defaultAuditRetentionDays = 30
	defaultConversationLimit  = 20
)

// RunRetention applies the retention policy at startup and then once an hour until ctx is
// cancelled. Each cycle reads the settings row, so an edit applies within one interval.
// Audit pruning and conversation pruning are independent: either can be disabled with 0.
func RunRetention(ctx context.Context, db *store.DB, logger *slog.Logger) {
	if db == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	runRetentionCycle(ctx, db, logger)
	ticker := time.NewTicker(retentionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runRetentionCycle(ctx, db, logger)
		}
	}
}

// runRetentionCycle reads the policy and prunes both stores. Each prune records an
// automatic audit event when it removes something.
func runRetentionCycle(ctx context.Context, db *store.DB, logger *slog.Logger) {
	settings, err := db.GetRetentionSettings(ctx)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			// The policy is unknown. Deleting with guessed defaults could override an
			// explicit 0, so skip this cycle; the next one retries.
			logger.Warn("load retention settings failed; skipping this cycle", "error", err)
			return
		}
		logger.Warn("retention settings missing; using defaults", "error", err)
		settings = &store.RetentionSettings{
			AuditDays:         defaultAuditRetentionDays,
			ConversationLimit: defaultConversationLimit,
		}
	}

	if settings.AuditDays > 0 {
		now := time.Now()
		cutoff := now.AddDate(0, 0, -settings.AuditDays)
		deleted, err := pruneAuditDays(ctx, db, settings.AuditDays, now)
		if err != nil {
			logger.Warn("audit retention prune failed", "error", err)
		} else if deleted > 0 {
			logger.Info("pruned audit events", "count", deleted, "before", cutoff)
			recordRetentionAudit(ctx, db, logger, "audit.prune", "audit", map[string]any{
				"automatic": true,
				"before":    cutoff.UTC().Format(time.RFC3339),
				"count":     deleted,
			})
		}
	}

	if settings.ConversationLimit > 0 {
		deleted, err := db.PruneAllConversations(ctx, settings.ConversationLimit)
		if err != nil {
			logger.Warn("conversation retention prune failed", "error", err)
		} else if deleted > 0 {
			logger.Info("pruned conversations",
				"count", deleted, "limit", settings.ConversationLimit)
			recordRetentionAudit(ctx, db, logger, "conversation.prune", "conversation",
				map[string]any{
					"automatic": true,
					"limit":     settings.ConversationLimit,
					"count":     deleted,
				})
		}
	}
}

func recordRetentionAudit(ctx context.Context, db *store.DB, logger *slog.Logger,
	action, targetType string, detail map[string]any) {
	if _, err := db.InsertAudit(ctx, store.AuditParams{
		Action: action, TargetType: targetType, Detail: detail,
	}); err != nil {
		logger.Warn("record retention prune failed", "action", action, "error", err)
	}
}

// pruneAuditDays deletes audit events older than days relative to now. It is a no-op
// when retention is disabled. AddDate, not a duration, so a large value cannot overflow.
func pruneAuditDays(ctx context.Context, db *store.DB, days int, now time.Time) (int64, error) {
	if days <= 0 || db == nil {
		return 0, nil
	}
	return db.DeleteAuditBefore(ctx, now.AddDate(0, 0, -days))
}
