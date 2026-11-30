package store_test

import (
	"context"
	"testing"
)

func TestMigrateIsIdempotent(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
}

func TestMigrateCreatesCoreTables(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	tables := []string{
		"users",
		"user_identities",
		"groups",
		"group_members",
		"clusters",
		"provisioner_creds",
		"impersonator_creds",
		"policies",
		"kubeconfigs",
		"sessions",
		"audit_events",
	}

	for _, table := range tables {
		var exists bool
		err := db.Pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM information_schema.tables
				WHERE table_schema = current_schema()
				  AND table_name = $1
			)`, table).Scan(&exists)
		if err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Errorf("table %s is missing", table)
		}
	}
}
