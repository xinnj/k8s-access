package store_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestRoleGrantsSeparatePortalAndGateway(t *testing.T) {
	db, dsn := testDBWithDSN(t)
	ctx := context.Background()

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse test DSN: %v", err)
	}
	schema := u.Query().Get("search_path")
	if schema == "" {
		t.Fatal("test DSN has no search_path")
	}

	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("generate role suffix: %v", err)
	}
	portalRole := "k8s_access_test_portal_" + hex.EncodeToString(suffix)
	gatewayRole := "k8s_access_test_gateway_" + hex.EncodeToString(suffix)
	portal := pgx.Identifier{portalRole}.Sanitize()
	gateway := pgx.Identifier{gatewayRole}.Sanitize()

	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	for _, role := range []string{portal, gateway} {
		if _, err := admin.Exec(ctx, "CREATE ROLE "+role+" NOLOGIN"); err != nil {
			t.Fatalf("create role %s: %v", role, err)
		}
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP OWNED BY "+portal+", "+gateway)
		_, _ = admin.Exec(context.Background(), "DROP ROLE IF EXISTS "+portal)
		_, _ = admin.Exec(context.Background(), "DROP ROLE IF EXISTS "+gateway)
		_ = admin.Close(context.Background())
	})

	if err := db.GrantRoles(ctx, schema, store.RoleNames{
		Portal:  portalRole,
		Gateway: gatewayRole,
	}); err != nil {
		t.Fatalf("GrantRoles: %v", err)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect permission checker: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, "SET ROLE "+gateway); err != nil {
		t.Fatalf("set gateway role: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT count(*) FROM provisioner_creds`); err == nil {
		t.Fatal("gateway can read provisioner_creds")
	}
	if _, err := conn.Exec(ctx, `SELECT count(*) FROM impersonator_creds`); err != nil {
		t.Fatalf("gateway cannot read impersonator_creds: %v", err)
	}
	if _, err := conn.Exec(ctx, `UPDATE kubeconfigs SET last_used_at = now() WHERE false`); err != nil {
		t.Fatalf("gateway cannot update kubeconfigs.last_used_at: %v", err)
	}
	// Must match the exact column set GetKubeconfigByHash selects; a new column there
	// needs a matching grant here, so keep this list in sync rather than using a subset.
	if _, err := conn.Exec(ctx, `SELECT id, user_id, cluster_id, token_hash, label, source, `+
		`created_at, expires_at, last_used_at FROM kubeconfigs`); err != nil {
		t.Fatalf("gateway cannot read kubeconfig auth columns: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT token_enc FROM kubeconfigs`); err == nil {
		t.Fatal("gateway can read kubeconfig token ciphertext")
	}
	if _, err := conn.Exec(ctx, `UPDATE users SET display_name = 'x' WHERE false`); err == nil {
		t.Fatal("gateway can update users")
	}
	if _, err := conn.Exec(ctx, `RESET ROLE`); err != nil {
		t.Fatalf("reset role: %v", err)
	}

	if _, err := conn.Exec(ctx, "SET ROLE "+portal); err != nil {
		t.Fatalf("set portal role: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT count(*) FROM provisioner_creds`); err != nil {
		t.Fatalf("portal cannot read provisioner_creds: %v", err)
	}
	if _, err := conn.Exec(ctx, `RESET ROLE`); err != nil {
		t.Fatalf("reset role: %v", err)
	}
}
