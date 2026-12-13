package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// RoleNames are the database login roles used by the two deployments.
type RoleNames struct {
	Portal  string
	Gateway string
}

// GrantRoles applies the least-privilege split after migrations. The roles themselves
// are created by the deployment (they need LOGIN and credentials); this function grants
// only the table privileges each deployment needs.
func (db *DB) GrantRoles(ctx context.Context, schema string, roles RoleNames) error {
	if schema == "" || roles.Portal == "" || roles.Gateway == "" {
		return errors.New("schema and both role names are required")
	}
	qSchema := pgx.Identifier{schema}.Sanitize()
	qPortal := pgx.Identifier{roles.Portal}.Sanitize()
	qGateway := pgx.Identifier{roles.Gateway}.Sanitize()

	statements := []string{
		fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s, %s`, qSchema, qPortal, qGateway),

		// The portal owns the management plane and needs full table access.
		fmt.Sprintf(`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %s TO %s`, qSchema, qPortal),
		fmt.Sprintf(`GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %s TO %s`, qSchema, qPortal),
		fmt.Sprintf(`GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA %s TO %s`, qSchema, qPortal),

		// The gateway reads auth and policy state, plus the impersonator credential.
		// It deliberately has no grant on provisioner_creds.
		fmt.Sprintf(`GRANT SELECT ON TABLE %s.users, %s.groups, %s.group_members, `+
			`%s.clusters, %s.impersonator_creds, %s.policies TO %s`,
			qSchema, qSchema, qSchema, qSchema, qSchema, qSchema, qGateway),
		// The gateway needs auth metadata, never the encrypted token. Keep this column
		// list in sync with the SELECT in GetKubeconfigByHash.
		fmt.Sprintf(`GRANT SELECT (id, user_id, cluster_id, token_hash, label, source, `+
			`created_at, expires_at, last_used_at) ON %s.kubeconfigs TO %s`, qSchema, qGateway),
		fmt.Sprintf(`REVOKE ALL PRIVILEGES ON %s.provisioner_creds FROM %s`, qSchema, qGateway),

		// The gateway's only writes are the last-used timestamp and health state.
		fmt.Sprintf(`GRANT UPDATE (last_used_at) ON %s.kubeconfigs TO %s`, qSchema, qGateway),
		fmt.Sprintf(`GRANT UPDATE (validation_state) ON %s.clusters TO %s`, qSchema, qGateway),
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin role grants: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("apply role grants: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit role grants: %w", err)
	}
	return nil
}
