package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestCreateAndGetSession(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "session@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)

	session, err := db.CreateSession(ctx, user.ID, "session-hash-1", "oidc", expires, true)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if session.UserID != user.ID || session.TokenHash != "session-hash-1" || session.AuthMethod != "oidc" {
		t.Fatalf("session = %+v", session)
	}
	if !session.IsAdmin {
		t.Fatal("session IsAdmin = false, want true")
	}
	if !session.ExpiresAt.Equal(expires) {
		t.Fatalf("ExpiresAt = %v, want %v", session.ExpiresAt, expires)
	}

	found, err := db.GetSessionByHash(ctx, "session-hash-1")
	if err != nil {
		t.Fatalf("GetSessionByHash: %v", err)
	}
	if found.ID != session.ID {
		t.Fatalf("GetSessionByHash ID = %s, want %s", found.ID, session.ID)
	}

	if err := db.DeleteSession(ctx, session.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := db.GetSessionByHash(ctx, "session-hash-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetSessionByHash after delete = %v, want ErrNotFound", err)
	}
}

func TestSessionHashIsUnique(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "session-unique@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	expires := time.Now().UTC().Add(time.Hour)
	if _, err := db.CreateSession(ctx, user.ID, "same-session-hash", "local", expires, false); err != nil {
		t.Fatalf("first CreateSession: %v", err)
	}
	if _, err := db.CreateSession(ctx, user.ID, "same-session-hash", "local", expires, false); err == nil {
		t.Fatal("second CreateSession with the same hash succeeded")
	}
}

func TestDeleteSessionsForUser(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "sessions@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	for _, hash := range []string{"one", "two"} {
		if _, err := db.CreateSession(ctx, user.ID, hash, "local", time.Now().UTC().Add(time.Hour), false); err != nil {
			t.Fatalf("CreateSession(%s): %v", hash, err)
		}
	}

	if err := db.DeleteSessionsForUser(ctx, user.ID); err != nil {
		t.Fatalf("DeleteSessionsForUser: %v", err)
	}
	for _, hash := range []string{"one", "two"} {
		if _, err := db.GetSessionByHash(ctx, hash); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("GetSessionByHash(%s) = %v, want ErrNotFound", hash, err)
		}
	}
}
