package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

func TestPruneAuditDaysDeletesOnlyExpiredEvents(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()

	expired, err := db.InsertAudit(ctx, store.AuditParams{Action: "expired"})
	if err != nil {
		t.Fatalf("InsertAudit expired: %v", err)
	}
	recent, err := db.InsertAudit(ctx, store.AuditParams{Action: "recent"})
	if err != nil {
		t.Fatalf("InsertAudit recent: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE audit_events SET created_at = now() - interval '31 days' WHERE id = $1`,
		expired.ID); err != nil {
		t.Fatalf("backdate audit event: %v", err)
	}

	deleted, err := pruneAuditDays(ctx, db, 30, time.Now())
	if err != nil {
		t.Fatalf("pruneAuditDays: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}

	events, err := db.ListAudit(ctx, 10)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	foundRecent := false
	for _, event := range events {
		if event.ID == expired.ID {
			t.Fatal("expired event was not deleted")
		}
		if event.ID == recent.ID {
			foundRecent = true
		}
	}
	if !foundRecent {
		t.Fatal("recent event was deleted")
	}
}

func TestRunRetentionPrunesAtStartup(t *testing.T) {
	db := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	expired, err := db.InsertAudit(ctx, store.AuditParams{Action: "expired"})
	if err != nil {
		t.Fatalf("InsertAudit expired: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE audit_events SET created_at = now() - interval '31 days' WHERE id = $1`,
		expired.ID); err != nil {
		t.Fatalf("backdate audit event: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	done := make(chan struct{})
	go func() {
		RunRetention(ctx, db, logger)
		close(done)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		events, err := db.ListAudit(ctx, 10)
		if err != nil {
			t.Fatalf("ListAudit: %v", err)
		}
		removed := true
		recorded := false
		for _, event := range events {
			if event.ID == expired.ID {
				removed = false
			}
			if event.Action == "audit.prune" {
				var detail map[string]any
				if err := json.Unmarshal(event.Detail, &detail); err != nil {
					t.Fatalf("decode prune detail: %v", err)
				}
				if detail["automatic"] == true {
					recorded = true
				}
			}
		}
		if removed && recorded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retention did not run at startup: removed=%v recorded=%v", removed, recorded)
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunRetention did not stop after context cancellation")
	}
}

func TestPruneAuditDaysDisabled(t *testing.T) {
	for _, days := range []int{0, -1} {
		deleted, err := pruneAuditDays(context.Background(), nil, days, time.Now())
		if err != nil {
			t.Fatalf("pruneAuditDays(%d): %v", days, err)
		}
		if deleted != 0 {
			t.Fatalf("pruneAuditDays(%d) deleted %d, want 0", days, deleted)
		}
	}
}

func seedRetentionConversations(t *testing.T, db *store.DB, userID, clusterID uuid.UUID, n int) []uuid.UUID {
	t.Helper()
	ctx := context.Background()
	ids := make([]uuid.UUID, 0, n)
	for i := 0; i < n; i++ {
		conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
			UserID: userID, ClusterID: clusterID, Title: fmt.Sprintf("conversation-%d", i),
		})
		if err != nil {
			t.Fatalf("CreateConversation: %v", err)
		}
		if _, err := db.Pool.Exec(ctx,
			`UPDATE assistant_conversations
			 SET last_activity_at = now() + ($2 || ' hours')::interval
			 WHERE id = $1`, conversation.ID, fmt.Sprintf("%d", i)); err != nil {
			t.Fatalf("set last_activity_at: %v", err)
		}
		ids = append(ids, conversation.ID)
	}
	return ids
}

func TestRunRetentionCyclePrunesBoth(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "cycle@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "cycle", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	seedRetentionConversations(t, db, user.ID, cluster.ID, 3)
	expired, err := db.InsertAudit(ctx, store.AuditParams{Action: "expired"})
	if err != nil {
		t.Fatalf("InsertAudit: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE audit_events SET created_at = now() - interval '31 days' WHERE id = $1`,
		expired.ID); err != nil {
		t.Fatalf("backdate audit: %v", err)
	}
	if _, err := db.UpdateRetentionSettings(ctx, 30, 2); err != nil {
		t.Fatalf("UpdateRetentionSettings: %v", err)
	}

	runRetentionCycle(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil)))

	var conversations int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM assistant_conversations WHERE user_id = $1 AND cluster_id = $2`,
		user.ID, cluster.ID).Scan(&conversations); err != nil {
		t.Fatalf("count conversations: %v", err)
	}
	if conversations != 2 {
		t.Fatalf("conversations = %d, want 2", conversations)
	}
	var auditExists bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM audit_events WHERE id = $1)`, expired.ID).Scan(&auditExists); err != nil {
		t.Fatalf("audit exists: %v", err)
	}
	if auditExists {
		t.Fatal("expired audit event survived")
	}
	events, err := db.ListAudit(ctx, 50)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	actions := map[string]bool{}
	for _, event := range events {
		actions[event.Action] = true
	}
	if !actions["audit.prune"] || !actions["conversation.prune"] {
		t.Fatalf("prune audit events missing: %+v", actions)
	}
}

func TestRunRetentionCycleHonoursDisabledValues(t *testing.T) {
	cases := []struct {
		name      string
		auditDays int
		limit     int
		wantAudit bool // true = the expired event survives
		wantConvs int
	}{
		{name: "audit off", auditDays: 0, limit: 2, wantAudit: true, wantConvs: 2},
		{name: "conversations off", auditDays: 30, limit: 0, wantAudit: false, wantConvs: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.New(t)
			ctx := context.Background()
			user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "cycle-off@example.com"})
			if err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
				Name: "cycle-off", AccessMode: store.AccessModeDirect,
			})
			if err != nil {
				t.Fatalf("CreateCluster: %v", err)
			}
			seedRetentionConversations(t, db, user.ID, cluster.ID, 3)
			expired, err := db.InsertAudit(ctx, store.AuditParams{Action: "expired"})
			if err != nil {
				t.Fatalf("InsertAudit: %v", err)
			}
			if _, err := db.Pool.Exec(ctx,
				`UPDATE audit_events SET created_at = now() - interval '31 days' WHERE id = $1`,
				expired.ID); err != nil {
				t.Fatalf("backdate audit: %v", err)
			}
			if _, err := db.UpdateRetentionSettings(ctx, tc.auditDays, tc.limit); err != nil {
				t.Fatalf("UpdateRetentionSettings: %v", err)
			}

			runRetentionCycle(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil)))

			var conversations int
			if err := db.Pool.QueryRow(ctx,
				`SELECT count(*) FROM assistant_conversations WHERE user_id = $1 AND cluster_id = $2`,
				user.ID, cluster.ID).Scan(&conversations); err != nil {
				t.Fatalf("count conversations: %v", err)
			}
			if conversations != tc.wantConvs {
				t.Fatalf("conversations = %d, want %d", conversations, tc.wantConvs)
			}
			var auditExists bool
			if err := db.Pool.QueryRow(ctx,
				`SELECT EXISTS (SELECT 1 FROM audit_events WHERE id = $1)`, expired.ID).Scan(&auditExists); err != nil {
				t.Fatalf("audit exists: %v", err)
			}
			if auditExists != tc.wantAudit {
				t.Fatalf("expired audit exists = %v, want %v", auditExists, tc.wantAudit)
			}
		})
	}
}

