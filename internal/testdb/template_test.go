package testdb_test

import (
	"context"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/testdb"
)

func testDBName(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	return u.Path
}

func TestNewClonesMigratedTemplateDatabase(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" && os.Getenv("DATABASE_URL") == "" {
		t.Skip("set TEST_DATABASE_URL or DATABASE_URL to run Postgres tests")
	}

	start := time.Now()
	db, dsn := testdb.NewWithDSN(t)
	firstClone := time.Since(start)
	name := testDBName(t, dsn)
	if name == "" {
		t.Fatal("cloned DSN has no database")
	}

	// A fresh clone is migrated.
	var auditDays, conversationLimit int
	if err := db.Pool.QueryRow(context.Background(),
		`SELECT audit_days, conversation_limit FROM retention_settings WHERE id = 1`).
		Scan(&auditDays, &conversationLimit); err != nil {
		t.Fatalf("retention_settings in cloned database: %v", err)
	}
	if auditDays != 30 || conversationLimit != 20 {
		t.Fatalf("defaults = %d/%d, want 30/20", auditDays, conversationLimit)
	}

	// Its rows belong to this clone only.
	if _, err := db.Pool.Exec(context.Background(),
		`INSERT INTO groups (id, name) VALUES (gen_random_uuid(), 'template-probe')`); err != nil {
		t.Fatalf("insert group: %v", err)
	}

	start = time.Now()
	db2, dsn2 := testdb.NewWithDSN(t)
	secondClone := time.Since(start)
	if testDBName(t, dsn2) == name {
		t.Fatal("two test databases share one database")
	}
	if _, err := db2.Pool.Exec(context.Background(),
		`INSERT INTO groups (id, name) VALUES (gen_random_uuid(), 'second-database-only')`); err != nil {
		t.Fatalf("insert into second clone: %v", err)
	}
	var count int
	if err := db.Pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM groups WHERE name = 'second-database-only'`).Scan(&count); err != nil {
		t.Fatalf("count in first clone: %v", err)
	}
	if count != 0 {
		t.Fatal("clones share rows")
	}

	t.Logf("first clone %v, second clone %v", firstClone, secondClone)
}

func TestUnmigratedCloneIsEmpty(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" && os.Getenv("DATABASE_URL") == "" {
		t.Skip("set TEST_DATABASE_URL or DATABASE_URL to run Postgres tests")
	}
	db, dsn := testdb.NewUnmigratedWithDSN(t)
	if testDBName(t, dsn) == "" {
		t.Fatal("unmigrated clone has no database")
	}
	var exists bool
	if err := db.Pool.QueryRow(context.Background(), `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = current_schema() AND table_name = 'schema_migrations'
		)`).Scan(&exists); err != nil {
		t.Fatalf("check tables: %v", err)
	}
	if exists {
		t.Fatal("unmigrated clone should not include schema_migrations")
	}
	var tableExists bool
	if err := db.Pool.QueryRow(context.Background(), `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = current_schema() AND table_name = 'users'
		)`).Scan(&tableExists); err != nil {
		t.Fatalf("check users: %v", err)
	}
	if tableExists {
		t.Fatal("unmigrated clone should be empty")
	}
}
