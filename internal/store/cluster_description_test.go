package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

const chineseDescription = "生产环境 EU 集群 — 由平台团队维护"

func TestClusterDescriptionRoundTrip(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:        "alpha",
		AccessMode:  store.AccessModeDirect,
		DirectURL:   strptr("https://api.alpha.example:6443"),
		Description: chineseDescription,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if cluster.Description != chineseDescription {
		t.Fatalf("created description = %q, want %q", cluster.Description, chineseDescription)
	}

	byID, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if byID.Description != chineseDescription {
		t.Fatalf("GetCluster description = %q, want %q", byID.Description, chineseDescription)
	}

	byName, err := db.GetClusterByName(ctx, "ALPHA")
	if err != nil {
		t.Fatalf("GetClusterByName: %v", err)
	}
	if byName.Description != chineseDescription {
		t.Fatalf("GetClusterByName description = %q, want %q", byName.Description, chineseDescription)
	}

	clusters, err := db.ListClusters(ctx)
	if err != nil {
		t.Fatalf("ListClusters: %v", err)
	}
	if len(clusters) != 1 || clusters[0].Description != chineseDescription {
		t.Fatalf("ListClusters = %+v", clusters)
	}
}

func TestClusterDescriptionDefaultsToEmpty(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "no-description",
		AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if cluster.Description != "" {
		t.Fatalf("description = %q, want empty", cluster.Description)
	}
}

func TestUpdateClusterDescription(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:        "beta",
		AccessMode:  store.AccessModeDirect,
		Description: "old description",
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if err := db.UpdateClusterDescription(ctx, cluster.ID, chineseDescription); err != nil {
		t.Fatalf("UpdateClusterDescription: %v", err)
	}
	updated, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.Description != chineseDescription {
		t.Fatalf("description = %q, want %q", updated.Description, chineseDescription)
	}

	if err := db.UpdateClusterDescription(ctx, uuid.New(), "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("UpdateClusterDescription missing = %v, want ErrNotFound", err)
	}
}

func TestUserClusterAccessIncludesDescription(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "description-user@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:        "described",
		AccessMode:  store.AccessModeDirect,
		Description: chineseDescription,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	group, err := db.CreateGroup(ctx, "description-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.ProfileRead,
		Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}

	grants, err := db.ListUserClusterGrants(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListUserClusterGrants: %v", err)
	}
	if len(grants) != 1 || grants[0].Description != chineseDescription {
		t.Fatalf("grants = %+v", grants)
	}

	if _, err := db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: user.ID, ClusterID: cluster.ID,
		TokenHash: "description-hash", TokenEnc: "encrypted",
	}); err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}
	configs, err := db.ListKubeconfigsForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListKubeconfigsForUser: %v", err)
	}
	if len(configs) != 1 || configs[0].ClusterDescription != chineseDescription {
		t.Fatalf("kubeconfigs = %+v", configs)
	}
}