func TestRunRetentionCycleUsesDefaultsWhenTheRowIsMissing(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	if _, err := db.Pool.Exec(ctx, `DELETE FROM retention_settings`); err != nil {
		t.Fatalf("delete settings: %v", err)
	}
	expired, err := db.InsertAudit(ctx, store.AuditParams{Action: "expired"})
	if err != nil {
		t.Fatalf("InsertAudit: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE audit_events SET created_at = now() - interval '31 days' WHERE id = $1`,
		expired.ID); err != nil {
		t.Fatalf("backdate audit: %v", err)
	}

	runRetentionCycle(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil)))

	var exists bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM audit_events WHERE id = $1)`, expired.ID).Scan(&exists); err != nil {
		t.Fatalf("audit exists: %v", err)
	}
	if exists {
		t.Fatal("a missing settings row must fall back to the 30-day default")
	}
}

func TestRunRetentionCycleSkipsWhenSettingsCannotBeRead(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "cycle-broken@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "cycle-broken", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	seedRetentionConversations(t, db, user.ID, cluster.ID, 3)
	expired, err := db.InsertAudit(ctx, store.AuditParams{Action: "expired"})
	if err != nil {
		t.Fatalf("InsertAudit: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE audit_events SET created_at = now() - interval '31 days' WHERE id = $1`,
		expired.ID); err != nil {
		t.Fatalf("backdate audit: %v", err)
	}
	// A read failure other than a missing row means the policy is unknown; deleting
	// with guessed defaults could override an explicit 0.
	if _, err := db.Pool.Exec(ctx, `DROP TABLE retention_settings`); err != nil {
		t.Fatalf("drop settings: %v", err)
	}

	runRetentionCycle(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil)))

	var auditExists bool
	var conversations int
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM audit_events WHERE id = $1)`, expired.ID).Scan(&auditExists); err != nil {
		t.Fatalf("audit exists: %v", err)
	}
	if !auditExists {
		t.Fatal("a settings read error must not delete audit events")
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM assistant_conversations WHERE user_id = $1 AND cluster_id = $2`,
		user.ID, cluster.ID).Scan(&conversations); err != nil {
		t.Fatalf("count conversations: %v", err)
	}
	if conversations != 3 {
		t.Fatalf("conversations = %d, want 3", conversations)
	}
}
