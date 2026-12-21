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

// Kubeconfig sources. Only user-sourced rows are listed, downloaded or deleted through
// the kubeconfig API; assistant and manage rows are internal short-lived tokens.
const (
	SourceUser      = "user"
	SourceAssistant = "assistant"
	SourceManage    = "manage"
)

// Kubeconfig is one user kubeconfig. The token is bound to one cluster. TokenHash is
// used by the gateway; TokenEnc is only selected by portal-facing queries.
type Kubeconfig struct {
	ID                 uuid.UUID
	UserID             uuid.UUID
	ClusterID          uuid.UUID
	ClusterName        string
	ClusterDescription string
	AccessMode         AccessMode
	ValidationState    ValidationState
	ClusterDisabled    bool
	TokenHash          string
	TokenEnc           string
	Label              string
	Source             string
	CreatedAt          time.Time
	ExpiresAt          *time.Time
	LastUsedAt         *time.Time
}

// CreateKubeconfigParams describes a new kubeconfig.
type CreateKubeconfigParams struct {
	UserID    uuid.UUID
	ClusterID uuid.UUID
	TokenHash string
	TokenEnc  string
	Label     string
	ExpiresAt *time.Time
	// Source distinguishes user-downloadable kubeconfigs from internal assistant or
	// manage tokens. Empty means "user".
	Source string
}

// UserClusterGrant is a policy joined to the user's group and cluster.
type UserClusterGrant struct {
	ClusterID       uuid.UUID
	ClusterName     string
	Description     string
	AccessMode      AccessMode
	ValidationState ValidationState
	ClusterDisabled bool
	GroupName       string
	Profile         Profile
	Namespaces      []string
}

// CreateKubeconfig inserts a kubeconfig row.
func (db *DB) CreateKubeconfig(ctx context.Context, params CreateKubeconfigParams) (*Kubeconfig, error) {
	if params.UserID == uuid.Nil || params.ClusterID == uuid.Nil {
		return nil, errors.New("user and cluster are required")
	}
	if params.TokenHash == "" || params.TokenEnc == "" {
		return nil, errors.New("token hash and encrypted token are required")
	}
	source := params.Source
	if source == "" {
		source = SourceUser
	}
	if source != SourceUser && source != SourceAssistant && source != SourceManage {
		return nil, errors.New("invalid kubeconfig source")
	}

	row := db.Pool.QueryRow(ctx, `
		INSERT INTO kubeconfigs (id, user_id, cluster_id, token_hash, token_enc, label, expires_at, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, user_id, cluster_id, token_hash, token_enc, label, source,
		          created_at, expires_at, last_used_at`,
		uuid.New(), params.UserID, params.ClusterID, params.TokenHash, params.TokenEnc,
		params.Label, params.ExpiresAt, source)

	config, err := scanKubeconfig(row)
	if err != nil {
		return nil, fmt.Errorf("create kubeconfig: %w", err)
	}
	return config, nil
}

// GetKubeconfigByHash returns the authentication row for a token hash. It never selects
// the encrypted token, so the gateway cannot read token material.
func (db *DB) GetKubeconfigByHash(ctx context.Context, tokenHash string) (*Kubeconfig, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, user_id, cluster_id, token_hash, label, source, created_at,
		       expires_at, last_used_at
		FROM kubeconfigs
		WHERE token_hash = $1`, tokenHash)

	config, err := scanKubeconfigAuth(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get kubeconfig by hash: %w", err)
	}
	return config, nil
}

// GetKubeconfigForUser returns one kubeconfig for its owner, including the encrypted
// token needed for a re-download.
func (db *DB) GetKubeconfigForUser(ctx context.Context, id, userID uuid.UUID) (*Kubeconfig, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT k.id, k.user_id, k.cluster_id, c.name, c.access_mode, c.validation_state,
		       c.disabled, k.token_hash, k.token_enc, k.label, k.source, k.created_at,
		       k.expires_at, k.last_used_at
		FROM kubeconfigs k
		JOIN clusters c ON c.id = k.cluster_id
		WHERE k.id = $1 AND k.user_id = $2 AND k.source = 'user'`, id, userID)

	config, err := scanKubeconfigWithSecret(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get kubeconfig for user: %w", err)
	}
	return config, nil
}

// ListKubeconfigsForUser returns the user's kubeconfig metadata, newest first.
func (db *DB) ListKubeconfigsForUser(ctx context.Context, userID uuid.UUID) ([]Kubeconfig, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT k.id, k.user_id, k.cluster_id, c.name, c.description, c.access_mode,
		       c.validation_state, c.disabled, k.token_hash, k.label, k.source,
		       k.created_at, k.expires_at, k.last_used_at
		FROM kubeconfigs k
		JOIN clusters c ON c.id = k.cluster_id
		WHERE k.user_id = $1 AND k.source = 'user'
		ORDER BY k.created_at DESC, k.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list kubeconfigs: %w", err)
	}
	defer rows.Close()

	var configs []Kubeconfig
	for rows.Next() {
		config, err := scanKubeconfigJoined(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kubeconfig: %w", err)
		}
		configs = append(configs, *config)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list kubeconfigs: %w", err)
	}
	return configs, nil
}

