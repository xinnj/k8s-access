package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// RetentionSettings is the single platform-wide retention policy.
type RetentionSettings struct {
	AuditDays         int
	ConversationLimit int
	UpdatedAt         time.Time
}

// GetRetentionSettings returns the policy row. A missing row is an error; callers that
// must keep working use the defaults.
func (db *DB) GetRetentionSettings(ctx context.Context) (*RetentionSettings, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT audit_days, conversation_limit, updated_at
		FROM retention_settings WHERE id = 1`)
	var settings RetentionSettings
	if err := row.Scan(&settings.AuditDays, &settings.ConversationLimit, &settings.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get retention settings: %w", err)
	}
	return &settings, nil
}

// UpdateRetentionSettings writes both values and returns the stored row.
func (db *DB) UpdateRetentionSettings(ctx context.Context, auditDays, conversationLimit int) (*RetentionSettings, error) {
	row := db.Pool.QueryRow(ctx, `
		UPDATE retention_settings
		SET audit_days = $1, conversation_limit = $2, updated_at = now()
		WHERE id = 1
		RETURNING audit_days, conversation_limit, updated_at`, auditDays, conversationLimit)
	var settings RetentionSettings
	if err := row.Scan(&settings.AuditDays, &settings.ConversationLimit, &settings.UpdatedAt); err != nil {
		return nil, fmt.Errorf("update retention settings: %w", err)
	}
	return &settings, nil
}

// PruneAllConversations keeps the newest `keep` conversations per user per cluster and
// deletes the rest. Messages and tool runs cascade. A non-positive keep disables pruning.
func (db *DB) PruneAllConversations(ctx context.Context, keep int) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	tag, err := db.Pool.Exec(ctx, `
		WITH ranked AS (
			SELECT id, row_number() OVER (
				PARTITION BY user_id, cluster_id
				ORDER BY last_activity_at DESC, id DESC
			) AS rn
			FROM assistant_conversations
		)
		DELETE FROM assistant_conversations c USING ranked
		WHERE c.id = ranked.id AND ranked.rn > $1`, keep)
	if err != nil {
		return 0, fmt.Errorf("prune conversations: %w", err)
	}
	return tag.RowsAffected(), nil
}

// PruneConversationsForUserCluster keeps the newest `keep` conversations for one user in
// one cluster; used right after a conversation is created.
func (db *DB) PruneConversationsForUserCluster(ctx context.Context, userID, clusterID uuid.UUID, keep int, keepID uuid.UUID) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	tag, err := db.Pool.Exec(ctx, `
		WITH ranked AS (
			SELECT id, row_number() OVER (
				ORDER BY last_activity_at DESC, id DESC
			) AS rn
			FROM assistant_conversations
			WHERE user_id = $1 AND cluster_id = $2
		)
		DELETE FROM assistant_conversations c USING ranked
		WHERE c.id = ranked.id AND ranked.rn > $3 AND c.id <> $4`,
		userID, clusterID, keep, keepID)
	if err != nil {
		return 0, fmt.Errorf("prune conversations for user: %w", err)
	}
	return tag.RowsAffected(), nil
}
