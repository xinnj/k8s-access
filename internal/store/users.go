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

// User is a platform account. A user can log in locally while OIDC is disabled, or be
// linked to an SSO identity.
type User struct {
	ID                 uuid.UUID
	Email              string
	DisplayName        string
	IDPName            *string
	PasswordHash       *string
	Enabled            bool
	IsAdmin            bool
	MustChangePassword bool
	// SSOLinked reports whether a user_identities row exists. It is populated by
	// ListUsers and GetUserByID only.
	SSOLinked   bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
	LastLoginAt *time.Time
}

// CreateUserParams describes a new local account.
type CreateUserParams struct {
	Email              string
	DisplayName        string
	PasswordHash       *string
	IsAdmin            bool
	MustChangePassword bool
}

// CreateUser inserts a user. Email matching is case-insensitive, so the stored value is
// normalized to lower case.
func (db *DB) CreateUser(ctx context.Context, params CreateUserParams) (*User, error) {
	email := normalizeEmail(params.Email)
	if email == "" {
		return nil, errors.New("email is required")
	}

	row := db.Pool.QueryRow(ctx, `
		INSERT INTO users (id, email, display_name, password_hash, is_admin, must_change_password)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, email, display_name, idp_name, password_hash, enabled, is_admin,
		          must_change_password, created_at, updated_at, last_login_at`,
		uuid.New(), email, params.DisplayName, params.PasswordHash, params.IsAdmin,
		params.MustChangePassword)

	user, err := scanUser(row)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	return user, nil
}

// GetUserByID returns one user or ErrNotFound.
func (db *DB) GetUserByID(ctx context.Context, id uuid.UUID) (*User, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.display_name, u.idp_name, u.password_hash, u.enabled,
		       u.is_admin, u.must_change_password, u.created_at, u.updated_at,
		       u.last_login_at,
		       EXISTS (SELECT 1 FROM user_identities i WHERE i.user_id = u.id)
		FROM users u
		WHERE u.id = $1`, id)

	user, err := scanUserWithSSOLinked(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return user, nil
}

// GetUserByEmail returns one user by case-insensitive email or ErrNotFound.
func (db *DB) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, email, display_name, idp_name, password_hash, enabled, is_admin,
		       must_change_password, created_at, updated_at, last_login_at
		FROM users
		WHERE email = $1`, normalizeEmail(email))

	user, err := scanUser(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get user by email: %w", err)
	}
	return user, nil
}

// UpdateUserProfile sets the local display name and the last Keycloak name seen.
func (db *DB) UpdateUserProfile(ctx context.Context, id uuid.UUID, displayName string, idpName *string) error {
	return db.execUserUpdate(ctx, `
		UPDATE users SET display_name = $2, idp_name = $3, updated_at = now()
		WHERE id = $1`, id, displayName, idpName)
}

// SetUserPasswordHash sets or clears the local password hash and the forced-change flag.
func (db *DB) SetUserPasswordHash(ctx context.Context, id uuid.UUID, hash *string, mustChange bool) error {
	return db.execUserUpdate(ctx, `
		UPDATE users SET password_hash = $2, must_change_password = $3, updated_at = now()
		WHERE id = $1`, id, hash, mustChange)
}

// SetUserEnabled enables or disables a user.
func (db *DB) SetUserEnabled(ctx context.Context, id uuid.UUID, enabled bool) error {
	return db.execUserUpdate(ctx, `
		UPDATE users SET enabled = $2, updated_at = now()
		WHERE id = $1`, id, enabled)
}

// SetUserAdmin grants or removes the local admin flag.
func (db *DB) SetUserAdmin(ctx context.Context, id uuid.UUID, isAdmin bool) error {
	return db.execUserUpdate(ctx, `
		UPDATE users SET is_admin = $2, updated_at = now()
		WHERE id = $1`, id, isAdmin)
}

// RecordLogin updates the last successful login timestamp.
func (db *DB) RecordLogin(ctx context.Context, id uuid.UUID, at time.Time) error {
	return db.execUserUpdate(ctx, `
		UPDATE users SET last_login_at = $2, updated_at = now()
		WHERE id = $1`, id, at)
}

// ListUsers returns all users ordered by email.
func (db *DB) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT u.id, u.email, u.display_name, u.idp_name, u.password_hash, u.enabled,
		       u.is_admin, u.must_change_password, u.created_at, u.updated_at,
		       u.last_login_at,
		       EXISTS (SELECT 1 FROM user_identities i WHERE i.user_id = u.id)
		FROM users u
		ORDER BY u.email`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		user, err := scanUserWithSSOLinked(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		users = append(users, *user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return users, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (*User, error) {
	var user User
	err := row.Scan(
		&user.ID,
		&user.Email,
		&user.DisplayName,
		&user.IDPName,
		&user.PasswordHash,
		&user.Enabled,
		&user.IsAdmin,
		&user.MustChangePassword,
		&user.CreatedAt,
		&user.UpdatedAt,
		&user.LastLoginAt,
	)
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// scanUserWithSSOLinked reads the user columns plus the EXISTS flag that reports
// whether an SSO identity is linked.
func scanUserWithSSOLinked(row rowScanner) (*User, error) {
	var user User
	err := row.Scan(
		&user.ID,
		&user.Email,
		&user.DisplayName,
		&user.IDPName,
		&user.PasswordHash,
		&user.Enabled,
		&user.IsAdmin,
		&user.MustChangePassword,
		&user.CreatedAt,
		&user.UpdatedAt,
		&user.LastLoginAt,
		&user.SSOLinked,
	)
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (db *DB) execUserUpdate(ctx context.Context, sql string, args ...any) error {
	tag, err := db.Pool.Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
