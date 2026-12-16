package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

// TestGroupAIAccessMigrationBackfillsExistingGroups migrates to the schema just before
// 0011, creates a group, then applies 0011. Removing the UPDATE from the migration would
// silently revoke AI from every existing group, so this upgrade path is pinned directly.
func TestGroupAIAccessMigrationBackfillsExistingGroups(t *testing.T) {
	db, dsn := testdb.NewUnmigratedWithDSN(t)
	ctx := context.Background()

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open migration connection: %v", err)
	}
	defer sqlDB.Close()
	driver, err := migratepgx.WithInstance(sqlDB, &migratepgx.Config{})
	if err != nil {
		t.Fatalf("migration driver: %v", err)
	}
	source, err := iofs.New(os.DirFS("migrations"), ".")
	if err != nil {
		t.Fatalf("migration source: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", source, "pgx5", driver)
	if err != nil {
		t.Fatalf("migrator: %v", err)
	}
	defer func() { _, _ = m.Close() }()

	if err := m.Migrate(10); err != nil {
		t.Fatalf("migrate to 0010: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO groups (id, name) VALUES ($1, 'legacy-team')`, uuid.New()); err != nil {
		t.Fatalf("insert legacy group: %v", err)
	}
	if err := m.Migrate(11); err != nil {
		t.Fatalf("migrate to 0011: %v", err)
	}

	var allowed bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT ai_access FROM groups WHERE name = 'legacy-team'`).Scan(&allowed); err != nil {
		t.Fatalf("read legacy group: %v", err)
	}
	if !allowed {
		t.Fatal("existing groups must keep AI access after the upgrade")
	}

	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO groups (id, name) VALUES ($1, 'new-team')`, uuid.New()); err != nil {
		t.Fatalf("insert new group: %v", err)
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT ai_access FROM groups WHERE name = 'new-team'`).Scan(&allowed); err != nil {
		t.Fatalf("read new group: %v", err)
	}
	if allowed {
		t.Fatal("groups created after the migration must start without AI access")
	}
}

// TestConversationArchiveMigrationKeepsRows migrates to 0012, archives a conversation,
// then applies 0013. The row must survive the removed state and the column must be gone.
func TestConversationArchiveMigrationKeepsRows(t *testing.T) {
	db, dsn := testdb.NewUnmigratedWithDSN(t)
	ctx := context.Background()

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open migration connection: %v", err)
	}
	defer sqlDB.Close()
	driver, err := migratepgx.WithInstance(sqlDB, &migratepgx.Config{})
	if err != nil {
		t.Fatalf("migration driver: %v", err)
	}
	source, err := iofs.New(os.DirFS("migrations"), ".")
	if err != nil {
		t.Fatalf("migration source: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", source, "pgx5", driver)
	if err != nil {
		t.Fatalf("migrator: %v", err)
	}
	defer func() { _, _ = m.Close() }()

	if err := m.Migrate(12); err != nil {
		t.Fatalf("migrate to 0012: %v", err)
	}
	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "archive-migration@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "archive-migration", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "old",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE assistant_conversations SET status = 'archived' WHERE id = $1`,
		conversation.ID); err != nil {
		t.Fatalf("archive conversation: %v", err)
	}

	if err := m.Migrate(13); err != nil {
		t.Fatalf("migrate to 0013: %v", err)
	}

	var exists bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM assistant_conversations WHERE id = $1)`,
		conversation.ID).Scan(&exists); err != nil {
		t.Fatalf("conversation exists: %v", err)
	}
	if !exists {
		t.Fatal("the migration deleted the archived conversation instead of activating it")
	}
	var columns int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.columns
		 WHERE table_schema = current_schema()
		   AND table_name = 'assistant_conversations'
		   AND column_name = 'status'`).Scan(&columns); err != nil {
		t.Fatalf("count status columns: %v", err)
	}
	if columns != 0 {
		t.Fatal("the status column survived the migration")
	}
}

// TestLogSourceVictoriaLogsKindMigration migrates to 0018, keeps an existing
// Elasticsearch source, then applies 0019. The upgraded constraint must allow the
// VictoriaLogs kind while still rejecting unknown kinds.
func TestLogSourceVictoriaLogsKindMigration(t *testing.T) {
	db, dsn := testdb.NewUnmigratedWithDSN(t)
	ctx := context.Background()

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open migration connection: %v", err)
	}
	defer sqlDB.Close()
	driver, err := migratepgx.WithInstance(sqlDB, &migratepgx.Config{})
	if err != nil {
		t.Fatalf("migration driver: %v", err)
	}
	source, err := iofs.New(os.DirFS("migrations"), ".")
	if err != nil {
		t.Fatalf("migration source: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", source, "pgx5", driver)
	if err != nil {
		t.Fatalf("migrator: %v", err)
	}
	defer func() { _, _ = m.Close() }()

	if err := m.Migrate(18); err != nil {
		t.Fatalf("migrate to 0018: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "vl-kind-migration", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SaveLogSource(ctx, store.LogSource{
		ClusterID: cluster.ID, Kind: "elasticsearch", AccessMode: "api_proxy",
		URL: "http://elasticsearch.logging.svc:9200", IndexPattern: "logstash-*",
		AuthType: "none", FieldMap: json.RawMessage(`{}`), Enabled: true,
	}); err != nil {
		t.Fatalf("save Elasticsearch source before 0019: %v", err)
	}

	if err := m.Migrate(19); err != nil {
		t.Fatalf("migrate to 0019: %v", err)
	}
	kept, err := db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource after 0019: %v", err)
	}
	if kept.Kind != "elasticsearch" {
		t.Fatalf("existing kind = %q, want elasticsearch", kept.Kind)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE log_sources SET kind = 'victorialogs', index_pattern = '' WHERE cluster_id = $1`,
		cluster.ID); err != nil {
		t.Fatalf("update to victorialogs after 0019: %v", err)
	}
	updated, err := db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource after update: %v", err)
	}
	if updated.Kind != "victorialogs" || updated.IndexPattern != "" {
		t.Fatalf("updated source = %+v, want kind victorialogs and empty index_pattern", updated)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE log_sources SET kind = 'loki' WHERE cluster_id = $1`, cluster.ID); err == nil {
		t.Fatal("the upgraded constraint accepted an unknown kind")
	}
}
