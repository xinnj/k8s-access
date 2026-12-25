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

// Conversation is one assistant chat, owned by one user and pinned to one cluster.
type Conversation struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	ClusterID      uuid.UUID
	ClusterName    string
	Title          string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	LastActivityAt time.Time
}

// CreateConversationParams describes a new conversation.
type CreateConversationParams struct {
	UserID    uuid.UUID
	ClusterID uuid.UUID
	Title     string
}

// AssistantMessage is one stored conversation message.
type AssistantMessage struct {
	ID             uuid.UUID
	ConversationID uuid.UUID
	Role           string
	Content        json.RawMessage
	Seq            int64
	CreatedAt      time.Time
}

// NewMessage describes a message to append.
type NewMessage struct {
	ConversationID uuid.UUID
	Role           string
	Content        json.RawMessage
}

// ToolRun is one executed or pending command.
type ToolRun struct {
	ID             uuid.UUID
	ConversationID uuid.UUID
	MessageID      *uuid.UUID
	ToolCallID     string
	Command        string
	Classification string
	Mode           string
	Initiator      string
	Status         string
	Sensitive      bool
	ExitCode       *int
	Output         string
	OutputBytes    int64
	OutputLines    int64
	// FinishReason names why an executor stopped the command (idle, timeout, cancelled);
	// empty for a command that exited on its own.
	FinishReason string
	// Purpose is the model's one-sentence description of the command, shown as the card
	// title. A typed command has none.
	Purpose    string
	CreatedAt  time.Time
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// NewToolRun describes a tool run to create.
type NewToolRun struct {
	ConversationID uuid.UUID
	ToolCallID     string
	Command        string
	Classification string
	Mode           string
	Initiator      string
	Status         string
	Purpose        string
}

// ToolRunUpdate sets only the non-zero fields.
type ToolRunUpdate struct {
	Status       string
	Mode         string
	Command      string
	Sensitive    *bool
	ExitCode     *int
	Output       *string
	OutputBytes  *int64
	OutputLines  *int64
	StartedAt    *time.Time
	FinishedAt   *time.Time
	FinishReason string
	Purpose      string
}

// CreateConversation inserts a conversation and returns it with the cluster name.
func (db *DB) CreateConversation(ctx context.Context, p CreateConversationParams) (*Conversation, error) {
	if p.UserID == uuid.Nil || p.ClusterID == uuid.Nil {
		return nil, errors.New("user and cluster are required")
	}
	row := db.Pool.QueryRow(ctx, `
		INSERT INTO assistant_conversations (id, user_id, cluster_id, title)
		VALUES ($1, $2, $3, $4)
		RETURNING id, user_id, cluster_id, '' AS cluster_name, title, created_at,
		          updated_at, last_activity_at`,
		uuid.New(), p.UserID, p.ClusterID, p.Title)
	conversation, err := scanConversation(row)
	if err != nil {
		return nil, fmt.Errorf("create conversation: %w", err)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT name FROM clusters WHERE id = $1`, p.ClusterID).Scan(&conversation.ClusterName); err != nil {
		return nil, fmt.Errorf("load conversation cluster: %w", err)
	}
	return conversation, nil
}

// GetConversationForUser returns a conversation or ErrNotFound.
func (db *DB) GetConversationForUser(ctx context.Context, id, userID uuid.UUID) (*Conversation, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT c.id, c.user_id, c.cluster_id, cl.name, c.title,
		       c.created_at, c.updated_at, c.last_activity_at
		FROM assistant_conversations c
		JOIN clusters cl ON cl.id = c.cluster_id
		WHERE c.id = $1 AND c.user_id = $2`, id, userID)
	conversation, err := scanConversation(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get conversation: %w", err)
	}
	return conversation, nil
}

// ListConversationsForUser lists a user's conversations, newest activity first. A nil
// cluster filter lists all clusters.
func (db *DB) ListConversationsForUser(ctx context.Context, userID uuid.UUID, clusterID *uuid.UUID) ([]Conversation, error) {
	const query = `
		SELECT c.id, c.user_id, c.cluster_id, cl.name, c.title,
		       c.created_at, c.updated_at, c.last_activity_at
		FROM assistant_conversations c
		JOIN clusters cl ON cl.id = c.cluster_id
		WHERE c.user_id = $1
		  AND ($2::uuid IS NULL OR c.cluster_id = $2)
		ORDER BY c.last_activity_at DESC, c.id`
	rows, err := db.Pool.Query(ctx, query, userID, clusterID)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer rows.Close()

	var conversations []Conversation
	for rows.Next() {
		conversation, err := scanConversation(rows)
		if err != nil {
			return nil, fmt.Errorf("scan conversation: %w", err)
		}
		conversations = append(conversations, *conversation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	return conversations, nil
}

// UpdateConversation sets the non-nil fields and returns the updated conversation.
func (db *DB) UpdateConversation(ctx context.Context, id, userID uuid.UUID, title *string) (*Conversation, error) {
	row := db.Pool.QueryRow(ctx, `
		UPDATE assistant_conversations
		SET title = COALESCE($3, title),
		    updated_at = now()
		WHERE id = $1 AND user_id = $2
		RETURNING id, user_id, cluster_id, '' AS cluster_name, title, created_at,
		          updated_at, last_activity_at`,
		id, userID, title)
	conversation, err := scanConversation(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("update conversation: %w", err)
	}
	if err := db.Pool.QueryRow(ctx, `SELECT name FROM clusters WHERE id = $1`, conversation.ClusterID).Scan(&conversation.ClusterName); err != nil {
		return nil, fmt.Errorf("load conversation cluster: %w", err)
	}
	return conversation, nil
}

// SetConversationTitleIfEmpty names an untitled conversation and leaves a named one
// alone. The condition is in the UPDATE so the first input wins without a read-modify-
// write, and a rename that lands in between is never overwritten.
func (db *DB) SetConversationTitleIfEmpty(ctx context.Context, id, userID uuid.UUID, title string) error {
	if title == "" {
		return nil
	}
	_, err := db.Pool.Exec(ctx, `
		UPDATE assistant_conversations
		SET title = $3, updated_at = now()
		WHERE id = $1 AND user_id = $2 AND title = ''`,
		id, userID, title)
	if err != nil {
		return fmt.Errorf("set conversation title: %w", err)
	}
	return nil
}

// DeleteConversationForUser hard-deletes a conversation and its messages and runs.
func (db *DB) DeleteConversationForUser(ctx context.Context, id, userID uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx,
		`DELETE FROM assistant_conversations WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("delete conversation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchConversation records activity.
func (db *DB) TouchConversation(ctx context.Context, id uuid.UUID, at time.Time) error {
	_, err := db.Pool.Exec(ctx, `
		UPDATE assistant_conversations
		SET last_activity_at = $2, updated_at = now()
		WHERE id = $1`, id, at)
	if err != nil {
		return fmt.Errorf("touch conversation: %w", err)
	}
	return nil
}

// AppendMessage inserts a message with the next sequence number and records activity.
func (db *DB) AppendMessage(ctx context.Context, p NewMessage) (*AssistantMessage, error) {
	if p.ConversationID == uuid.Nil || p.Role == "" {
		return nil, errors.New("conversation and role are required")
	}
	row := db.Pool.QueryRow(ctx, `
		WITH next AS (
			SELECT COALESCE(MAX(seq), 0) + 1 AS seq
			FROM assistant_messages
			WHERE conversation_id = $1
		)
		INSERT INTO assistant_messages (id, conversation_id, role, content, seq)
		SELECT $2, $1, $3, $4, next.seq FROM next
		RETURNING id, conversation_id, role, content, seq, created_at`,
		p.ConversationID, uuid.New(), p.Role, p.Content)
	message, err := scanMessage(row)
	if err != nil {
		return nil, fmt.Errorf("append message: %w", err)
	}
	if _, err := db.Pool.Exec(ctx, `
		UPDATE assistant_conversations
		SET last_activity_at = now(), updated_at = now()
		WHERE id = $1`, p.ConversationID); err != nil {
		return nil, fmt.Errorf("touch conversation: %w", err)
	}
	return message, nil
}

// ErrNotRunMessage is returned when a rewind target is not a real user message that
// starts a run. ErrNothingToRewind is returned when no later run exists to remove.
var (
	ErrNotRunMessage   = errors.New("message does not start a run")
	ErrNothingToRewind = errors.New("nothing to rewind")
)

type messageTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// isUserRunMessage reports whether a stored message is a real user input that starts a
// run. Tool results also use role "user" but carry tool_result blocks.
func isUserRunMessage(message AssistantMessage) bool {
	if message.Role != "user" {
		return false
	}
	var blocks []messageTextBlock
	if err := json.Unmarshal(message.Content, &blocks); err != nil {
		return false
	}
	for _, block := range blocks {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			return true
		}
	}
	return false
}

// RewindConversation keeps the conversation through the run that starts with
// runMessageID (including a typed command's output card) and deletes every later
// message, tool run, log search, MCP call and allow-similar rule. The caller must ensure no run is active for the conversation.
func (db *DB) RewindConversation(ctx context.Context, conversationID, runMessageID uuid.UUID) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rewind: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists bool
	if err := tx.QueryRow(ctx,
		`SELECT true FROM assistant_conversations WHERE id = $1 FOR UPDATE`,
		conversationID).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("lock conversation: %w", err)
	}

	rows, err := tx.Query(ctx, `
		SELECT id, conversation_id, role, content, seq, created_at
		FROM assistant_messages
		WHERE conversation_id = $1
		ORDER BY seq`, conversationID)
	if err != nil {
		return fmt.Errorf("list messages: %w", err)
	}
	var messages []AssistantMessage
	for rows.Next() {
		var message AssistantMessage
		if err := rows.Scan(&message.ID, &message.ConversationID, &message.Role,
			&message.Content, &message.Seq, &message.CreatedAt); err != nil {
			rows.Close()
			return fmt.Errorf("scan message: %w", err)
		}
		messages = append(messages, message)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list messages: %w", err)
	}

	target := -1
	for i := range messages {
		if messages[i].ID == runMessageID {
			target = i
			break
		}
	}
	if target == -1 {
		return ErrNotFound
	}
	if !isUserRunMessage(messages[target]) {
		return ErrNotRunMessage
	}
	next := -1
	for i := target + 1; i < len(messages); i++ {
		if isUserRunMessage(messages[i]) {
			next = i
			break
		}
	}
	if next == -1 || next == 0 {
		return ErrNothingToRewind
	}
	// Cut at the next user message, not at the target run's last message. A typed
	// command has a user message but no assistant message after its tool run, so its
	// card must stay even though the tool row is newer than every kept message.
	cutoff := messages[next].CreatedAt

	if _, err := tx.Exec(ctx, `
		DELETE FROM assistant_messages
		WHERE conversation_id = $1 AND seq >= $2`,
		conversationID, messages[next].Seq); err != nil {
		return fmt.Errorf("delete messages: %w", err)
	}
	for _, table := range []string{"assistant_tool_runs", "assistant_log_searches", "assistant_mcp_calls"} {
		if _, err := tx.Exec(ctx,
			`DELETE FROM `+table+` WHERE conversation_id = $1 AND created_at >= $2`,
			conversationID, cutoff); err != nil {
			return fmt.Errorf("delete %s: %w", table, err)
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM assistant_conversation_allow_rules
		WHERE conversation_id = $1 AND created_at >= $2`,
		conversationID, cutoff); err != nil {
		return fmt.Errorf("delete allow rules: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE assistant_conversations
		SET last_activity_at = now(), updated_at = now()
		WHERE id = $1`, conversationID); err != nil {
		return fmt.Errorf("touch conversation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rewind: %w", err)
	}
	return nil
}

// DeleteMessage removes one message. A canceled typed command deletes the line that
// announced it, so a command that never ran leaves nothing in the transcript.
func (db *DB) DeleteMessage(ctx context.Context, id uuid.UUID) error {
	if _, err := db.Pool.Exec(ctx, `DELETE FROM assistant_messages WHERE id = $1`, id); err != nil {
		return fmt.Errorf("delete message: %w", err)
	}
	return nil
}

// ListMessages returns a conversation's messages in order.
func (db *DB) ListMessages(ctx context.Context, conversationID uuid.UUID) ([]AssistantMessage, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, conversation_id, role, content, seq, created_at
		FROM assistant_messages
		WHERE conversation_id = $1
		ORDER BY seq`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()

	var messages []AssistantMessage
	for rows.Next() {
		message, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		messages = append(messages, *message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	return messages, nil
}

// CreateToolRun inserts a tool run.
func (db *DB) CreateToolRun(ctx context.Context, p NewToolRun) (*ToolRun, error) {
	if p.ConversationID == uuid.Nil || p.Command == "" {
		return nil, errors.New("conversation and command are required")
	}
	row := db.Pool.QueryRow(ctx, `
		INSERT INTO assistant_tool_runs
			(id, conversation_id, tool_call_id, command, classification, mode, initiator, status, purpose)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, conversation_id, message_id, tool_call_id, command, classification,
		          mode, initiator, status, sensitive, exit_code, output, output_bytes, output_lines,
		          created_at, started_at, finished_at, finish_reason, purpose`,
		uuid.New(), p.ConversationID, p.ToolCallID, p.Command, p.Classification,
		p.Mode, p.Initiator, p.Status, p.Purpose)
	run, err := scanToolRun(row)
	if err != nil {
		return nil, fmt.Errorf("create tool run: %w", err)
	}
	return run, nil
}

// UpdateToolRun sets the provided fields.
func (db *DB) UpdateToolRun(ctx context.Context, id uuid.UUID, p ToolRunUpdate) error {
	var startedAt, finishedAt *time.Time
	if p.StartedAt != nil {
		startedAt = p.StartedAt
	}
	if p.FinishedAt != nil {
		finishedAt = p.FinishedAt
	}
	tag, err := db.Pool.Exec(ctx, `
		UPDATE assistant_tool_runs
		SET status = COALESCE(NULLIF($2, ''), status),
		    mode = COALESCE(NULLIF($3, ''), mode),
		    command = COALESCE(NULLIF($4, ''), command),
		    sensitive = COALESCE($5, sensitive),
		    exit_code = COALESCE($6, exit_code),
		    output = COALESCE($7, output),
		    output_bytes = COALESCE($8, output_bytes),
		    output_lines = COALESCE($9, output_lines),
		    started_at = COALESCE($10, started_at),
		    finished_at = COALESCE($11, finished_at),
		    finish_reason = COALESCE(NULLIF($12, ''), finish_reason),
		    purpose = COALESCE(NULLIF($13, ''), purpose)
		WHERE id = $1`,
		id, p.Status, p.Mode, p.Command, p.Sensitive, p.ExitCode, p.Output, p.OutputBytes,
		p.OutputLines, startedAt, finishedAt, p.FinishReason, p.Purpose)
	if err != nil {
		return fmt.Errorf("update tool run: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListToolRuns returns a conversation's tool runs in creation order.
func (db *DB) ListToolRuns(ctx context.Context, conversationID uuid.UUID) ([]ToolRun, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, conversation_id, message_id, tool_call_id, command, classification,
		       mode, initiator, status, sensitive, exit_code, output, output_bytes, output_lines,
		       created_at, started_at, finished_at, finish_reason, purpose
		FROM assistant_tool_runs
		WHERE conversation_id = $1
		ORDER BY created_at, id`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("list tool runs: %w", err)
	}
	defer rows.Close()

	var runs []ToolRun
	for rows.Next() {
		run, err := scanToolRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scan tool run: %w", err)
		}
		runs = append(runs, *run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tool runs: %w", err)
	}
	return runs, nil
}

// GetToolRunForUser returns a tool run whose conversation belongs to the user.
func (db *DB) GetToolRunForUser(ctx context.Context, id, userID uuid.UUID) (*ToolRun, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT r.id, r.conversation_id, r.message_id, r.tool_call_id, r.command,
		       r.classification, r.mode, r.initiator, r.status, r.sensitive, r.exit_code, r.output,
		       r.output_bytes, r.output_lines, r.created_at, r.started_at, r.finished_at, r.finish_reason,
		       r.purpose
		FROM assistant_tool_runs r
		JOIN assistant_conversations c ON c.id = r.conversation_id
		WHERE r.id = $1 AND c.user_id = $2`, id, userID)
	run, err := scanToolRun(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get tool run: %w", err)
	}
	return run, nil
}

// MarkRunningToolRunsInterrupted fails runs left running by a previous process.
func (db *DB) MarkRunningToolRunsInterrupted(ctx context.Context) (int64, error) {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE assistant_tool_runs
		SET status = 'interrupted', finished_at = now()
		WHERE status IN ('running', 'awaiting_confirmation')`)
	if err != nil {
		return 0, fmt.Errorf("interrupt tool runs: %w", err)
	}
	return tag.RowsAffected(), nil
}

func scanConversation(row rowScanner) (*Conversation, error) {
	var conversation Conversation
	if err := row.Scan(
		&conversation.ID, &conversation.UserID, &conversation.ClusterID, &conversation.ClusterName,
		&conversation.Title, &conversation.CreatedAt,
		&conversation.UpdatedAt, &conversation.LastActivityAt,
	); err != nil {
		return nil, err
	}
	return &conversation, nil
}

func scanMessage(row rowScanner) (*AssistantMessage, error) {
	var message AssistantMessage
	if err := row.Scan(
		&message.ID, &message.ConversationID, &message.Role, &message.Content,
		&message.Seq, &message.CreatedAt,
	); err != nil {
		return nil, err
	}
	return &message, nil
}

func scanToolRun(row rowScanner) (*ToolRun, error) {
	var run ToolRun
	if err := row.Scan(
		&run.ID, &run.ConversationID, &run.MessageID, &run.ToolCallID, &run.Command,
		&run.Classification, &run.Mode, &run.Initiator, &run.Status, &run.Sensitive, &run.ExitCode,
		&run.Output, &run.OutputBytes, &run.OutputLines, &run.CreatedAt,
		&run.StartedAt, &run.FinishedAt, &run.FinishReason, &run.Purpose,
	); err != nil {
		return nil, err
	}
	return &run, nil
}

var _ = fmt.Errorf

// LLMSettings is the global assistant provider configuration. There is one row.
type LLMSettings struct {
	Provider        string
	BaseURL         string
	Model           string
	APIKeyEnc       string
	MaxOutputTokens int
	TimeoutSeconds  int
	Enabled         bool
	UpdatedAt       time.Time
}

// GetLLMSettings returns the global settings or ErrNotFound when none are saved.
func (db *DB) GetLLMSettings(ctx context.Context) (*LLMSettings, error) {
	var settings LLMSettings
	err := db.Pool.QueryRow(ctx, `
		SELECT provider, base_url, model, api_key_enc, max_output_tokens,
		       timeout_seconds, enabled, updated_at
		FROM llm_settings WHERE id = 1`).Scan(
		&settings.Provider, &settings.BaseURL, &settings.Model, &settings.APIKeyEnc,
		&settings.MaxOutputTokens, &settings.TimeoutSeconds, &settings.Enabled,
		&settings.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get llm settings: %w", err)
	}
	return &settings, nil
}

// SaveLLMSettings upserts the singleton settings row.
func (db *DB) SaveLLMSettings(ctx context.Context, settings LLMSettings) error {
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO llm_settings
			(id, provider, base_url, model, api_key_enc, max_output_tokens, timeout_seconds, enabled)
		VALUES (1, $1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO UPDATE SET
			provider = EXCLUDED.provider,
			base_url = EXCLUDED.base_url,
			model = EXCLUDED.model,
			api_key_enc = EXCLUDED.api_key_enc,
			max_output_tokens = EXCLUDED.max_output_tokens,
			timeout_seconds = EXCLUDED.timeout_seconds,
			enabled = EXCLUDED.enabled,
			updated_at = now()`,
		settings.Provider, settings.BaseURL, settings.Model, settings.APIKeyEnc,
		settings.MaxOutputTokens, settings.TimeoutSeconds, settings.Enabled)
	if err != nil {
		return fmt.Errorf("save llm settings: %w", err)
	}
	return nil
}
