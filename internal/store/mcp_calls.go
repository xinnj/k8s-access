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

// NewMCPCall describes an MCP tool call to create.
type NewMCPCall struct {
	ConversationID uuid.UUID
	ToolCallID     string
	ServerName     string
	ToolName       string
	Arguments      json.RawMessage
	AutoRun        bool
	Status         string // "awaiting_confirmation" or "running"
}

// MCPCallUpdate sets only the provided fields.
type MCPCallUpdate struct {
	Status      string
	IsError     *bool
	Output      *string
	OutputBytes *int64
	Reason      *string
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

// MCPCall is one stored MCP tool call.
type MCPCall struct {
	ID             uuid.UUID
	ConversationID uuid.UUID
	ToolCallID     string
	ServerName     string
	ToolName       string
	Arguments      json.RawMessage
	AutoRun        bool
	Status         string
	IsError        bool
	Output         string
	OutputBytes    int64
	Reason         string
	CreatedAt      time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time
}

// mcpCallColumns is qualified with the table alias m so it can also be used in
// the joined GetMCPCallForUser query without ambiguous column names.
const mcpCallColumns = `m.id, m.conversation_id, m.tool_call_id, m.server_name, m.tool_name,
	m.arguments, m.auto_run, m.status, m.is_error, m.output, m.output_bytes, m.reason,
	m.created_at, m.started_at, m.finished_at`

// CreateMCPCall inserts an MCP tool call.
func (db *DB) CreateMCPCall(ctx context.Context, p NewMCPCall) (*MCPCall, error) {
	arguments := p.Arguments
	if len(arguments) == 0 {
		arguments = json.RawMessage(`{}`)
	}
	row := db.Pool.QueryRow(ctx, `
		INSERT INTO assistant_mcp_calls AS m
			(id, conversation_id, tool_call_id, server_name, tool_name, arguments, auto_run, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING `+mcpCallColumns,
		uuid.New(), p.ConversationID, p.ToolCallID, p.ServerName, p.ToolName,
		arguments, p.AutoRun, p.Status)
	call, err := scanMCPCall(row)
	if err != nil {
		return nil, fmt.Errorf("create MCP call: %w", err)
	}
	return call, nil
}

// UpdateMCPCall sets only the provided fields on a call.
func (db *DB) UpdateMCPCall(ctx context.Context, id uuid.UUID, p MCPCallUpdate) error {
	sets := make([]string, 0, 7)
	args := make([]any, 1, 8)
	args[0] = id
	add := func(column string, value any) {
		args = append(args, value)
		sets = append(sets, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	if p.Status != "" {
		add("status", p.Status)
	}
	if p.IsError != nil {
		add("is_error", *p.IsError)
	}
	if p.Output != nil {
		add("output", *p.Output)
	}
	if p.OutputBytes != nil {
		add("output_bytes", *p.OutputBytes)
	}
	if p.Reason != nil {
		add("reason", *p.Reason)
	}
	if p.StartedAt != nil {
		add("started_at", *p.StartedAt)
	}
	if p.FinishedAt != nil {
		add("finished_at", *p.FinishedAt)
	}
	if len(sets) == 0 {
		sets = append(sets, "status = status")
	}
	tag, err := db.Pool.Exec(ctx,
		`UPDATE assistant_mcp_calls SET `+strings.Join(sets, ", ")+` WHERE id = $1`, args...)
	if err != nil {
		return fmt.Errorf("update MCP call: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListMCPCalls returns a conversation's MCP calls oldest first.
func (db *DB) ListMCPCalls(ctx context.Context, conversationID uuid.UUID) ([]MCPCall, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT `+mcpCallColumns+`
		FROM assistant_mcp_calls m
		WHERE m.conversation_id = $1
		ORDER BY m.created_at, m.id`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("list MCP calls: %w", err)
	}
	defer rows.Close()

	calls := []MCPCall{}
	for rows.Next() {
		call, err := scanMCPCall(rows)
		if err != nil {
			return nil, fmt.Errorf("scan MCP call: %w", err)
		}
		calls = append(calls, *call)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list MCP calls: %w", err)
	}
	return calls, nil
}

// GetMCPCallForUser returns an MCP call whose conversation belongs to the user.
func (db *DB) GetMCPCallForUser(ctx context.Context, callID, userID uuid.UUID) (*MCPCall, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT `+mcpCallColumns+`
		FROM assistant_mcp_calls m
		JOIN assistant_conversations c ON c.id = m.conversation_id AND c.user_id = $2
		WHERE m.id = $1`, callID, userID)
	call, err := scanMCPCall(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get MCP call: %w", err)
	}
	return call, nil
}

// MarkRunningMCPCallsInterrupted fails calls left queued or running by a previous process.
func (db *DB) MarkRunningMCPCallsInterrupted(ctx context.Context) (int64, error) {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE assistant_mcp_calls
		SET status = 'interrupted', finished_at = now()
		WHERE status IN ('running', 'awaiting_confirmation')`)
	if err != nil {
		return 0, fmt.Errorf("interrupt MCP calls: %w", err)
	}
	return tag.RowsAffected(), nil
}

func scanMCPCall(row rowScanner) (*MCPCall, error) {
	var call MCPCall
	if err := row.Scan(
		&call.ID, &call.ConversationID, &call.ToolCallID, &call.ServerName, &call.ToolName,
		&call.Arguments, &call.AutoRun, &call.Status, &call.IsError, &call.Output,
		&call.OutputBytes, &call.Reason, &call.CreatedAt, &call.StartedAt, &call.FinishedAt,
	); err != nil {
		return nil, err
	}
	return &call, nil
}
