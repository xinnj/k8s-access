package portal

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
)

// manageTestFixture builds a portal server with a cipher plus one admin user and one
// cluster, which is everything the Manage token mint needs.
func manageTestFixture(t *testing.T) (*apiTestServer, context.Context, uuid.UUID, uuid.UUID) {
	t.Helper()
	ts := newAPITestServer(t, nil)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "manage-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	return ts, ctx, admin.ID, cluster.ID
}

func kubeconfigRowExists(t *testing.T, db *store.DB, tokenHash string) bool {
	t.Helper()
	var exists bool
	if err := db.Pool.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM kubeconfigs WHERE token_hash = $1)`, tokenHash).Scan(&exists); err != nil {
		t.Fatalf("check kubeconfig row: %v", err)
	}
	return exists
}

func createExpiredKubeconfig(t *testing.T, ts *apiTestServer, ctx context.Context, userID, clusterID uuid.UUID, source, token string, expiredAt time.Time) *store.Kubeconfig {
	t.Helper()
	dummy, err := ts.cipher.Encrypt([]byte(uuid.NewString()))
	if err != nil {
		t.Fatalf("encrypt dummy: %v", err)
	}
	row, err := ts.db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID:    userID,
		ClusterID: clusterID,
		TokenHash: auth.HashToken(token),
		TokenEnc:  dummy,
		Source:    source,
		ExpiresAt: &expiredAt,
	})
	if err != nil {
		t.Fatalf("create expired %s kubeconfig: %v", source, err)
	}
	return row
}

func TestManageTokenIsCachedAndStoredAsManage(t *testing.T) {
	ts, ctx, userID, clusterID := manageTestFixture(t)
	base := time.Now().UTC().Truncate(time.Microsecond)
	ts.server.now = func() time.Time { return base }

	first, err := ts.server.manageToken(ctx, userID, clusterID)
	if err != nil || first == "" {
		t.Fatalf("manageToken first = %q, %v", first, err)
	}
	second, err := ts.server.manageToken(ctx, userID, clusterID)
	if err != nil {
		t.Fatalf("manageToken second: %v", err)
	}
	if second != first {
		t.Fatal("second manageToken did not reuse the cached plaintext")
	}

	var count int
	if err := ts.db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM kubeconfigs
		WHERE source = 'manage' AND user_id = $1 AND cluster_id = $2`,
		userID, clusterID).Scan(&count); err != nil {
		t.Fatalf("count manage rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("manage rows = %d, want 1", count)
	}

	var (
		source    string
		tokenHash string
		tokenEnc  string
		label     string
		expiresAt time.Time
	)
	if err := ts.db.Pool.QueryRow(ctx, `
		SELECT source, token_hash, token_enc, label, expires_at
		FROM kubeconfigs
		WHERE source = 'manage' AND user_id = $1 AND cluster_id = $2`,
		userID, clusterID).Scan(&source, &tokenHash, &tokenEnc, &label, &expiresAt); err != nil {
		t.Fatalf("select manage row: %v", err)
	}
	if source != store.SourceManage {
		t.Fatalf("source = %q, want %q", source, store.SourceManage)
	}
	if tokenHash != auth.HashToken(first) {
		t.Fatal("token_hash is not the SHA-256 hash of the minted plaintext")
	}
	if want := base.Add(manageTokenTTL); !expiresAt.Equal(want) {
		t.Fatalf("expires_at = %s, want %s", expiresAt, want)
	}

	// The plaintext may live only in portal memory: the row stores a hash and a dummy
	// encrypted UUID, never the token itself.
	if tokenHash == first || strings.Contains(tokenHash, first) {
		t.Fatal("token_hash carries the plaintext token")
	}
	if tokenEnc == first || strings.Contains(tokenEnc, first) {
		t.Fatal("token_enc carries the plaintext token")
	}
	if label == first || strings.Contains(label, first) {
		t.Fatal("label carries the plaintext token")
	}
	dummy, err := ts.cipher.Decrypt(tokenEnc)
	if err != nil {
		t.Fatalf("decrypt token_enc: %v", err)
	}
	if string(dummy) == first || strings.Contains(string(dummy), first) {
		t.Fatal("token_enc decrypts to the plaintext token")
	}
	if _, err := uuid.Parse(string(dummy)); err != nil {
		t.Fatalf("token_enc dummy = %q, want an encrypted random UUID: %v", dummy, err)
	}

	stored, err := ts.db.GetKubeconfigByHash(ctx, auth.HashToken(first))
	if err != nil {
		t.Fatalf("GetKubeconfigByHash: %v", err)
	}
	if stored.Source != store.SourceManage || stored.ClusterID != clusterID {
		t.Fatalf("stored = %+v, want a manage row for the cluster", stored)
	}
	listed, err := ts.db.ListKubeconfigsForUser(ctx, userID)
	if err != nil {
		t.Fatalf("ListKubeconfigsForUser: %v", err)
	}
	if len(listed) != 0 {
		t.Fatalf("manage token leaked into the user kubeconfig list: %+v", listed)
	}
}