// TouchKubeconfig records the last use time.
func (db *DB) TouchKubeconfig(ctx context.Context, id uuid.UUID, at time.Time) error {
	tag, err := db.Pool.Exec(ctx, `UPDATE kubeconfigs SET last_used_at = $2 WHERE id = $1`, id, at)
	if err != nil {
		return fmt.Errorf("touch kubeconfig: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteKubeconfigForUser removes a user's kubeconfig or returns ErrNotFound.
func (db *DB) DeleteKubeconfigForUser(ctx context.Context, id, userID uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM kubeconfigs WHERE id = $1 AND user_id = $2 AND source = 'user'`, id, userID)
	if err != nil {
		return fmt.Errorf("delete kubeconfig: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UserHasClusterAccess reports whether the user has at least one grant on the cluster.
func (db *DB) UserHasClusterAccess(ctx context.Context, userID, clusterID uuid.UUID) (bool, error) {
	var exists bool
	err := db.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM group_members m
			JOIN policies p ON p.group_id = m.group_id
			WHERE m.user_id = $1 AND p.cluster_id = $2
		)`, userID, clusterID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check cluster access: %w", err)
	}
	return exists, nil
}

// ListUserClusterGrants returns the user's grants with cluster and group names.
func (db *DB) ListUserClusterGrants(ctx context.Context, userID uuid.UUID) ([]UserClusterGrant, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT c.id, c.name, c.description, c.access_mode, c.validation_state, c.disabled,
		       g.name, p.profile, p.namespaces
		FROM policies p
		JOIN groups g ON g.id = p.group_id
		JOIN group_members m ON m.group_id = g.id
		JOIN clusters c ON c.id = p.cluster_id
		WHERE m.user_id = $1
		ORDER BY (c.access_mode = 'local') DESC, c.name, g.name, p.profile`, userID)
	if err != nil {
		return nil, fmt.Errorf("list user cluster grants: %w", err)
	}
	defer rows.Close()

	var grants []UserClusterGrant
	for rows.Next() {
		var (
			grant      UserClusterGrant
			accessMode string
			validation string
			profile    string
			namespaces []byte
		)
		if err := rows.Scan(
			&grant.ClusterID, &grant.ClusterName, &grant.Description, &accessMode, &validation,
			&grant.ClusterDisabled, &grant.GroupName, &profile, &namespaces,
		); err != nil {
			return nil, fmt.Errorf("scan user cluster grant: %w", err)
		}
		if err := json.Unmarshal(namespaces, &grant.Namespaces); err != nil {
			return nil, fmt.Errorf("decode grant namespaces: %w", err)
		}
		grant.AccessMode = AccessMode(accessMode)
		grant.ValidationState = ValidationState(validation)
		grant.Profile = Profile(profile)
		grants = append(grants, grant)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user cluster grants: %w", err)
	}
	return grants, nil
}

func scanKubeconfig(row rowScanner) (*Kubeconfig, error) {
	var config Kubeconfig
	if err := row.Scan(
		&config.ID, &config.UserID, &config.ClusterID, &config.TokenHash,
		&config.TokenEnc, &config.Label, &config.Source, &config.CreatedAt,
		&config.ExpiresAt, &config.LastUsedAt,
	); err != nil {
		return nil, err
	}
	return &config, nil
}

func scanKubeconfigAuth(row rowScanner) (*Kubeconfig, error) {
	var config Kubeconfig
	if err := row.Scan(
		&config.ID, &config.UserID, &config.ClusterID, &config.TokenHash,
		&config.Label, &config.Source, &config.CreatedAt, &config.ExpiresAt,
		&config.LastUsedAt,
	); err != nil {
		return nil, err
	}
	return &config, nil
}

func scanKubeconfigJoined(row rowScanner) (*Kubeconfig, error) {
	var (
		config     Kubeconfig
		accessMode string
		validation string
	)
	if err := row.Scan(
		&config.ID, &config.UserID, &config.ClusterID, &config.ClusterName,
		&config.ClusterDescription, &accessMode, &validation, &config.ClusterDisabled,
		&config.TokenHash, &config.Label, &config.Source, &config.CreatedAt,
		&config.ExpiresAt, &config.LastUsedAt,
	); err != nil {
		return nil, err
	}
	config.AccessMode = AccessMode(accessMode)
	config.ValidationState = ValidationState(validation)
	return &config, nil
}

func scanKubeconfigWithSecret(row rowScanner) (*Kubeconfig, error) {
	var (
		config     Kubeconfig
		accessMode string
		validation string
	)
	if err := row.Scan(
		&config.ID, &config.UserID, &config.ClusterID, &config.ClusterName,
		&accessMode, &validation, &config.ClusterDisabled, &config.TokenHash,
		&config.TokenEnc, &config.Label, &config.Source, &config.CreatedAt,
		&config.ExpiresAt, &config.LastUsedAt,
	); err != nil {
		return nil, err
	}
	config.AccessMode = AccessMode(accessMode)
	config.ValidationState = ValidationState(validation)
	return &config, nil
}
