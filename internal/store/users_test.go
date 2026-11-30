package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestCreateAndGetUser(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{
		Email:       "Alice@Example.com",
		DisplayName: "Alice",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user.ID.String() == "00000000-0000-0000-0000-000000000000" {
		t.Fatal("CreateUser returned a zero ID")
	}
	if user.Email != "alice@example.com" {
		t.Fatalf("email = %q, want lower-case alice@example.com", user.Email)
	}
	if !user.Enabled {
		t.Fatal("new user is disabled")
	}
	if user.IsAdmin {
		t.Fatal("new user is an admin")
	}
	if user.MustChangePassword {
		t.Fatal("new user must change password by default")
	}
	if user.CreatedAt.IsZero() || user.UpdatedAt.IsZero() {
		t.Fatal("timestamps were not set")
	}

	byID, err := db.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if byID.Email != user.Email {
		t.Fatalf("GetUserByID email = %q, want %q", byID.Email, user.Email)
	}

	byEmail, err := db.GetUserByEmail(ctx, "ALICE@example.COM")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if byEmail.ID != user.ID {
		t.Fatalf("GetUserByEmail ID = %s, want %s", byEmail.ID, user.ID)
	}
}

func TestCreateUserWithMustChangePassword(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{
		Email:              "temp@example.com",
		PasswordHash:       strptr("temporary-hash"),
		MustChangePassword: true,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if !user.MustChangePassword {
		t.Fatal("MustChangePassword = false, want true")
	}

	found, err := db.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if !found.MustChangePassword {
		t.Fatal("stored MustChangePassword = false, want true")
	}
}

func TestCreateUserRejectsDuplicateEmailCaseInsensitive(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if _, err := db.CreateUser(ctx, store.CreateUserParams{Email: "a@example.com"}); err != nil {
		t.Fatalf("first CreateUser: %v", err)
	}
	if _, err := db.CreateUser(ctx, store.CreateUserParams{Email: "A@Example.com"}); err == nil {
		t.Fatal("second CreateUser with the same email succeeded")
	}
}

func TestGetUserNotFound(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if _, err := db.GetUserByEmail(ctx, "missing@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetUserByEmail error = %v, want ErrNotFound", err)
	}
}

func TestUserUpdates(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{
		Email:       "update@example.com",
		DisplayName: "Before",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	idpName := "Before (Keycloak)"
	if err := db.UpdateUserProfile(ctx, user.ID, "After", &idpName); err != nil {
		t.Fatalf("UpdateUserProfile: %v", err)
	}
	hash := "argon2id-hash"
	if err := db.SetUserPasswordHash(ctx, user.ID, &hash, true); err != nil {
		t.Fatalf("SetUserPasswordHash: %v", err)
	}
	if err := db.SetUserEnabled(ctx, user.ID, false); err != nil {
		t.Fatalf("SetUserEnabled: %v", err)
	}
	if err := db.SetUserAdmin(ctx, user.ID, true); err != nil {
		t.Fatalf("SetUserAdmin: %v", err)
	}
	login := time.Now().UTC().Truncate(time.Microsecond)
	if err := db.RecordLogin(ctx, user.ID, login); err != nil {
		t.Fatalf("RecordLogin: %v", err)
	}

	updated, err := db.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if updated.DisplayName != "After" {
		t.Fatalf("DisplayName = %q, want After", updated.DisplayName)
	}
	if updated.IDPName == nil || *updated.IDPName != idpName {
		t.Fatalf("IDPName = %v, want %q", updated.IDPName, idpName)
	}
	if updated.PasswordHash == nil || *updated.PasswordHash != hash {
		t.Fatalf("PasswordHash = %v, want %q", updated.PasswordHash, hash)
	}
	if !updated.MustChangePassword {
		t.Fatal("MustChangePassword = false, want true")
	}
	if err := db.SetUserPasswordHash(ctx, user.ID, &hash, false); err != nil {
		t.Fatalf("clear MustChangePassword: %v", err)
	}
	cleared, err := db.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetUserByID after clearing: %v", err)
	}
	if cleared.MustChangePassword {
		t.Fatal("MustChangePassword = true after clearing")
	}
	if updated.Enabled {
		t.Fatal("user is still enabled")
	}
	if !updated.IsAdmin {
		t.Fatal("user is not an admin")
	}
	if updated.LastLoginAt == nil || !updated.LastLoginAt.Equal(login) {
		t.Fatalf("LastLoginAt = %v, want %v", updated.LastLoginAt, login)
	}
}

func TestListUsersIsSorted(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	for _, email := range []string{"c@example.com", "a@example.com", "b@example.com"} {
		if _, err := db.CreateUser(ctx, store.CreateUserParams{Email: email}); err != nil {
			t.Fatalf("CreateUser(%s): %v", email, err)
		}
	}

	users, err := db.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 3 {
		t.Fatalf("ListUsers returned %d users, want 3", len(users))
	}
	for i, want := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		if users[i].Email != want {
			t.Fatalf("users[%d].Email = %q, want %q", i, users[i].Email, want)
		}
	}
}

func TestListUsersReportsSSOLinked(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	linked, err := db.CreateUser(ctx, store.CreateUserParams{Email: "linked@example.com"})
	if err != nil {
		t.Fatalf("CreateUser linked: %v", err)
	}
	if _, err := db.CreateUser(ctx, store.CreateUserParams{Email: "local@example.com"}); err != nil {
		t.Fatalf("CreateUser local: %v", err)
	}
	if _, err := db.CreateIdentity(ctx, linked.ID, "https://idp.example", "sub-1"); err != nil {
		t.Fatalf("CreateIdentity: %v", err)
	}

	users, err := db.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	flags := make(map[string]bool, len(users))
	for _, user := range users {
		flags[user.Email] = user.SSOLinked
	}
	if !flags["linked@example.com"] {
		t.Fatal("linked user was not reported as SSO linked")
	}
	if flags["local@example.com"] {
		t.Fatal("local user was reported as SSO linked")
	}

	got, err := db.GetUserByID(ctx, linked.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if !got.SSOLinked {
		t.Fatal("GetUserByID did not report the SSO link")
	}
}