func TestManageTokenRefreshesNearExpiry(t *testing.T) {
	ts, ctx, userID, clusterID := manageTestFixture(t)
	base := time.Now().UTC().Truncate(time.Microsecond)
	now := base
	ts.server.now = func() time.Time { return now }

	first, err := ts.server.manageToken(ctx, userID, clusterID)
	if err != nil || first == "" {
		t.Fatalf("manageToken first = %q, %v", first, err)
	}

	// One minute of life left is inside the two-minute floor, so the cached token must
	// not be reused.
	now = base.Add(manageTokenTTL - time.Minute)
	second, err := ts.server.manageToken(ctx, userID, clusterID)
	if err != nil {
		t.Fatalf("manageToken second: %v", err)
	}
	if second == first {
		t.Fatal("manageToken reused a cached token with less than two minutes left")
	}
	third, err := ts.server.manageToken(ctx, userID, clusterID)
	if err != nil {
		t.Fatalf("manageToken third: %v", err)
	}
	if third != second {
		t.Fatal("the refreshed token was not cached")
	}

	// The first row has not expired yet, so both rows remain until their own expiry.
	var count int
	if err := ts.db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM kubeconfigs
		WHERE source = 'manage' AND user_id = $1 AND cluster_id = $2`,
		userID, clusterID).Scan(&count); err != nil {
		t.Fatalf("count manage rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("manage rows = %d, want 2", count)
	}
}

func TestManageTokenDropsExpiredRows(t *testing.T) {
	ts, ctx, userID, clusterID := manageTestFixture(t)
	base := time.Now().UTC().Truncate(time.Microsecond)
	ts.server.now = func() time.Time { return base }
	expiredAt := base.Add(-time.Minute)

	staleManage := createExpiredKubeconfig(t, ts, ctx, userID, clusterID, store.SourceManage, "stale-manage-token", expiredAt)
	staleAssistant := createExpiredKubeconfig(t, ts, ctx, userID, clusterID, store.SourceAssistant, "stale-assistant-token", expiredAt)

	if _, err := ts.server.manageToken(ctx, userID, clusterID); err != nil {
		t.Fatalf("manageToken: %v", err)
	}
	if kubeconfigRowExists(t, ts.db, staleManage.TokenHash) {
		t.Fatal("expired manage row survived a manage mint")
	}
	if !kubeconfigRowExists(t, ts.db, staleAssistant.TokenHash) {
		t.Fatal("a manage mint swept an assistant row")
	}

	// The cleanup is per source in both directions: an assistant mint must not sweep an
	// expired manage row either.
	expiredManage := createExpiredKubeconfig(t, ts, ctx, userID, clusterID, store.SourceManage, "expired-manage-token", expiredAt)
	if _, err := ts.server.mintChatToken(ctx, userID, clusterID); err != nil {
		t.Fatalf("mintChatToken: %v", err)
	}
	if !kubeconfigRowExists(t, ts.db, expiredManage.TokenHash) {
		t.Fatal("an assistant mint swept a manage row")
	}
}
