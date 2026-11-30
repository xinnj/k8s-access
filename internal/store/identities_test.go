package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestCreateIdentityAndLookupUser(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "sso@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	identity, err := db.CreateIdentity(ctx, user.ID, "https://keycloak.example/realms/main", "subject-1")
	if err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}
	if identity.UserID != user.ID {
		t.Fatalf("identity.UserID = %s, want %s", identity.UserID, user.ID)
	}

	found, err := db.GetUserByIdentity(ctx, "https://keycloak.example/realms/main", "subject-1")
	if err != nil {
		t.Fatalf("GetUserByIdentity: %v", err)
	}
	if found.ID != user.ID {
		t.Fatalf("GetUserByIdentity ID = %s, want %s", found.ID, user.ID)
	}

	linked, err := db.GetIdentityForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetIdentityForUser: %v", err)
	}
	if linked.ID != identity.ID {
		t.Fatalf("GetIdentityForUser ID = %s, want %s", linked.ID, identity.ID)
	}
}

func TestIdentityPairIsUnique(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	first, err := db.CreateUser(ctx, store.CreateUserParams{Email: "first@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	second, err := db.CreateUser(ctx, store.CreateUserParams{Email: "second@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	issuer := "https://keycloak.example/realms/main"
	if _, err := db.CreateIdentity(ctx, first.ID, issuer, "same-subject"); err != nil {
		t.Fatalf("first CreateIdentity: %v", err)
	}
	if _, err := db.CreateIdentity(ctx, second.ID, issuer, "same-subject"); err == nil {
		t.Fatal("second identity with the same issuer/subject succeeded")
	}
}

func TestOneIdentityPerUser(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "one@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	issuer := "https://keycloak.example/realms/main"
	if _, err := db.CreateIdentity(ctx, user.ID, issuer, "subject-1"); err != nil {
		t.Fatalf("first CreateIdentity: %v", err)
	}
	if _, err := db.CreateIdentity(ctx, user.ID, issuer, "subject-2"); err == nil {
		t.Fatal("second identity for the same user succeeded")
	}
}

func TestGetUserByIdentityNotFound(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if _, err := db.GetUserByIdentity(ctx, "https://keycloak.example/realms/main", "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetUserByIdentity error = %v, want ErrNotFound", err)
	}
}
