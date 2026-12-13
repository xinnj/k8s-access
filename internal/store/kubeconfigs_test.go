package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestKubeconfigLifecycle(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "kubeconfig-owner@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "kubeconfig-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	expires := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Microsecond)

	config, err := db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID:    user.ID,
		ClusterID: cluster.ID,
		TokenHash: "kubeconfig-hash-1",
		TokenEnc:  "encrypted-token-1",
		Label:     "laptop",
		ExpiresAt: &expires,
	})
	if err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}
	if config.UserID != user.ID || config.ClusterID != cluster.ID || config.TokenHash != "kubeconfig-hash-1" || config.Label != "laptop" {
		t.Fatalf("kubeconfig = %+v", config)
	}
	if config.ExpiresAt == nil || !config.ExpiresAt.Equal(expires) {
		t.Fatalf("ExpiresAt = %v, want %v", config.ExpiresAt, expires)
	}

	byHash, err := db.GetKubeconfigByHash(ctx, "kubeconfig-hash-1")
	if err != nil {
		t.Fatalf("GetKubeconfigByHash: %v", err)
	}
	if byHash.ID != config.ID || byHash.ClusterID != cluster.ID {
		t.Fatalf("by hash = %+v", byHash)
	}
	if byHash.TokenEnc != "" {
		t.Fatalf("GetKubeconfigByHash returned token ciphertext")
	}

	byUser, err := db.GetKubeconfigForUser(ctx, config.ID, user.ID)
	if err != nil {
		t.Fatalf("GetKubeconfigForUser: %v", err)
	}
	if byUser.TokenEnc != "encrypted-token-1" || byUser.ClusterName != cluster.Name {
		t.Fatalf("by user = %+v", byUser)
	}
	if _, err := db.GetKubeconfigForUser(ctx, config.ID, user.ID); err != nil {
		t.Fatalf("GetKubeconfigForUser owner: %v", err)
	}
	other, err := db.CreateUser(ctx, store.CreateUserParams{Email: "other-owner@example.com"})
	if err != nil {
		t.Fatalf("CreateUser other: %v", err)
	}
	if _, err := db.GetKubeconfigForUser(ctx, config.ID, other.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetKubeconfigForUser other = %v, want ErrNotFound", err)
	}

	list, err := db.ListKubeconfigsForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListKubeconfigsForUser: %v", err)
	}
	if len(list) != 1 || list[0].ID != config.ID || list[0].ClusterName != cluster.Name {
		t.Fatalf("list = %+v", list)
	}
	if list[0].TokenEnc != "" {
		t.Fatal("ListKubeconfigsForUser returned token ciphertext")
	}

	used := time.Now().UTC().Truncate(time.Microsecond)
	if err := db.TouchKubeconfig(ctx, config.ID, used); err != nil {
		t.Fatalf("TouchKubeconfig: %v", err)
	}
	byHash, err = db.GetKubeconfigByHash(ctx, "kubeconfig-hash-1")
	if err != nil {
		t.Fatalf("GetKubeconfigByHash after touch: %v", err)
	}
	if byHash.LastUsedAt == nil || !byHash.LastUsedAt.Equal(used) {
		t.Fatalf("LastUsedAt = %v, want %v", byHash.LastUsedAt, used)
	}

	if err := db.DeleteKubeconfigForUser(ctx, config.ID, user.ID); err != nil {
		t.Fatalf("DeleteKubeconfigForUser: %v", err)
	}
	if _, err := db.GetKubeconfigByHash(ctx, "kubeconfig-hash-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetKubeconfigByHash after delete = %v, want ErrNotFound", err)
	}
}

func TestKubeconfigHashIsUnique(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "unique-kubeconfig@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "unique-kubeconfig-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	params := store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: cluster.ID,
		TokenHash: "same-kubeconfig-hash", TokenEnc: "encrypted", Label: "laptop",
	}
	if _, err := db.CreateKubeconfig(ctx, params); err != nil {
		t.Fatalf("first CreateKubeconfig: %v", err)
	}
	if _, err := db.CreateKubeconfig(ctx, params); err == nil {
		t.Fatal("second CreateKubeconfig with the same hash succeeded")
	}
}

