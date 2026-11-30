package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestInsertAndListAudit(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	actor, err := db.CreateUser(ctx, store.CreateUserParams{Email: "audit@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	ip := "192.0.2.10"

	event, err := db.InsertAudit(ctx, store.AuditParams{
		ActorUserID: &actor.ID,
		Action:      "policy.create",
		TargetType:  "policy",
		TargetID:    "policy-1",
		Detail:      map[string]any{"namespace": "payment"},
		IP:          &ip,
	})
	if err != nil {
		t.Fatalf("InsertAudit: %v", err)
	}
	if event.Action != "policy.create" || event.TargetID != "policy-1" {
		t.Fatalf("event = %+v", event)
	}
	if event.ActorUserID == nil || *event.ActorUserID != actor.ID {
		t.Fatalf("ActorUserID = %v, want %s", event.ActorUserID, actor.ID)
	}
	if event.IP == nil || *event.IP != ip {
		t.Fatalf("IP = %v, want %s", event.IP, ip)
	}
	var detail map[string]any
	if err := json.Unmarshal(event.Detail, &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail["namespace"] != "payment" {
		t.Fatalf("detail = %v", detail)
	}

	second, err := db.InsertAudit(ctx, store.AuditParams{
		Action: "user.disable",
	})
	if err != nil {
		t.Fatalf("second InsertAudit: %v", err)
	}

	events, err := db.ListAudit(ctx, 10)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("ListAudit returned %d events, want 2", len(events))
	}
	if events[0].ID != second.ID || events[1].ID != event.ID {
		t.Fatalf("events are not newest first: %+v", events)
	}

	limited, err := db.ListAudit(ctx, 1)
	if err != nil {
		t.Fatalf("ListAudit limit: %v", err)
	}
	if len(limited) != 1 || limited[0].ID != second.ID {
		t.Fatalf("limited events = %+v", limited)
	}
}

func TestDeleteAuditBefore(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	old, err := db.InsertAudit(ctx, store.AuditParams{Action: "old"})
	if err != nil {
		t.Fatalf("InsertAudit old: %v", err)
	}
	fresh, err := db.InsertAudit(ctx, store.AuditParams{Action: "fresh"})
	if err != nil {
		t.Fatalf("InsertAudit fresh: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `UPDATE audit_events SET created_at = now() - interval '2 hours' WHERE id = $1`, old.ID); err != nil {
		t.Fatalf("age old event: %v", err)
	}

	deleted, err := db.DeleteAuditBefore(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("DeleteAuditBefore: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	events, err := db.ListAudit(ctx, 10)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(events) != 1 || events[0].ID != fresh.ID {
		t.Fatalf("events = %+v, want only fresh", events)
	}
}
