package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// LogSource is the log backend configured for one cluster. SecretEnc holds
// ciphertext; the store never sees its plaintext.
type LogSource struct {
	ClusterID    uuid.UUID
	Kind         string
	AccessMode   string
	URL          string
	IndexPattern string
	AuthType     string
	Username     string
	SecretEnc    string
	CAPEM        string
	FieldMap     json.RawMessage
	Enabled      bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const logSourceColumns = `cluster_id, kind, access_mode, url, index_pattern, auth_type,
	username, secret_enc, ca_pem, field_map, enabled, created_at, updated_at`

// GetLogSource returns the cluster's log source or ErrNotFound.
func (db *DB) GetLogSource(ctx context.Context, clusterID uuid.UUID) (*LogSource, error) {
	row := db.Pool.QueryRow(ctx,
		`SELECT `+logSourceColumns+` FROM log_sources WHERE cluster_id = $1`, clusterID)
	source, err := scanLogSource(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get log source: %w", err)
	}
	return source, nil
}

// SaveLogSource upserts the cluster's log source.
func (db *DB) SaveLogSource(ctx context.Context, source LogSource) error {
	fieldMap := source.FieldMap
	if len(fieldMap) == 0 {
		fieldMap = json.RawMessage(`{}`)
	}
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO log_sources (
			cluster_id, kind, access_mode, url, index_pattern, auth_type, username,
			secret_enc, ca_pem, field_map, enabled
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (cluster_id) DO UPDATE SET
			kind = EXCLUDED.kind,
			access_mode = EXCLUDED.access_mode,
			url = EXCLUDED.url,
			index_pattern = EXCLUDED.index_pattern,
			auth_type = EXCLUDED.auth_type,
			username = EXCLUDED.username,
			secret_enc = EXCLUDED.secret_enc,
			ca_pem = EXCLUDED.ca_pem,
			field_map = EXCLUDED.field_map,
			enabled = EXCLUDED.enabled,
			updated_at = now()`,
		source.ClusterID, source.Kind, source.AccessMode, source.URL, source.IndexPattern,
		source.AuthType, source.Username, source.SecretEnc, source.CAPEM, fieldMap,
		source.Enabled)
	if err != nil {
		return fmt.Errorf("save log source: %w", err)
	}
	return nil
}

// DeleteLogSource removes the cluster's log source.
func (db *DB) DeleteLogSource(ctx context.Context, clusterID uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM log_sources WHERE cluster_id = $1`, clusterID)
	if err != nil {
		return fmt.Errorf("delete log source: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// NewLogSearch describes a log search to create.
type NewLogSearch struct {
	ConversationID uuid.UUID
	ToolCallID     string
	Query          json.RawMessage
	Summary        string
	Mode           string
}

// LogSearch is one stored log search.
type LogSearch struct {
	ID             uuid.UUID
	ConversationID uuid.UUID
	MessageID      *uuid.UUID
	ToolCallID     string
	Query          json.RawMessage
	Summary        string
	Mode           string
	Status         string
	TotalHits      *int64
	ReturnedHits   *int
	Truncated      bool
	Output         string
	OutputBytes    int64
	CreatedAt      time.Time
	FinishedAt     *time.Time
}

// LogSearchUpdate sets only the provided fields.
type LogSearchUpdate struct {
	Status       string
	TotalHits    *int64
	ReturnedHits *int
	Truncated    *bool
	Output       *string
	OutputBytes  *int64
	FinishedAt   *time.Time
}

const logSearchColumns = `id, conversation_id, message_id, tool_call_id, query, summary, mode,
	status, total_hits, returned_hits, truncated, output, output_bytes, created_at, finished_at`

// CreateLogSearch inserts a running log search.
func (db *DB) CreateLogSearch(ctx context.Context, p NewLogSearch) (*LogSearch, error) {
	if p.ConversationID == uuid.Nil || len(p.Query) == 0 {
		return nil, errors.New("conversation and query are required")
	}
	row := db.Pool.QueryRow(ctx, `
		INSERT INTO assistant_log_searches
			(id, conversation_id, tool_call_id, query, summary, mode, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'running')
		RETURNING `+logSearchColumns,
		uuid.New(), p.ConversationID, p.ToolCallID, p.Query, p.Summary, p.Mode)
	search, err := scanLogSearch(row)
	if err != nil {
		return nil, fmt.Errorf("create log search: %w", err)
	}
	return search, nil
}

// FinishLogSearch sets the provided result fields on a search.
func (db *DB) FinishLogSearch(ctx context.Context, id uuid.UUID, p LogSearchUpdate) error {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE assistant_log_searches
		SET status = COALESCE(NULLIF($2, ''), status),
		    total_hits = COALESCE($3, total_hits),
		    returned_hits = COALESCE($4, returned_hits),
		    truncated = COALESCE($5, truncated),
		    output = COALESCE($6, output),
		    output_bytes = COALESCE($7, output_bytes),
		    finished_at = COALESCE($8, finished_at)
		WHERE id = $1`,
		id, p.Status, p.TotalHits, p.ReturnedHits, p.Truncated, p.Output,
		p.OutputBytes, p.FinishedAt)
	if err != nil {
		return fmt.Errorf("finish log search: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListLogSearches returns a conversation's log searches oldest first.
func (db *DB) ListLogSearches(ctx context.Context, conversationID uuid.UUID) ([]LogSearch, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT `+logSearchColumns+`
		FROM assistant_log_searches
		WHERE conversation_id = $1
		ORDER BY created_at, id`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("list log searches: %w", err)
	}
	defer rows.Close()

	var searches []LogSearch
	for rows.Next() {
		search, err := scanLogSearch(rows)
		if err != nil {
			return nil, fmt.Errorf("scan log search: %w", err)
		}
		searches = append(searches, *search)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list log searches: %w", err)
	}
	return searches, nil
}

// MarkRunningLogSearchesInterrupted fails searches left running by a previous process.
func (db *DB) MarkRunningLogSearchesInterrupted(ctx context.Context) (int64, error) {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE assistant_log_searches
		SET status = 'interrupted', finished_at = now()
		WHERE status = 'running'`)
	if err != nil {
		return 0, fmt.Errorf("interrupt log searches: %w", err)
	}
	return tag.RowsAffected(), nil
}

func scanLogSource(row rowScanner) (*LogSource, error) {
	var source LogSource
	if err := row.Scan(
		&source.ClusterID, &source.Kind, &source.AccessMode, &source.URL,
		&source.IndexPattern, &source.AuthType, &source.Username, &source.SecretEnc,
		&source.CAPEM, &source.FieldMap, &source.Enabled, &source.CreatedAt,
		&source.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &source, nil
}

func scanLogSearch(row rowScanner) (*LogSearch, error) {
	var search LogSearch
	if err := row.Scan(
		&search.ID, &search.ConversationID, &search.MessageID, &search.ToolCallID,
		&search.Query, &search.Summary, &search.Mode, &search.Status,
		&search.TotalHits, &search.ReturnedHits, &search.Truncated,
		&search.Output, &search.OutputBytes, &search.CreatedAt, &search.FinishedAt,
	); err != nil {
		return nil, err
	}
	return &search, nil
}
