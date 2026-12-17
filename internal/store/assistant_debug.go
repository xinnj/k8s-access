package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const assistantDebugClearBatch = 500

// AssistantDebugSettings is the platform-wide LLM debug capture switch. There is one
// row. A non-nil EnabledAt means capture is on; nothing turns it off but an admin stop.
type AssistantDebugSettings struct {
	EnabledAt *time.Time
	UpdatedBy *uuid.UUID
	UpdatedAt time.Time
}

// AssistantDebugCounts is the current number of captured runs and calls.
type AssistantDebugCounts struct {
	Runs  int64
	Calls int64
}

// AssistantDebugClearResult reports how much the last clear removed.
type AssistantDebugClearResult struct {
	Runs  int64
	Calls int64
}

// AssistantLLMDebugRun is one assistant run with its metadata and aggregate stats.
type AssistantLLMDebugRun struct {
	ID                uuid.UUID
	ConversationID    uuid.UUID
	ConversationTitle string
	UserID            uuid.UUID
	UserDisplayName   string
	UserEmail         string
	ClusterID         uuid.UUID
	ClusterName       string
	Kind              string
	Provider          string
	Model             string
	CreatedAt         time.Time
	CallCount         int64
	ErrorCount        int64
	DurationMS        int64
}

// AssistantLLMDebugCallSummary is one call without its large request/response payload.
type AssistantLLMDebugCallSummary struct {
	ID         uuid.UUID
	RunID      uuid.UUID
	Step       int
	Error      string
	Result     string
	DurationMS int
	CreatedAt  time.Time
}

// AssistantLLMDebugCall is one full captured provider call.
type AssistantLLMDebugCall struct {
	ID         uuid.UUID
	RunID      uuid.UUID
	Step       int
	Request    json.RawMessage
	Response   json.RawMessage
	Error      string
	Result     string
	DurationMS int
	CreatedAt  time.Time
}

// NewAssistantLLMDebugCall describes one call to save. The run header is created by the
// first call for a run.
type NewAssistantLLMDebugCall struct {
	RunID          uuid.UUID
	ConversationID uuid.UUID
	Kind           string
	Provider       string
	Model          string
	Step           int
	Request        json.RawMessage
	Response       json.RawMessage
	Error          string
	Result         string
	DurationMS     int
	StartedAt      time.Time
}

// AssistantLLMDebugRunFilter selects a page of captured runs.
type AssistantLLMDebugRunFilter struct {
	ConversationID *uuid.UUID
	UserID         *uuid.UUID
	Before         *time.Time
	Limit          int
}

// AssistantLLMDebugConversation is a captured conversation for the filter picker.
type AssistantLLMDebugConversation struct {
	ID              uuid.UUID
	Title           string
	UserID          uuid.UUID
	UserDisplayName string
	UserEmail       string
	ClusterID       uuid.UUID
	ClusterName     string
	RunCount        int64
	CallCount       int64
	LastCapturedAt  time.Time
}

// GetAssistantDebugSettings returns the capture switch.
func (db *DB) GetAssistantDebugSettings(ctx context.Context) (*AssistantDebugSettings, error) {
	var settings AssistantDebugSettings
	err := db.Pool.QueryRow(ctx, `
		SELECT enabled_at, updated_by, updated_at
		FROM assistant_debug_settings WHERE id = 1`).Scan(
		&settings.EnabledAt, &settings.UpdatedBy, &settings.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get assistant debug settings: %w", err)
	}
	return &settings, nil
}

// SetAssistantDebugEnabled turns capture on or off. Starting while already on keeps the
// original start time; there is no automatic stop.
func (db *DB) SetAssistantDebugEnabled(ctx context.Context, enabled bool, updatedBy uuid.UUID) (*AssistantDebugSettings, error) {
	var settings AssistantDebugSettings
	err := db.Pool.QueryRow(ctx, `
		UPDATE assistant_debug_settings
		SET enabled_at = CASE WHEN $1 THEN COALESCE(enabled_at, now()) ELSE NULL END,
		    updated_by = $2,
		    updated_at = now()
		WHERE id = 1
		RETURNING enabled_at, updated_by, updated_at`, enabled, updatedBy).Scan(
		&settings.EnabledAt, &settings.UpdatedBy, &settings.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("set assistant debug enabled: %w", err)
	}
	return &settings, nil
}

