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

// Group is a flat, admin-managed local group. Group names are normalized to lower case
// because they become part of the impersonation group name.
type Group struct {
	ID        uuid.UUID
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateGroup inserts a group.
func (db *DB) CreateGroup(ctx context.Context, name string) (*Group, error) {
	name = normalizeGroupName(name)
	if name == "" {
		return nil, errors.New("group name is required")
	}

	row := db.Pool.QueryRow(ctx, `
		INSERT INTO groups (id, name)
		VALUES ($1, $2)
		RETURNING id, name, created_at, updated_at`, uuid.New(), name)

	var group Group
	if err := row.Scan(&group.ID, &group.Name, &group.CreatedAt, &group.UpdatedAt); err != nil {
		return nil, fmt.Errorf("create group: %w", err)
	}
	return &group, nil
}

// GetGroupByName returns a group by case-insensitive name or ErrNotFound.
func (db *DB) GetGroupByName(ctx context.Context, name string) (*Group, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, name, created_at, updated_at
		FROM groups
		WHERE name = $1`, normalizeGroupName(name))

	var group Group
	if err := row.Scan(&group.ID, &group.Name, &group.CreatedAt, &group.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get group by name: %w", err)
	}
	return &group, nil
}

// ListGroups returns all groups ordered by name.
func (db *DB) ListGroups(ctx context.Context) ([]Group, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, name, created_at, updated_at
		FROM groups
		ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	defer rows.Close()

	var groups []Group
	for rows.Next() {
		var group Group
		if err := rows.Scan(&group.ID, &group.Name, &group.CreatedAt, &group.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan group: %w", err)
		}
		groups = append(groups, group)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	return groups, nil
}

// DeleteGroup removes a group and its memberships.
func (db *DB) DeleteGroup(ctx context.Context, id uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM groups WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete group: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AddGroupMember adds a user to a group. Adding an existing member is a no-op.
func (db *DB) AddGroupMember(ctx context.Context, groupID, userID uuid.UUID) error {
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO group_members (id, group_id, user_id)
		VALUES ($1, $2, $3)
		ON CONFLICT (group_id, user_id) DO NOTHING`, uuid.New(), groupID, userID)
	if err != nil {
		return fmt.Errorf("add group member: %w", err)
	}
	return nil
}

// RemoveGroupMember removes a user from a group or returns ErrNotFound.
func (db *DB) RemoveGroupMember(ctx context.Context, groupID, userID uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `
		DELETE FROM group_members
		WHERE group_id = $1 AND user_id = $2`, groupID, userID)
	if err != nil {
		return fmt.Errorf("remove group member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListUserGroups returns the user's group names, sorted.
func (db *DB) ListUserGroups(ctx context.Context, userID uuid.UUID) ([]string, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT g.name
		FROM groups g
		JOIN group_members m ON m.group_id = g.id
		WHERE m.user_id = $1
		ORDER BY g.name`, userID)
	if err != nil {
		return nil, fmt.Errorf("list user groups: %w", err)
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan user group: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user groups: %w", err)
	}
	return names, nil
}

// ListGroupMembers returns the users in a group, ordered by email.
func (db *DB) ListGroupMembers(ctx context.Context, groupID uuid.UUID) ([]User, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT u.id, u.email, u.display_name, u.idp_name, u.password_hash, u.enabled,
		       u.is_admin, u.must_change_password, u.created_at, u.updated_at, u.last_login_at
		FROM users u
		JOIN group_members m ON m.user_id = u.id
		WHERE m.group_id = $1
		ORDER BY u.email`, groupID)
	if err != nil {
		return nil, fmt.Errorf("list group members: %w", err)
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("scan group member: %w", err)
		}
		users = append(users, *user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list group members: %w", err)
	}
	return users, nil
}

func normalizeGroupName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
