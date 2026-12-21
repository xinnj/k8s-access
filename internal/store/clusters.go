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

// AccessMode selects how the platform reaches a backend API server.
type AccessMode string

const (
	AccessModeTunnel AccessMode = "tunnel"
	AccessModeDirect AccessMode = "direct"
	// AccessModeLocal is the cluster where the platform itself is installed.
	// Its credentials come from the chart's projected ServiceAccount tokens.
	AccessModeLocal AccessMode = "local"
	// LocalClusterName is the reserved, fixed cluster name of the local cluster.
	LocalClusterName = "local"
)

// ValidationState is the result of the backend bootstrap and health checks.
type ValidationState string

const (
	ValidationPending  ValidationState = "Pending"
	ValidationReady    ValidationState = "Ready"
	ValidationDegraded ValidationState = "Degraded"
)

// RBACState is the policy reconciler status for a cluster.
type RBACState string

const (
	RBACPending  RBACState = "Pending"
	RBACApplied  RBACState = "Applied"
	RBACDegraded RBACState = "Degraded"
)

// Cluster is one registered backend cluster. Secret fields hold ciphertext; the store
// never sees their plaintext.
type Cluster struct {
	ID                uuid.UUID
	Name              string
	Description       string
	AccessMode        AccessMode
	TunnelHost        *string
	TunnelPrefixEnc   *string
	TunnelUser        *string
	TunnelPasswordEnc *string
	TunnelCAEnc       *string
	DirectURL         *string
	DirectCAEnc       *string
	TLSServerName     *string
	Disabled          bool
	ValidationState   ValidationState
	RBACState         RBACState
	RBACMessage       string
	RBACSyncedAt      *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// CreateClusterParams describes a new cluster registration.
type CreateClusterParams struct {
	Name              string
	Description       string
	AccessMode        AccessMode
	TunnelHost        *string
	TunnelPrefixEnc   *string
	TunnelUser        *string
	TunnelPasswordEnc *string
	TunnelCAEnc       *string
	DirectURL         *string
	DirectCAEnc       *string
	TLSServerName     *string
}

// CreateCluster inserts a cluster row.
func (db *DB) CreateCluster(ctx context.Context, params CreateClusterParams) (*Cluster, error) {
	name := normalizeClusterName(params.Name)
	if name == "" {
		return nil, errors.New("cluster name is required")
	}

	row := db.Pool.QueryRow(ctx, `
		INSERT INTO clusters (
			id, name, description, access_mode, tunnel_host, tunnel_prefix_enc, tunnel_user,
			tunnel_password_enc, tunnel_ca_enc, direct_url, direct_ca_enc,
			tls_server_name
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id, name, description, access_mode, tunnel_host, tunnel_prefix_enc, tunnel_user,
		          tunnel_password_enc, tunnel_ca_enc, direct_url, direct_ca_enc,
		          tls_server_name, disabled, validation_state, rbac_state, rbac_message, rbac_synced_at, created_at, updated_at`,
		uuid.New(), name, params.Description, string(params.AccessMode), params.TunnelHost,
		params.TunnelPrefixEnc, params.TunnelUser, params.TunnelPasswordEnc,
		params.TunnelCAEnc, params.DirectURL, params.DirectCAEnc, params.TLSServerName)

	cluster, err := scanCluster(row)
	if err != nil {
		return nil, fmt.Errorf("create cluster: %w", err)
	}
	return cluster, nil
}

// UpdateClusterConfig replaces the editable configuration fields.
func (db *DB) UpdateClusterConfig(ctx context.Context, id uuid.UUID, params CreateClusterParams) (*Cluster, error) {
	name := normalizeClusterName(params.Name)
	if name == "" {
		return nil, errors.New("cluster name is required")
	}
	row := db.Pool.QueryRow(ctx, `
		UPDATE clusters SET
			name = $2, description = $3, access_mode = $4, tunnel_host = $5,
			tunnel_prefix_enc = $6, tunnel_user = $7, tunnel_password_enc = $8,
			tunnel_ca_enc = $9, direct_url = $10, direct_ca_enc = $11,
			tls_server_name = $12, updated_at = now()
		WHERE id = $1
		RETURNING id, name, description, access_mode, tunnel_host, tunnel_prefix_enc, tunnel_user,
		          tunnel_password_enc, tunnel_ca_enc, direct_url, direct_ca_enc,
		          tls_server_name, disabled, validation_state, rbac_state, rbac_message,
		          rbac_synced_at, created_at, updated_at`,
		id, name, params.Description, string(params.AccessMode), params.TunnelHost,
		params.TunnelPrefixEnc, params.TunnelUser, params.TunnelPasswordEnc,
		params.TunnelCAEnc, params.DirectURL, params.DirectCAEnc, params.TLSServerName)
	cluster, err := scanCluster(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("update cluster config: %w", err)
	}
	return cluster, nil
}

// GetCluster returns a cluster by ID or ErrNotFound.
func (db *DB) GetCluster(ctx context.Context, id uuid.UUID) (*Cluster, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, name, description, access_mode, tunnel_host, tunnel_prefix_enc, tunnel_user,
		       tunnel_password_enc, tunnel_ca_enc, direct_url, direct_ca_enc,
		       tls_server_name, disabled, validation_state, rbac_state, rbac_message, rbac_synced_at, created_at, updated_at
		FROM clusters
		WHERE id = $1`, id)

	cluster, err := scanCluster(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get cluster: %w", err)
	}
	return cluster, nil
}

// GetClusterByName returns a cluster by case-insensitive name or ErrNotFound.
func (db *DB) GetClusterByName(ctx context.Context, name string) (*Cluster, error) {
	row := db.Pool.QueryRow(ctx, `
		SELECT id, name, description, access_mode, tunnel_host, tunnel_prefix_enc, tunnel_user,
		       tunnel_password_enc, tunnel_ca_enc, direct_url, direct_ca_enc,
		       tls_server_name, disabled, validation_state, rbac_state, rbac_message, rbac_synced_at, created_at, updated_at
		FROM clusters
		WHERE name = $1`, normalizeClusterName(name))

	cluster, err := scanCluster(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get cluster by name: %w", err)
	}
	return cluster, nil
}

// EnsureLocalCluster creates the local cluster row when it is missing and marks an
// existing local row Ready. A row with the same name but another access mode is
// left alone and returned with its own mode, so the caller can report the clash.
// Restarts are idempotent: disabled state and the description of an existing row
// are never overwritten.
func (db *DB) EnsureLocalCluster(ctx context.Context, name, description string) (*Cluster, error) {
	name = normalizeClusterName(name)
	if name == "" {
		return nil, errors.New("cluster name is required")
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO clusters (id, name, description, access_mode, validation_state)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (name) DO NOTHING`,
		uuid.New(), name, description, string(AccessModeLocal), string(ValidationReady)); err != nil {
		return nil, fmt.Errorf("ensure local cluster: %w", err)
	}
	cluster, err := db.GetClusterByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if cluster.AccessMode != AccessModeLocal {
		return cluster, nil
	}
	if cluster.ValidationState != ValidationReady {
		if err := db.SetClusterValidationState(ctx, cluster.ID, ValidationReady); err != nil {
			return nil, err
		}
		cluster.ValidationState = ValidationReady
	}
	return cluster, nil
}

