// Package testdb creates isolated Postgres schemas for integration tests.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/xinnj/k8s-access/internal/store"
)

// New creates a migrated store in a temporary schema and drops it at cleanup.
func New(tb testing.TB) *store.DB {
	tb.Helper()
	db, _ := NewWithDSN(tb)
	return db
}

// NewWithDSN is New plus the schema-scoped DSN.
func NewWithDSN(tb testing.TB) (*store.DB, string) {
	tb.Helper()
	db, dsn := NewUnmigratedWithDSN(tb)
	if err := db.Migrate(context.Background()); err != nil {
		tb.Fatalf("migrate: %v", err)
	}
	return db, dsn
}

// NewUnmigrated creates an empty store in a temporary schema and drops it at
// cleanup. The schema exists but no migrations have been applied, which models
// a process that starts before the portal has created the tables.
func NewUnmigrated(tb testing.TB) *store.DB {
	tb.Helper()
	db, _ := NewUnmigratedWithDSN(tb)
	return db
}

// NewUnmigratedWithDSN is NewUnmigrated plus the schema-scoped DSN.
func NewUnmigratedWithDSN(tb testing.TB) (*store.DB, string) {
	tb.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		tb.Skip("set TEST_DATABASE_URL or DATABASE_URL to run Postgres tests")
	}

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		tb.Fatalf("connect to Postgres: %v", err)
	}

	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		_ = admin.Close(ctx)
		tb.Fatalf("generate schema suffix: %v", err)
	}
	schema := "k8s_access_test_" + hex.EncodeToString(suffix)

	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		_ = admin.Close(ctx)
		tb.Fatalf("create schema %s: %v", schema, err)
	}

	testDSN, err := WithSearchPath(dsn, schema)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		_ = admin.Close(ctx)
		tb.Fatalf("build test DSN: %v", err)
	}

	db, err := store.Open(ctx, testDSN)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		_ = admin.Close(ctx)
		tb.Fatalf("open store: %v", err)
	}

	tb.Cleanup(func() {
		db.Close()
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
			tb.Errorf("drop schema %s: %v", schema, err)
		}
		_ = admin.Close(ctx)
	})

	return db, testDSN
}

// WithSearchPath adds a search_path runtime parameter to a postgres URL.
func WithSearchPath(dsn, schema string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("DATABASE_URL must be a postgres:// URL: %w", err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Schema returns the search_path schema from a test DSN.
func Schema(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return ""
	}
	return u.Query().Get("search_path")
}
