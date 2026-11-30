package portal

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

func TestPruneAuditOnceDeletesOnlyExpiredEvents(t *testing.T) {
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

	deleted, err := pruneAuditOnce(ctx, db, 30*24*time.Hour, time.Now())
	if err != nil {
		t.Fatalf("pruneAuditOnce: %v", err)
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

func TestRunAuditRetentionPrunesAtStartup(t *testing.T) {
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
		RunAuditRetention(ctx, db, 30*24*time.Hour, logger)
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
		t.Fatal("RunAuditRetention did not stop after context cancellation")
	}
}

func TestPruneAuditOnceDisabled(t *testing.T) {
	for _, retention := range []time.Duration{0, -24 * time.Hour} {
		deleted, err := pruneAuditOnce(context.Background(), nil, retention, time.Now())
		if err != nil {
			t.Fatalf("pruneAuditOnce(%v): %v", retention, err)
		}
		if deleted != 0 {
			t.Fatalf("pruneAuditOnce(%v) deleted %d, want 0", retention, deleted)
		}
	}
}
