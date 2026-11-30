package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Identity links a local user to one SSO subject. The pair (issuer, subject) is the
// stable lookup key after the first login; the local email is only used to create it.
type Identity struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	Issuer    string
	Subject   string
	CreatedAt time.Time
}

// CreateIdentity stores the link created on the first SSO login.
func (db *DB) CreateIdentity(ctx context.Context, userID uuid.UUID, issuer, subject string) (*Identity, error) {
	issuer = strings.TrimSpace(issuer)
	if issuer == "" {
		return nil, errors.New("issuer is required")
	}
	if subject == "" {
		return nil, errors.New("subject is required")
	}

	row := db.Pool.QueryRow(ctx, `
		INSERT INTO user_identities (id, user_id, issuer, subject)
		VALUES ($1, $2, $3, $4)
		RETURNING id, user_id, issuer, subject, created_at`,
		uuid.New(), userID, issuer, subject)

	var identity Identity
	if err := row.Scan(&identity.ID, &identity.UserID, &identity.Issuer, &identity.Subject, &identity.CreatedAt); err != nil {
		return nil, fmt.Errorf("create identity: %w", err)
	}
	return &identity, nil
}

// GetUserByIdentity resolves a local user by the stored SSO link.
func (db *DB) GetUserByIdentity(ctx context.Context, issuer, subject string) (*User, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.display_name, u.idp_name, u.password_hash, u.enabled,
		       u.is_admin, u.must_change_password, u.created_at, u.updated_at, u.last_login_at
		FROM users u
		JOIN user_identities i ON i.user_id = u.id
		WHERE i.issuer = $1 AND i.subject = $2`, strings.TrimSpace(issuer), subject)

	user, err := scanUser(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get user by identity: %w", err)
	}
	return user, nil
}

// GetIdentityForUser returns the SSO link for a local user or ErrNotFound.
func (db *DB) GetIdentityForUser(ctx context.Context, userID uuid.UUID) (*Identity, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, user_id, issuer, subject, created_at
		FROM user_identities
		WHERE user_id = $1`, userID)

	var identity Identity
	if err := row.Scan(&identity.ID, &identity.UserID, &identity.Issuer, &identity.Subject, &identity.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get identity for user: %w", err)
	}
	return &identity, nil
}

// DeleteIdentity removes a link. A later SSO login can create a new one.
func (db *DB) DeleteIdentity(ctx context.Context, id uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM user_identities WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete identity: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
