package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// AddConversationAllowRule records key as allowed for the conversation. Adding a key
// that is already allowed is a no-op.
func (db *DB) AddConversationAllowRule(ctx context.Context, conversationID uuid.UUID, key string) error {
	if conversationID == uuid.Nil || strings.TrimSpace(key) == "" {
		return errors.New("conversation and key are required")
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO assistant_conversation_allow_rules (conversation_id, rule_key)
		VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, conversationID, key); err != nil {
		return fmt.Errorf("add conversation allow rule: %w", err)
	}
	return nil
}

// ConversationAllowRuleExists reports whether the conversation already allows key.
func (db *DB) ConversationAllowRuleExists(ctx context.Context, conversationID uuid.UUID, key string) (bool, error) {
	var exists bool
	if err := db.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM assistant_conversation_allow_rules
			WHERE conversation_id = $1 AND rule_key = $2
		)`, conversationID, key).Scan(&exists); err != nil {
		return false, fmt.Errorf("check conversation allow rule: %w", err)
	}
	return exists, nil
}

// ListConversationAllowRules returns the conversation's allowed keys, sorted.
func (db *DB) ListConversationAllowRules(ctx context.Context, conversationID uuid.UUID) ([]string, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT rule_key FROM assistant_conversation_allow_rules
		WHERE conversation_id = $1
		ORDER BY rule_key`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("list conversation allow rules: %w", err)
	}
	defer rows.Close()

	rules := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan conversation allow rule: %w", err)
		}
		rules = append(rules, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list conversation allow rules: %w", err)
	}
	return rules, nil
}
