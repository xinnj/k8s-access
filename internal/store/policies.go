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

// Profile is the permission profile granted by a policy.
type Profile string

const (
	ProfileRead         Profile = "read"
	ProfileWrite        Profile = "write"
	ProfileExecute      Profile = "execute"
	ProfileLogSearch    Profile = "log-search"
	ProfileSkills       Profile = "skills"
	ProfileMCP          Profile = "mcp"
	ProfileClusterAdmin Profile = "cluster-admin"
)

// IncludesRead reports whether the profile's ClusterRole contains the read rules.
// Log search is the only profile that does not, so it cannot back the Manage or
// Access tab.
func (p Profile) IncludesRead() bool {
	switch p {
	case ProfileRead, ProfileWrite, ProfileExecute, ProfileClusterAdmin:
		return true
	default:
		return false
	}
}

// Policy grants one profile on a cluster to a local group. Namespaces contains the
// namespace names, or the single element "*" for a cluster-wide grant.
type Policy struct {
	ID         uuid.UUID
	GroupID    uuid.UUID
	ClusterID  uuid.UUID
	Profile    Profile
	Namespaces []string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// ClusterGrant is a policy joined with its group name, used by the gateway.
type ClusterGrant struct {
	GroupID    uuid.UUID
	GroupName  string
	Profile    Profile
	Namespaces []string
}

// PutPolicyParams describes a grant to create or replace.
type PutPolicyParams struct {
	GroupID    uuid.UUID
	ClusterID  uuid.UUID
	Profile    Profile
	Namespaces []string
}

// PutPolicy inserts a grant, or replaces the namespaces when the same group, cluster
// and profile already exist.
func (db *DB) PutPolicy(ctx context.Context, params PutPolicyParams) (*Policy, error) {
	namespaces := params.Namespaces
	if namespaces == nil {
		namespaces = []string{}
	}
	encoded, err := json.Marshal(namespaces)
	if err != nil {
		return nil, fmt.Errorf("encode namespaces: %w", err)
	}

	row := db.Pool.QueryRow(ctx, `
		INSERT INTO policies (id, group_id, cluster_id, profile, namespaces)
		VALUES ($1, $2, $3, $4, $5::jsonb)
		ON CONFLICT (group_id, cluster_id, profile) DO UPDATE
		SET namespaces = EXCLUDED.namespaces,
		    updated_at = now()
		RETURNING id, group_id, cluster_id, profile, namespaces, created_at, updated_at`,
		uuid.New(), params.GroupID, params.ClusterID, string(params.Profile), string(encoded))

	policy, err := scanPolicy(row)
	if err != nil {
		return nil, fmt.Errorf("put policy: %w", err)
	}
	return policy, nil
}

// GetPolicy returns one policy or ErrNotFound.
func (db *DB) GetPolicy(ctx context.Context, id uuid.UUID) (*Policy, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, group_id, cluster_id, profile, namespaces, created_at, updated_at
		FROM policies
		WHERE id = $1`, id)

	policy, err := scanPolicy(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get policy: %w", err)
	}
	return policy, nil
}

// ListPolicies returns all policies.
func (db *DB) ListPolicies(ctx context.Context) ([]Policy, error) {
	return db.queryPolicies(ctx, `
		SELECT id, group_id, cluster_id, profile, namespaces, created_at, updated_at
		FROM policies
		ORDER BY cluster_id, profile`)
}

// ListPoliciesForCluster returns the grants for one cluster.
func (db *DB) ListPoliciesForCluster(ctx context.Context, clusterID uuid.UUID) ([]Policy, error) {
	return db.queryPolicies(ctx, `
		SELECT id, group_id, cluster_id, profile, namespaces, created_at, updated_at
		FROM policies
		WHERE cluster_id = $1
		ORDER BY profile`, clusterID)
}

// ListClusterGrants returns the grants for a cluster with resolved group names.
func (db *DB) ListClusterGrants(ctx context.Context, clusterID uuid.UUID) ([]ClusterGrant, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT p.group_id, g.name, p.profile, p.namespaces
		FROM policies p
		JOIN groups g ON g.id = p.group_id
		WHERE p.cluster_id = $1
		ORDER BY g.name, p.profile`, clusterID)
	if err != nil {
		return nil, fmt.Errorf("list cluster grants: %w", err)
	}
	defer rows.Close()

	var grants []ClusterGrant
	for rows.Next() {
		var (
			grant      ClusterGrant
			profile    string
			namespaces []byte
		)
		if err := rows.Scan(&grant.GroupID, &grant.GroupName, &profile, &namespaces); err != nil {
			return nil, fmt.Errorf("scan cluster grant: %w", err)
		}
		if err := json.Unmarshal(namespaces, &grant.Namespaces); err != nil {
			return nil, fmt.Errorf("decode cluster grant namespaces: %w", err)
		}
		grant.Profile = Profile(profile)
		grants = append(grants, grant)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list cluster grants: %w", err)
	}
	return grants, nil
}

// DeletePolicy removes a grant or returns ErrNotFound.
func (db *DB) DeletePolicy(ctx context.Context, id uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM policies WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete policy: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (db *DB) queryPolicies(ctx context.Context, sql string, args ...any) ([]Policy, error) {
	rows, err := db.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list policies: %w", err)
	}
	defer rows.Close()

	var policies []Policy
	for rows.Next() {
		policy, err := scanPolicy(rows)
		if err != nil {
			return nil, fmt.Errorf("scan policy: %w", err)
		}
		policies = append(policies, *policy)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list policies: %w", err)
	}
	return policies, nil
}

func scanPolicy(row rowScanner) (*Policy, error) {
	var (
		policy     Policy
		profile    string
		namespaces []byte
	)
	if err := row.Scan(
		&policy.ID,
		&policy.GroupID,
		&policy.ClusterID,
		&profile,
		&namespaces,
		&policy.CreatedAt,
		&policy.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(namespaces, &policy.Namespaces); err != nil {
		return nil, fmt.Errorf("decode namespaces: %w", err)
	}
	policy.Profile = Profile(profile)
	return &policy, nil
}
