package store_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestUserNotificationsIgnoreStatusOnlyUpdates(t *testing.T) {
	db, dsn := testDBWithDSN(t)
	ctx := context.Background()
	listener := listen(t, ctx, dsn)

	userID := uuid.New()
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO users (id, email, display_name)
		VALUES ($1, 'user@example.com', 'User')`, userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	assertNotification(t, listener, "users:"+userID.String())

	_, err = db.Pool.Exec(ctx, `
		UPDATE users SET last_login_at = now(), updated_at = now() WHERE id = $1`, userID)
	if err != nil {
		t.Fatalf("update status-only columns: %v", err)
	}
	assertNoNotification(t, listener)

	_, err = db.Pool.Exec(ctx, `UPDATE users SET enabled = false WHERE id = $1`, userID)
	if err != nil {
		t.Fatalf("disable user: %v", err)
	}
	assertNotification(t, listener, "users:"+userID.String())
}

func TestKubeconfigNotificationsIgnoreLastUsed(t *testing.T) {
	db, dsn := testDBWithDSN(t)
	ctx := context.Background()
	listener := listen(t, ctx, dsn)

	userID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO users (id, email) VALUES ($1, 'kubeconfig@example.com')`, userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	assertNotification(t, listener, "users:"+userID.String())

	clusterID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO clusters (id, name, access_mode)
		VALUES ($1, 'notification-cluster', 'direct')`, clusterID); err != nil {
		t.Fatalf("insert cluster: %v", err)
	}
	assertNotification(t, listener, "clusters:"+clusterID.String())

	configID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO kubeconfigs (id, user_id, cluster_id, token_hash, token_enc)
		VALUES ($1, $2, $3, 'hash-one', 'encrypted')`, configID, userID, clusterID); err != nil {
		t.Fatalf("insert kubeconfig: %v", err)
	}
	assertNotification(t, listener, "kubeconfigs:"+configID.String())

	if _, err := db.Pool.Exec(ctx, `
		UPDATE kubeconfigs SET last_used_at = now() WHERE id = $1`, configID); err != nil {
		t.Fatalf("update last_used: %v", err)
	}
	assertNoNotification(t, listener)

	if _, err := db.Pool.Exec(ctx, `
		UPDATE kubeconfigs SET expires_at = now() + interval '1 hour' WHERE id = $1`, configID); err != nil {
		t.Fatalf("update expires_at: %v", err)
	}
	assertNotification(t, listener, "kubeconfigs:"+configID.String())
}

func TestGroupMembershipNotificationCarriesBothIDs(t *testing.T) {
	db, dsn := testDBWithDSN(t)
	ctx := context.Background()
	listener := listen(t, ctx, dsn)

	userID := uuid.New()
	groupID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO users (id, email) VALUES ($1, 'member@example.com')`, userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	assertNotification(t, listener, "users:"+userID.String())

	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO groups (id, name) VALUES ($1, 'payment-team')`, groupID); err != nil {
		t.Fatalf("insert group: %v", err)
	}
	assertNotification(t, listener, "groups:"+groupID.String())

	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO group_members (id, group_id, user_id) VALUES ($1, $2, $3)`,
		uuid.New(), groupID, userID); err != nil {
		t.Fatalf("insert membership: %v", err)
	}
	assertNotification(t, listener, "group_members:"+userID.String()+":"+groupID.String())

	if err := db.RemoveGroupMember(ctx, groupID, userID); err != nil {
		t.Fatalf("RemoveGroupMember: %v", err)
	}
	assertNotification(t, listener, "group_members:"+userID.String()+":"+groupID.String())
}

func TestPolicyAndClusterNotifications(t *testing.T) {
	db, dsn := testDBWithDSN(t)
	ctx := context.Background()
	listener := listen(t, ctx, dsn)

	groupID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO groups (id, name) VALUES ($1, 'platform-team')`, groupID); err != nil {
		t.Fatalf("insert group: %v", err)
	}
	assertNotification(t, listener, "groups:"+groupID.String())

	clusterID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO clusters (id, name, access_mode, direct_url)
		VALUES ($1, 'alpha', 'direct', 'https://alpha.example')`, clusterID); err != nil {
		t.Fatalf("insert cluster: %v", err)
	}
	assertNotification(t, listener, "clusters:"+clusterID.String())

	policyID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO policies (id, group_id, cluster_id, profile, namespaces)
		VALUES ($1, $2, $3, 'read', '["payment"]'::jsonb)`, policyID, groupID, clusterID); err != nil {
		t.Fatalf("insert policy: %v", err)
	}
	assertNotification(t, listener, "policies:"+policyID.String())

	if _, err := db.Pool.Exec(ctx, `
		UPDATE clusters SET validation_state = 'Ready' WHERE id = $1`, clusterID); err != nil {
		t.Fatalf("update validation state: %v", err)
	}
	assertNotification(t, listener, "clusters:"+clusterID.String())

	if _, err := db.Pool.Exec(ctx, `
		UPDATE clusters SET disabled = true WHERE id = $1`, clusterID); err != nil {
		t.Fatalf("disable cluster: %v", err)
	}
	assertNotification(t, listener, "clusters:"+clusterID.String())

	if err := db.DeletePolicy(ctx, policyID); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
	assertNotification(t, listener, "policies:"+policyID.String())

	if err := db.DeleteCluster(ctx, clusterID); err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}
	assertNotification(t, listener, "clusters:"+clusterID.String())
}

type testListener struct {
	conn   *pgx.Conn
	schema string
}

func listen(t *testing.T, ctx context.Context, dsn string) *testListener {
	t.Helper()
	listener, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect listener: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close(context.Background()) })
	if _, err := listener.Exec(ctx, "LISTEN k8s_access_changes"); err != nil {
		t.Fatalf("listen: %v", err)
	}
	return &testListener{conn: listener, schema: schemaFromDSN(t, dsn)}
}

func assertNotification(t *testing.T, listener *testListener, want string) {
	t.Helper()
	want = listener.schema + ":" + want
	deadline := time.Now().Add(2 * time.Second)
	for {
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		notification, err := listener.conn.WaitForNotification(ctx)
		cancel()
		if err != nil {
			t.Fatalf("wait for notification %q: %v", want, err)
		}
		if notification.Payload == want {
			return
		}
		if strings.HasPrefix(notification.Payload, listener.schema+":") {
			t.Fatalf("unexpected same-schema notification %q, want %q", notification.Payload, want)
		}
		// Ignore notifications from another schema sharing the database.
	}
}

func assertNoNotification(t *testing.T, listener *testListener) {
	t.Helper()
	deadline := time.Now().Add(300 * time.Millisecond)
	for {
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		notification, err := listener.conn.WaitForNotification(ctx)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return
			}
			t.Fatalf("wait for notification: %v", err)
		}
		if strings.HasPrefix(notification.Payload, listener.schema+":") {
			t.Fatalf("unexpected notification: %s", notification.Payload)
		}
	}
}

func schemaFromDSN(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse test DSN: %v", err)
	}
	schema := u.Query().Get("search_path")
	if schema == "" {
		t.Fatal("test DSN has no search_path")
	}
	return schema
}
