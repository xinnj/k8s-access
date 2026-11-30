package portal

import (
	"context"
	"errors"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

func TestBootstrapCreatesDefaultAdmin(t *testing.T) {
	db := testdb.New(t)
	cfg := testConfig()
	server := New(db, cfg)
	ctx := context.Background()

	if err := server.BootstrapDefaultAdmin(ctx); err != nil {
		t.Fatalf("BootstrapDefaultAdmin: %v", err)
	}

	user, err := db.GetUserByEmail(ctx, cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if !user.Enabled || !user.IsAdmin || !user.MustChangePassword {
		t.Fatalf("admin = %+v, want enabled, admin and must-change", user)
	}
	if user.PasswordHash == nil {
		t.Fatal("admin has no password hash")
	}
	ok, err := server.hasher.Verify(cfg.DefaultAdminPassword, *user.PasswordHash)
	if err != nil || !ok {
		t.Fatalf("default password does not verify: ok=%v err=%v", ok, err)
	}
}

func TestBootstrapIsIdempotent(t *testing.T) {
	db := testdb.New(t)
	cfg := testConfig()
	server := New(db, cfg)
	ctx := context.Background()

	if err := server.BootstrapDefaultAdmin(ctx); err != nil {
		t.Fatalf("first BootstrapDefaultAdmin: %v", err)
	}
	first, err := db.GetUserByEmail(ctx, cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}

	if err := server.BootstrapDefaultAdmin(ctx); err != nil {
		t.Fatalf("second BootstrapDefaultAdmin: %v", err)
	}
	second, err := db.GetUserByEmail(ctx, cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if first.PasswordHash == nil || second.PasswordHash == nil || *first.PasswordHash != *second.PasswordHash {
		t.Fatal("second bootstrap changed the admin password hash")
	}
}

func TestBootstrapDoesNotOverwriteExistingAdmin(t *testing.T) {
	db := testdb.New(t)
	cfg := testConfig()
	server := New(db, cfg)
	ctx := context.Background()

	hash := "existing-hash"
	if _, err := db.CreateUser(ctx, store.CreateUserParams{
		Email:        "existing-admin@example.com",
		PasswordHash: &hash,
		IsAdmin:      true,
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if err := server.BootstrapDefaultAdmin(ctx); err != nil {
		t.Fatalf("BootstrapDefaultAdmin: %v", err)
	}

	existing, err := db.GetUserByEmail(ctx, "existing-admin@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail existing: %v", err)
	}
	if existing.PasswordHash == nil || *existing.PasswordHash != hash {
		t.Fatal("bootstrap overwrote an existing admin password")
	}
	if _, err := db.GetUserByEmail(ctx, cfg.DefaultAdminEmail); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("default admin was created despite an existing admin: %v", err)
	}
}

func TestBootstrapRequiresCredentials(t *testing.T) {
	db := testdb.New(t)
	cfg := testConfig()
	cfg.DefaultAdminPassword = ""
	server := New(db, cfg)

	if err := server.BootstrapDefaultAdmin(context.Background()); err == nil {
		t.Fatal("BootstrapDefaultAdmin succeeded without a default password")
	}
}