// CountAssistantLLMDebugCaptured returns the number of stored runs and calls.
func (db *DB) CountAssistantLLMDebugCaptured(ctx context.Context) (AssistantDebugCounts, error) {
	var counts AssistantDebugCounts
	err := db.Pool.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM assistant_llm_debug_runs),
			(SELECT COUNT(*) FROM assistant_llm_debug_calls)`).Scan(&counts.Runs, &counts.Calls)
	if err != nil {
		return AssistantDebugCounts{}, fmt.Errorf("count assistant debug captures: %w", err)
	}
	return counts, nil
}

// SaveAssistantLLMDebugCall records one provider call. The first call for a run creates
// its header in the same transaction.
func (db *DB) SaveAssistantLLMDebugCall(ctx context.Context, call NewAssistantLLMDebugCall) error {
	if call.RunID == uuid.Nil || call.ConversationID == uuid.Nil {
		return errors.New("run and conversation are required")
	}
	if call.Step <= 0 {
		return errors.New("step must be positive")
	}
	if len(call.Request) == 0 {
		return errors.New("request is required")
	}
	if call.StartedAt.IsZero() {
		call.StartedAt = time.Now().UTC()
	}
	var response *string
	if len(call.Response) > 0 {
		value := string(call.Response)
		response = &value
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin assistant debug capture: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO assistant_llm_debug_runs
			(id, conversation_id, kind, provider, model, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO NOTHING`,
		call.RunID, call.ConversationID, call.Kind, call.Provider, call.Model, call.StartedAt); err != nil {
		return fmt.Errorf("save assistant debug run: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO assistant_llm_debug_calls
			(id, run_id, step, request, response, error, result, duration_ms, created_at)
		VALUES ($1, $2, $3, $4::json, $5::json, $6, $7, $8, $9)`,
		uuid.New(), call.RunID, call.Step, string(call.Request), response,
		call.Error, call.Result, call.DurationMS, call.StartedAt); err != nil {
		return fmt.Errorf("save assistant debug call: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit assistant debug capture: %w", err)
	}
	return nil
}

const assistantLLMDebugRunBase = `
	SELECT r.id, r.conversation_id, c.title, c.user_id, u.display_name, u.email,
	       c.cluster_id, cl.name, r.kind, r.provider, r.model, r.created_at,
	       stats.call_count, stats.error_count, stats.duration_ms
	FROM assistant_llm_debug_runs r
	JOIN assistant_conversations c ON c.id = r.conversation_id
	JOIN users u ON u.id = c.user_id
	JOIN clusters cl ON cl.id = c.cluster_id
	JOIN LATERAL (
		SELECT COUNT(*) AS call_count,
		       COUNT(*) FILTER (WHERE x.error <> '') AS error_count,
		       COALESCE(SUM(x.duration_ms), 0)::bigint AS duration_ms
		FROM assistant_llm_debug_calls x
		WHERE x.run_id = r.id
	) stats ON true
`

func scanAssistantLLMDebugRun(row rowScanner) (*AssistantLLMDebugRun, error) {
	var run AssistantLLMDebugRun
	if err := row.Scan(
		&run.ID, &run.ConversationID, &run.ConversationTitle, &run.UserID,
		&run.UserDisplayName, &run.UserEmail, &run.ClusterID, &run.ClusterName,
		&run.Kind, &run.Provider, &run.Model, &run.CreatedAt,
		&run.CallCount, &run.ErrorCount, &run.DurationMS,
	); err != nil {
		return nil, err
	}
	return &run, nil
}

// ListAssistantLLMDebugRuns returns captured runs newest first with the total matching
// the filters. The total ignores the before cursor so paging keeps the full count.
func (db *DB) ListAssistantLLMDebugRuns(ctx context.Context, filter AssistantLLMDebugRunFilter) ([]AssistantLLMDebugRun, int, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var total int64
	if err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM assistant_llm_debug_runs r
		JOIN assistant_conversations c ON c.id = r.conversation_id
		WHERE ($1::uuid IS NULL OR r.conversation_id = $1)
		  AND ($2::uuid IS NULL OR c.user_id = $2)`,
		filter.ConversationID, filter.UserID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count assistant debug runs: %w", err)
	}
	rows, err := db.Pool.Query(ctx, assistantLLMDebugRunBase+`
		WHERE ($1::uuid IS NULL OR r.conversation_id = $1)
		  AND ($2::uuid IS NULL OR c.user_id = $2)
		  AND ($3::timestamptz IS NULL OR r.created_at < $3)
		ORDER BY r.created_at DESC, r.id DESC
		LIMIT $4`, filter.ConversationID, filter.UserID, filter.Before, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list assistant debug runs: %w", err)
	}
	defer rows.Close()

	var runs []AssistantLLMDebugRun
	for rows.Next() {
		run, err := scanAssistantLLMDebugRun(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan assistant debug run: %w", err)
		}
		runs = append(runs, *run)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list assistant debug runs: %w", err)
	}
	return runs, int(total), nil
}

// GetAssistantLLMDebugRun returns one run summary or ErrNotFound.
func (db *DB) GetAssistantLLMDebugRun(ctx context.Context, runID uuid.UUID) (*AssistantLLMDebugRun, error) {
	row := db.Pool.QueryRow(ctx, assistantLLMDebugRunBase+`
		WHERE r.id = $1
		LIMIT 1`, runID)
	run, err := scanAssistantLLMDebugRun(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get assistant debug run: %w", err)
	}
	return run, nil
}

