package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Session is a browser login session. The cookie carries a random value whose hash is
// stored here.
type Session struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	TokenHash  string
	AuthMethod string
	IsAdmin    bool
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

// CreateSession inserts a browser session. isAdmin is the effective admin status for
// this session: the local flag for local logins, the IdP role for OIDC logins.
func (db *DB) CreateSession(ctx context.Context, userID uuid.UUID, tokenHash, authMethod string, expiresAt time.Time, isAdmin bool) (*Session, error) {
	if tokenHash == "" {
		return nil, errors.New("session hash is required")
	}
	if authMethod == "" {
		return nil, errors.New("auth method is required")
	}

	row := db.Pool.QueryRow(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, auth_method, is_admin, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, user_id, token_hash, auth_method, is_admin, created_at, expires_at`,
		uuid.New(), userID, tokenHash, authMethod, isAdmin, expiresAt)

	var session Session
	if err := row.Scan(
		&session.ID,
		&session.UserID,
		&session.TokenHash,
		&session.AuthMethod,
		&session.IsAdmin,
		&session.CreatedAt,
		&session.ExpiresAt,
	); err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	return &session, nil
}

// GetSessionByHash returns a session or ErrNotFound.
func (db *DB) GetSessionByHash(ctx context.Context, tokenHash string) (*Session, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, user_id, token_hash, auth_method, is_admin, created_at, expires_at
		FROM sessions
		WHERE token_hash = $1`, tokenHash)

	var session Session
	if err := row.Scan(
		&session.ID,
		&session.UserID,
		&session.TokenHash,
		&session.AuthMethod,
		&session.IsAdmin,
		&session.CreatedAt,
		&session.ExpiresAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get session: %w", err)
	}
	return &session, nil
}

// DeleteSession removes one session.
func (db *DB) DeleteSession(ctx context.Context, id uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM sessions WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteSessionsForUser removes every session for a user.
func (db *DB) DeleteSessionsForUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := db.Pool.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("delete user sessions: %w", err)
	}
	return nil
}