// ListClusters returns all clusters ordered by name, with the local cluster first.
func (db *DB) ListClusters(ctx context.Context) ([]Cluster, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, name, description, access_mode, tunnel_host, tunnel_prefix_enc, tunnel_user,
		       tunnel_password_enc, tunnel_ca_enc, direct_url, direct_ca_enc,
		       tls_server_name, disabled, validation_state, rbac_state, rbac_message, rbac_synced_at, created_at, updated_at
		FROM clusters
		ORDER BY (access_mode = 'local') DESC, name`)
	if err != nil {
		return nil, fmt.Errorf("list clusters: %w", err)
	}
	defer rows.Close()

	var clusters []Cluster
	for rows.Next() {
		cluster, err := scanCluster(rows)
		if err != nil {
			return nil, fmt.Errorf("scan cluster: %w", err)
		}
		clusters = append(clusters, *cluster)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list clusters: %w", err)
	}
	return clusters, nil
}

// UpdateClusterConnection corrects the direct connection settings while the
// cluster is not Ready, so no stale validation result is implied.
func (db *DB) UpdateClusterConnection(ctx context.Context, id uuid.UUID, directURL, tlsServerName string) error {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE clusters
		SET direct_url = $2,
		    tls_server_name = NULLIF($3, ''),
		    updated_at = now()
		WHERE id = $1 AND access_mode = 'direct' AND validation_state <> $4`,
		id, directURL, tlsServerName, string(ValidationReady))
	if err != nil {
		return fmt.Errorf("update cluster connection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateClusterDescription changes only the human-readable description.
func (db *DB) UpdateClusterDescription(ctx context.Context, id uuid.UUID, description string) error {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE clusters SET description = $2, updated_at = now()
		WHERE id = $1`, id, description)
	if err != nil {
		return fmt.Errorf("update cluster description: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetClusterRBACStatus records the policy reconciler result.
func (db *DB) SetClusterRBACStatus(ctx context.Context, id uuid.UUID, state RBACState, message string) error {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE clusters
		SET rbac_state = $2, rbac_message = $3, rbac_synced_at = now(), updated_at = now()
		WHERE id = $1`, id, string(state), message)
	if err != nil {
		return fmt.Errorf("set cluster RBAC status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetClusterDisabled enables or disables a cluster.
func (db *DB) SetClusterDisabled(ctx context.Context, id uuid.UUID, disabled bool) error {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE clusters SET disabled = $2, updated_at = now()
		WHERE id = $1`, id, disabled)
	if err != nil {
		return fmt.Errorf("set cluster disabled: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetClusterValidationState records the bootstrap/health state.
func (db *DB) SetClusterValidationState(ctx context.Context, id uuid.UUID, state ValidationState) error {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE clusters SET validation_state = $2, updated_at = now()
		WHERE id = $1`, id, string(state))
	if err != nil {
		return fmt.Errorf("set cluster validation state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteCluster removes a cluster and all dependent rows.
func (db *DB) DeleteCluster(ctx context.Context, id uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM clusters WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete cluster: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func scanCluster(row rowScanner) (*Cluster, error) {
	var (
		cluster    Cluster
		accessMode string
		validation string
		rbacState  string
	)
	err := row.Scan(
		&cluster.ID,
		&cluster.Name,
		&cluster.Description,
		&accessMode,
		&cluster.TunnelHost,
		&cluster.TunnelPrefixEnc,
		&cluster.TunnelUser,
		&cluster.TunnelPasswordEnc,
		&cluster.TunnelCAEnc,
		&cluster.DirectURL,
		&cluster.DirectCAEnc,
		&cluster.TLSServerName,
		&cluster.Disabled,
		&validation,
		&rbacState,
		&cluster.RBACMessage,
		&cluster.RBACSyncedAt,
		&cluster.CreatedAt,
		&cluster.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	cluster.AccessMode = AccessMode(accessMode)
	cluster.ValidationState = ValidationState(validation)
	cluster.RBACState = RBACState(rbacState)
	return &cluster, nil
}

func normalizeClusterName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