// ListAssistantLLMDebugCallSummaries returns one run's calls ordered by step.
func (db *DB) ListAssistantLLMDebugCallSummaries(ctx context.Context, runID uuid.UUID) ([]AssistantLLMDebugCallSummary, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, run_id, step, error, result, duration_ms, created_at
		FROM assistant_llm_debug_calls
		WHERE run_id = $1
		ORDER BY step`, runID)
	if err != nil {
		return nil, fmt.Errorf("list assistant debug calls: %w", err)
	}
	defer rows.Close()
	var calls []AssistantLLMDebugCallSummary
	for rows.Next() {
		var call AssistantLLMDebugCallSummary
		if err := rows.Scan(&call.ID, &call.RunID, &call.Step, &call.Error, &call.Result, &call.DurationMS, &call.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan assistant debug call: %w", err)
		}
		calls = append(calls, call)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list assistant debug calls: %w", err)
	}
	return calls, nil
}

// GetAssistantLLMDebugCall returns the full request/response of one call.
func (db *DB) GetAssistantLLMDebugCall(ctx context.Context, callID uuid.UUID) (*AssistantLLMDebugCall, error) {
	var (
		call         AssistantLLMDebugCall
		requestText  string
		responseText *string
	)
	err := db.Pool.QueryRow(ctx, `
		SELECT id, run_id, step, request::text, response::text, error, result, duration_ms, created_at
		FROM assistant_llm_debug_calls
		WHERE id = $1`, callID).Scan(
		&call.ID, &call.RunID, &call.Step, &requestText, &responseText,
		&call.Error, &call.Result, &call.DurationMS, &call.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get assistant debug call: %w", err)
	}
	call.Request = json.RawMessage(requestText)
	if responseText != nil {
		call.Response = json.RawMessage(*responseText)
	}
	return &call, nil
}

// ListAssistantLLMDebugConversations returns conversations that have captured runs,
// optionally matching title, user email, or display name.
func (db *DB) ListAssistantLLMDebugConversations(ctx context.Context, query string, limit int) ([]AssistantLLMDebugConversation, error) {
	query = strings.TrimSpace(query)
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT c.id, c.title, c.user_id, u.display_name, u.email, c.cluster_id, cl.name,
		       COUNT(DISTINCT r.id) AS run_count,
		       COUNT(call.id) AS call_count,
		       MAX(r.created_at) AS last_captured_at
		FROM assistant_conversations c
		JOIN assistant_llm_debug_runs r ON r.conversation_id = c.id
		JOIN users u ON u.id = c.user_id
		JOIN clusters cl ON cl.id = c.cluster_id
		LEFT JOIN assistant_llm_debug_calls call ON call.run_id = r.id
		WHERE $1 = ''
		   OR strpos(lower(c.title), lower($1)) > 0
		   OR strpos(lower(u.email), lower($1)) > 0
		   OR strpos(lower(u.display_name), lower($1)) > 0
		GROUP BY c.id, c.title, c.user_id, u.display_name, u.email, c.cluster_id, cl.name
		ORDER BY MAX(r.created_at) DESC, c.id DESC
		LIMIT $2`, query, limit)
	if err != nil {
		return nil, fmt.Errorf("list assistant debug conversations: %w", err)
	}
	defer rows.Close()
	var conversations []AssistantLLMDebugConversation
	for rows.Next() {
		var conversation AssistantLLMDebugConversation
		if err := rows.Scan(
			&conversation.ID, &conversation.Title, &conversation.UserID,
			&conversation.UserDisplayName, &conversation.UserEmail,
			&conversation.ClusterID, &conversation.ClusterName,
			&conversation.RunCount, &conversation.CallCount, &conversation.LastCapturedAt,
		); err != nil {
			return nil, fmt.Errorf("scan assistant debug conversation: %w", err)
		}
		conversations = append(conversations, conversation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list assistant debug conversations: %w", err)
	}
	return conversations, nil
}

// ClearAssistantLLMDebugCalls removes captured runs before a cutoff in batches. Calls
// cascade from their runs. Capture mode is untouched, and calls that arrive after the
// cutoff are left alone.
func (db *DB) ClearAssistantLLMDebugCalls(ctx context.Context) (AssistantDebugClearResult, error) {
	var cutoff time.Time
	if err := db.Pool.QueryRow(ctx, `SELECT now()`).Scan(&cutoff); err != nil {
		return AssistantDebugClearResult{}, fmt.Errorf("read assistant debug clear cutoff: %w", err)
	}
	var result AssistantDebugClearResult
	if err := db.Pool.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM assistant_llm_debug_runs WHERE created_at <= $1),
			(SELECT COUNT(*) FROM assistant_llm_debug_calls c
			 JOIN assistant_llm_debug_runs r ON r.id = c.run_id
			 WHERE r.created_at <= $1)`, cutoff).Scan(&result.Runs, &result.Calls); err != nil {
		return AssistantDebugClearResult{}, fmt.Errorf("count assistant debug captures: %w", err)
	}
	for {
		tag, err := db.Pool.Exec(ctx, `
			DELETE FROM assistant_llm_debug_runs
			WHERE id IN (
				SELECT id FROM assistant_llm_debug_runs
				WHERE created_at <= $1
				ORDER BY created_at, id
				LIMIT $2
			)`, cutoff, assistantDebugClearBatch)
		if err != nil {
			return AssistantDebugClearResult{}, fmt.Errorf("clear assistant debug captures: %w", err)
		}
		if tag.RowsAffected() == 0 {
			break
		}
	}
	return result, nil
}
