package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ClusterCreds holds encrypted backend credentials.
type ClusterCreds struct {
	ClusterID uuid.UUID
	TokenEnc  string
	CAEnc     string
}

type execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// PutProvisionerCreds upserts the encrypted provisioner token and CA.
func (db *DB) PutProvisionerCreds(ctx context.Context, clusterID uuid.UUID, tokenEnc, caEnc string) error {
	return db.putClusterCreds(ctx, db.Pool, "provisioner_creds", clusterID, tokenEnc, caEnc)
}

// GetProvisionerCreds returns the encrypted provisioner credentials or ErrNotFound.
func (db *DB) GetProvisionerCreds(ctx context.Context, clusterID uuid.UUID) (*ClusterCreds, error) {
	return db.getClusterCreds(ctx, "provisioner_creds", clusterID)
}

// PutImpersonatorCreds upserts the encrypted impersonator token and CA.
func (db *DB) PutImpersonatorCreds(ctx context.Context, clusterID uuid.UUID, tokenEnc, caEnc string) error {
	return db.putClusterCreds(ctx, db.Pool, "impersonator_creds", clusterID, tokenEnc, caEnc)
}

// GetImpersonatorCreds returns the encrypted impersonator credentials or ErrNotFound.
func (db *DB) GetImpersonatorCreds(ctx context.Context, clusterID uuid.UUID) (*ClusterCreds, error) {
	return db.getClusterCreds(ctx, "impersonator_creds", clusterID)
}

// PersistBootstrapResult stores both credentials, records the result CA on a
// direct cluster, and marks the cluster Ready in one transaction.
func (db *DB) PersistBootstrapResult(ctx context.Context, clusterID uuid.UUID, provisionerTokenEnc, impersonatorTokenEnc, caEnc string) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin bootstrap persistence: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE clusters
		SET direct_ca_enc = CASE WHEN access_mode = 'direct' THEN $2 ELSE direct_ca_enc END,
		    validation_state = $3,
		    rbac_state = $4,
		    rbac_message = '',
		    rbac_synced_at = NULL,
		    updated_at = now()
		WHERE id = $1`, clusterID, caEnc, string(ValidationReady), string(RBACPending))
	if err != nil {
		return fmt.Errorf("persist cluster bootstrap state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := db.putClusterCreds(ctx, tx, "provisioner_creds", clusterID, provisionerTokenEnc, caEnc); err != nil {
		return err
	}
	if err := db.putClusterCreds(ctx, tx, "impersonator_creds", clusterID, impersonatorTokenEnc, caEnc); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit bootstrap persistence: %w", err)
	}
	return nil
}

func (db *DB) putClusterCreds(ctx context.Context, exec execer, table string, clusterID uuid.UUID, tokenEnc, caEnc string) error {
	query := fmt.Sprintf(`
		INSERT INTO %s (cluster_id, token_enc, ca_enc)
		VALUES ($1, $2, $3)
		ON CONFLICT (cluster_id) DO UPDATE
		SET token_enc = EXCLUDED.token_enc,
		    ca_enc = EXCLUDED.ca_enc,
		    updated_at = now()`, table)
	if _, err := exec.Exec(ctx, query, clusterID, tokenEnc, caEnc); err != nil {
		return fmt.Errorf("put %s: %w", table, err)
	}
	return nil
}

func (db *DB) getClusterCreds(ctx context.Context, table string, clusterID uuid.UUID) (*ClusterCreds, error) {
	query := fmt.Sprintf(`
		SELECT cluster_id, token_enc, ca_enc
		FROM %s
		WHERE cluster_id = $1`, table)
	var creds ClusterCreds
	if err := db.Pool.QueryRow(ctx, query, clusterID).Scan(
		&creds.ClusterID, &creds.TokenEnc, &creds.CAEnc,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get %s: %w", table, err)
	}
	return &creds, nil
}