func TestUserClusterAccessAndGrants(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "grant-user@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "grant-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	has, err := db.UserHasClusterAccess(ctx, user.ID, cluster.ID)
	if err != nil {
		t.Fatalf("UserHasClusterAccess: %v", err)
	}
	if has {
		t.Fatal("user has access without a grant")
	}

	group, err := db.CreateGroup(ctx, "grant-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.ProfileWrite,
		Namespaces: []string{"payment", "checkout"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}

	has, err = db.UserHasClusterAccess(ctx, user.ID, cluster.ID)
	if err != nil {
		t.Fatalf("UserHasClusterAccess: %v", err)
	}
	if !has {
		t.Fatal("user has no access after the grant")
	}
	grants, err := db.ListUserClusterGrants(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListUserClusterGrants: %v", err)
	}
	if len(grants) != 1 || grants[0].ClusterName != cluster.Name || grants[0].GroupName != group.Name ||
		grants[0].Profile != store.ProfileWrite || len(grants[0].Namespaces) != 2 {
		t.Fatalf("grants = %+v", grants)
	}
}

func TestKubeconfigSourceFiltersAssistantTokens(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "assistant-hidden@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "assistant-source", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	_, err = db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: cluster.ID, TokenHash: "user-token-hash",
		TokenEnc: "v1:dummy", Label: "laptop", Source: "user",
	})
	if err != nil {
		t.Fatalf("create user kubeconfig: %v", err)
	}
	if _, err := db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: cluster.ID, TokenHash: "assistant-token-hash",
		TokenEnc: "v1:dummy", Label: "", Source: "assistant",
	}); err != nil {
		t.Fatalf("create assistant kubeconfig: %v", err)
	}

	list, err := db.ListKubeconfigsForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].Label != "laptop" {
		t.Fatalf("listed kubeconfigs = %+v, want only the user row", list)
	}
	byHash, err := db.GetKubeconfigByHash(ctx, "assistant-token-hash")
	if err != nil || byHash.ClusterID != cluster.ID {
		t.Fatalf("assistant token must resolve for the gateway: %+v, %v", byHash, err)
	}
}

func TestManageSourceIsInternal(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "manage-source@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "manage-source", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	managed, err := db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: cluster.ID, TokenHash: "manage-token-hash",
		TokenEnc: "v1:dummy", Source: store.SourceManage,
	})
	if err != nil {
		t.Fatalf("create manage kubeconfig: %v", err)
	}
	if managed.Source != store.SourceManage {
		t.Fatalf("created source = %q, want %q", managed.Source, store.SourceManage)
	}

	list, err := db.ListKubeconfigsForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("listed kubeconfigs = %+v, want none for a manage-only user", list)
	}

	byHash, err := db.GetKubeconfigByHash(ctx, "manage-token-hash")
	if err != nil {
		t.Fatalf("manage token must resolve for the gateway: %v", err)
	}
	if byHash.ClusterID != cluster.ID || byHash.Source != store.SourceManage {
		t.Fatalf("by hash = %+v, want cluster %s and source %q", byHash, cluster.ID, store.SourceManage)
	}
	if byHash.TokenEnc != "" {
		t.Fatal("GetKubeconfigByHash returned token ciphertext")
	}
}

func createStoreTestUser(t *testing.T, db *store.DB, email string) *store.User {
	t.Helper()
	user, err := db.CreateUser(context.Background(), store.CreateUserParams{
		Email: email, DisplayName: "Test User",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return user
}

func createStoreTestCluster(t *testing.T, db *store.DB, name string) *store.Cluster {
	t.Helper()
	cluster, err := db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name: name, AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	return cluster
}
