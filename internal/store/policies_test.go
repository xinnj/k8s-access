package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestPutAndListPolicies(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	group, err := db.CreateGroup(ctx, "payment-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "policy-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	policy, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID:    group.ID,
		ClusterID:  cluster.ID,
		Profile:    store.ProfileRead,
		Namespaces: []string{"payment", "staging"},
	})
	if err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	if len(policy.Namespaces) != 2 || policy.Namespaces[0] != "payment" {
		t.Fatalf("policy namespaces = %v", policy.Namespaces)
	}

	policies, err := db.ListPoliciesForCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("ListPoliciesForCluster: %v", err)
	}
	if len(policies) != 1 || policies[0].ID != policy.ID {
		t.Fatalf("policies = %+v", policies)
	}

	updated, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID:    group.ID,
		ClusterID:  cluster.ID,
		Profile:    store.ProfileRead,
		Namespaces: []string{"payment"},
	})
	if err != nil {
		t.Fatalf("update PutPolicy: %v", err)
	}
	if updated.ID != policy.ID {
		t.Fatalf("upsert created a new policy: got %s want %s", updated.ID, policy.ID)
	}
	if len(updated.Namespaces) != 1 || updated.Namespaces[0] != "payment" {
		t.Fatalf("updated namespaces = %v", updated.Namespaces)
	}

	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID:    group.ID,
		ClusterID:  cluster.ID,
		Profile:    store.ProfileWrite,
		Namespaces: []string{"payment"},
	}); err != nil {
		t.Fatalf("PutPolicy write: %v", err)
	}
	policies, err = db.ListPoliciesForCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("ListPoliciesForCluster: %v", err)
	}
	if len(policies) != 2 {
		t.Fatalf("ListPoliciesForCluster returned %d policies, want 2", len(policies))
	}
}

func TestPutPolicyRejectsUnknownProfile(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	group, err := db.CreateGroup(ctx, "bad-profile")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "bad-profile", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: "owner",
	}); err == nil {
		t.Fatal("PutPolicy accepted an unknown profile")
	}
}

func TestDeletePolicy(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	group, err := db.CreateGroup(ctx, "delete-policy")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "delete-policy", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	policy, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.ProfileExecute,
	})
	if err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}

	if err := db.DeletePolicy(ctx, policy.ID); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
	if _, err := db.GetPolicy(ctx, policy.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetPolicy after delete = %v, want ErrNotFound", err)
	}
}

func TestListClusterGrants(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	group, err := db.CreateGroup(ctx, "grant-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "grant-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID:    group.ID,
		ClusterID:  cluster.ID,
		Profile:    store.ProfileWrite,
		Namespaces: []string{"payment", "staging"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}

	grants, err := db.ListClusterGrants(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("ListClusterGrants: %v", err)
	}
	if len(grants) != 1 {
		t.Fatalf("grants = %+v, want 1", grants)
	}
	if grants[0].GroupName != "grant-team" || grants[0].Profile != store.ProfileWrite {
		t.Fatalf("grant = %+v", grants[0])
	}
	if len(grants[0].Namespaces) != 2 || grants[0].Namespaces[0] != "payment" {
		t.Fatalf("namespaces = %v", grants[0].Namespaces)
	}
}

func TestProfileIncludesRead(t *testing.T) {
	cases := map[store.Profile]bool{
		store.ProfileRead:         true,
		store.ProfileWrite:        true,
		store.ProfileExecute:      true,
		store.ProfileClusterAdmin: true,
		store.ProfileLogSearch:    false,
		store.ProfileSkills:       false,
		store.ProfileMCP:          false,
		store.Profile("unknown"):  false,
	}
	for profile, want := range cases {
		if got := profile.IncludesRead(); got != want {
			t.Errorf("Profile(%q).IncludesRead() = %v, want %v", profile, got, want)
		}
	}
}
