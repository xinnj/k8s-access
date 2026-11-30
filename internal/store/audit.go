package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// AuditEvent is one redacted administrative or access event.
type AuditEvent struct {
	ID          int64           `json:"id"`
	CreatedAt   time.Time       `json:"created_at"`
	ActorUserID *uuid.UUID      `json:"actor_user_id,omitempty"`
	Action      string          `json:"action"`
	TargetType  string          `json:"target_type"`
	TargetID    string          `json:"target_id"`
	Detail      json.RawMessage `json:"detail"`
	IP          *string         `json:"ip,omitempty"`
}

// AuditParams describes an event to insert. Detail must already be redacted.
type AuditParams struct {
	ActorUserID *uuid.UUID
	Action      string
	TargetType  string
	TargetID    string
	Detail      any
	IP          *string
}

// InsertAudit appends an audit event.
func (db *DB) InsertAudit(ctx context.Context, params AuditParams) (*AuditEvent, error) {
	if params.Action == "" {
		return nil, errors.New("audit action is required")
	}
	detail := params.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	encoded, err := json.Marshal(detail)
	if err != nil {
		return nil, fmt.Errorf("encode audit detail: %w", err)
	}

	var ip *string
	if params.IP != nil && *params.IP != "" {
		ip = params.IP
	}

	row := db.Pool.QueryRow(ctx, `
		INSERT INTO audit_events (actor_user_id, action, target_type, target_id, detail, ip)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::inet)
		RETURNING id, created_at, actor_user_id, action, target_type, target_id,
		          detail, COALESCE(host(ip), '')`,
		params.ActorUserID, params.Action, params.TargetType, params.TargetID,
		string(encoded), ip)

	event, err := scanAudit(row)
	if err != nil {
		return nil, fmt.Errorf("insert audit: %w", err)
	}
	return event, nil
}

// ListAudit returns the newest events first. A non-positive limit defaults to 100.
func (db *DB) ListAudit(ctx context.Context, limit int) ([]AuditEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT id, created_at, actor_user_id, action, target_type, target_id,
		       detail, COALESCE(host(ip), '')
		FROM audit_events
		ORDER BY created_at DESC, id DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list audit: %w", err)
	}
	defer rows.Close()

	var events []AuditEvent
	for rows.Next() {
		event, err := scanAudit(rows)
		if err != nil {
			return nil, fmt.Errorf("scan audit: %w", err)
		}
		events = append(events, *event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list audit: %w", err)
	}
	return events, nil
}

func scanAudit(row rowScanner) (*AuditEvent, error) {
	var (
		event  AuditEvent
		detail []byte
		ip     string
	)
	if err := row.Scan(
		&event.ID,
		&event.CreatedAt,
		&event.ActorUserID,
		&event.Action,
		&event.TargetType,
		&event.TargetID,
		&detail,
		&ip,
	); err != nil {
		return nil, err
	}
	event.Detail = json.RawMessage(detail)
	if ip != "" {
		event.IP = &ip
	}
	return &event, nil
}

// DeleteAuditBefore removes events older than the cutoff.
func (db *DB) DeleteAuditBefore(ctx context.Context, before time.Time) (int64, error) {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM audit_events WHERE created_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("delete audit events: %w", err)
	}
	return tag.RowsAffected(), nil
}
