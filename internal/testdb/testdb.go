// Package testdb creates isolated Postgres databases for integration tests.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/xinnj/k8s-access/internal/store"
)

// templateCache holds one migrated template database per database server. Each test
// clones it with CREATE DATABASE ... TEMPLATE, which is far cheaper than replaying
// every migration in a fresh database. Cloning a database needs a role that may
// create databases; the test database role in this project is the server superuser.
var templateCache sync.Map // map[string]*templateEntry

type templateEntry struct {
	once sync.Once
	name string
	err  error
}

// New creates a migrated store in a temporary database and drops it at cleanup.
func New(tb testing.TB) *store.DB {
	tb.Helper()
	db, _ := NewWithDSN(tb)
	return db
}

// NewWithDSN is New plus the URL of the temporary database.
func NewWithDSN(tb testing.TB) (*store.DB, string) {
	tb.Helper()
	dsn := testDSN(tb)
	template := templateDatabase(tb, dsn, true)
	return cloneDatabase(tb, dsn, template)
}

// NewUnmigrated creates an empty store in a temporary database and drops it at
// cleanup. No migrations have been applied, which models a process that starts
// before the portal has created the tables.
func NewUnmigrated(tb testing.TB) *store.DB {
	tb.Helper()
	db, _ := NewUnmigratedWithDSN(tb)
	return db
}

// NewUnmigratedWithDSN is NewUnmigrated plus the URL of the temporary database.
func NewUnmigratedWithDSN(tb testing.TB) (*store.DB, string) {
	tb.Helper()
	dsn := testDSN(tb)
	template := templateDatabase(tb, dsn, false)
	return cloneDatabase(tb, dsn, template)
}

func testDSN(tb testing.TB) string {
	tb.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		tb.Skip("set TEST_DATABASE_URL or DATABASE_URL to run Postgres tests")
	}
	return dsn
}

// templateDatabase returns the migrated (or empty) template database for the server,
// building it once per test binary.
func templateDatabase(tb testing.TB, dsn string, migrate bool) string {
	tb.Helper()
	key := serverKey(dsn)
	if !migrate {
		key += "\x00empty"
	}
	entryValue, _ := templateCache.LoadOrStore(key, &templateEntry{})
	entry := entryValue.(*templateEntry)
	entry.once.Do(func() {
		entry.name, entry.err = buildTemplate(dsn, migrate)
	})
	if entry.err != nil {
		tb.Fatalf("build template database: %v", entry.err)
	}
	return entry.name
}

func serverKey(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	u.Path = ""
	return u.String()
}

// buildTemplate creates a database and, for the migrated template, runs every migration
// in it. The template lives for the test binary; tests drop only their own clones.
func buildTemplate(dsn string, migrate bool) (string, error) {
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return "", err
	}
	defer admin.Close(ctx)

	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	prefix := "k8s_access_template_"
	if !migrate {
		prefix = "k8s_access_empty_"
	}
	name := prefix + hex.EncodeToString(suffix)

	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		return "", fmt.Errorf("create template database %s: %w", name, err)
	}
	if !migrate {
		return name, nil
	}
	templateDSN, err := withDatabase(dsn, name)
	if err != nil {
		return "", err
	}
	db, err := store.Open(ctx, templateDSN)
	if err != nil {
		return "", err
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return "", fmt.Errorf("migrate template database: %w", err)
	}
	return name, nil
}

// terminateTemplateConnections ends sessions still connected to the template database.
// A leftover session makes CREATE DATABASE ... TEMPLATE fail while the pool closes.
func terminateTemplateConnections(tb testing.TB, admin *pgx.Conn, name string) {
	tb.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := admin.Exec(context.Background(),
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity
			 WHERE datname = $1 AND pid <> pg_backend_pid()`, name)
		if err != nil {
			// Another session may hold an object lock; retry briefly.
			if time.Now().After(deadline) {
				tb.Fatalf("terminate template connections: %v", err)
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		var active int
		if err := admin.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, name).
			Scan(&active); err != nil {
			tb.Fatalf("count template connections: %v", err)
		}
		if active == 0 {
			return
		}
		if time.Now().After(deadline) {
			tb.Fatalf("template database %s still has %d open connections", name, active)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// cloneDatabase creates a fresh database from template and opens a store on it.
func cloneDatabase(tb testing.TB, dsn, template string) (*store.DB, string) {
	tb.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		tb.Fatalf("connect to Postgres: %v", err)
	}

	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		_ = admin.Close(ctx)
		tb.Fatalf("generate database suffix: %v", err)
	}
	name := "k8s_access_test_" + hex.EncodeToString(suffix)
	terminateTemplateConnections(tb, admin, template)

	if _, err := admin.Exec(ctx,
		"CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+
			" TEMPLATE "+pgx.Identifier{template}.Sanitize()); err != nil {
		_ = admin.Close(ctx)
		tb.Fatalf("clone database %s from %s: %v", name, template, err)
	}

	testDSN, err := withDatabase(dsn, name)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		_ = admin.Close(ctx)
		tb.Fatalf("build test DSN: %v", err)
	}

	db, err := store.Open(ctx, testDSN)
	if err != nil {
		_, _ = admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		_ = admin.Close(ctx)
		tb.Fatalf("open store: %v", err)
	}

	tb.Cleanup(func() {
		db.Close()
		if _, err := admin.Exec(ctx,
			"DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			tb.Errorf("drop database %s: %v", name, err)
		}
		_ = admin.Close(ctx)
	})

	return db, testDSN
}

func withDatabase(dsn, name string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("DATABASE_URL must be a postgres:// URL: %w", err)
	}
	u.Path = "/" + name
	return u.String(), nil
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
