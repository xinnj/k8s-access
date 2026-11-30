package portal

import (
	"context"
	"log/slog"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

const auditRetentionInterval = 24 * time.Hour

// RunAuditRetention deletes audit events older than retention at startup and then once
// every 24 hours until ctx is cancelled. A non-positive retention disables pruning, so
// existing data is never deleted without an explicit setting.
func RunAuditRetention(ctx context.Context, db *store.DB, retention time.Duration, logger *slog.Logger) {
	if retention <= 0 || db == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	prune := func() {
		now := time.Now()
		cutoff := now.Add(-retention)
		deleted, err := pruneAuditOnce(ctx, db, retention, now)
		if err != nil {
			logger.Warn("audit retention prune failed", "error", err)
			return
		}
		if deleted == 0 {
			return
		}
		logger.Info("pruned audit events", "count", deleted, "before", cutoff)
		if _, err := db.InsertAudit(ctx, store.AuditParams{
			Action:     "audit.prune",
			TargetType: "audit",
			Detail: map[string]any{
				"automatic": true,
				"before":    cutoff.UTC().Format(time.RFC3339),
				"count":     deleted,
			},
		}); err != nil {
			logger.Warn("record audit prune failed", "error", err)
		}
	}
	prune()
	ticker := time.NewTicker(auditRetentionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			prune()
		}
	}
}

// pruneAuditOnce deletes audit events older than retention relative to now. It is a
// no-op when retention is disabled.
func pruneAuditOnce(ctx context.Context, db *store.DB, retention time.Duration, now time.Time) (int64, error) {
	if retention <= 0 || db == nil {
		return 0, nil
	}
	return db.DeleteAuditBefore(ctx, now.Add(-retention))
}
