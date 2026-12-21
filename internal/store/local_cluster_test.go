package store_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestEnsureLocalClusterCreatesAndIsIdempotent(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	created, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "Host cluster")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	if created.AccessMode != store.AccessModeLocal {
		t.Fatalf("access mode = %q, want local", created.AccessMode)
	}
	if created.ValidationState != store.ValidationReady {
		t.Fatalf("validation state = %q, want Ready", created.ValidationState)
	}
	if created.Description != "Host cluster" {
		t.Fatalf("description = %q", created.Description)
	}

	// An administrator may rename the description or disable the row. A restart
	// must not undo that.
	if err := db.UpdateClusterDescription(ctx, created.ID, "Renamed"); err != nil {
		t.Fatalf("UpdateClusterDescription: %v", err)
	}
	if err := db.SetClusterDisabled(ctx, created.ID, true); err != nil {
		t.Fatalf("SetClusterDisabled: %v", err)
	}
	again, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "Host cluster")
	if err != nil {
		t.Fatalf("EnsureLocalCluster again: %v", err)
	}
	if again.ID != created.ID {
		t.Fatalf("EnsureLocalCluster created a second row: %s vs %s", again.ID, created.ID)
	}
	if again.Description != "Renamed" {
		t.Fatalf("description was overwritten: %q", again.Description)
	}
	if !again.Disabled {
		t.Fatal("disabled state was overwritten")
	}
	if again.ValidationState != store.ValidationReady {
		t.Fatalf("validation state = %q, want Ready", again.ValidationState)
	}
}

func TestEnsureLocalClusterLeavesManualRowAlone(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	manual, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: store.LocalClusterName, AccessMode: store.AccessModeDirect,
		DirectURL: strptr("https://api.example.com"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	got, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "Host cluster")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	if got.ID != manual.ID || got.AccessMode != store.AccessModeDirect {
		t.Fatalf("manual row changed: %+v", got)
	}
	if got.ValidationState != store.ValidationPending {
		t.Fatalf("validation state = %q, want the manual Pending", got.ValidationState)
	}
}

func TestListClustersPutsLocalFirst(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	for _, name := range []string{"zulu", "alpha"} {
		if _, err := db.CreateCluster(ctx, store.CreateClusterParams{
			Name: name, AccessMode: store.AccessModeDirect,
		}); err != nil {
			t.Fatalf("CreateCluster(%s): %v", name, err)
		}
	}
	if _, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, ""); err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}

	clusters, err := db.ListClusters(ctx)
	if err != nil {
		t.Fatalf("ListClusters: %v", err)
	}
	if len(clusters) != 3 {
		t.Fatalf("clusters = %d, want 3", len(clusters))
	}
	if clusters[0].Name != store.LocalClusterName || clusters[0].AccessMode != store.AccessModeLocal {
		t.Fatalf("clusters[0] = %s/%s, want local first", clusters[0].Name, clusters[0].AccessMode)
	}
	if clusters[1].Name != "alpha" || clusters[2].Name != "zulu" {
		t.Fatalf("remaining order = %s, %s", clusters[1].Name, clusters[2].Name)
	}
}

func TestListUserClusterGrantsPutsLocalFirst(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "local-order@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	group, err := db.CreateGroup(ctx, "local-order-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	remote, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "alpha", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	local, err := db.EnsureLocalCluster(ctx, store.LocalClusterName, "")
	if err != nil {
		t.Fatalf("EnsureLocalCluster: %v", err)
	}
	for _, clusterID := range []uuid.UUID{remote.ID, local.ID} {
		if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
			GroupID: group.ID, ClusterID: clusterID, Profile: store.ProfileRead, Namespaces: []string{"*"},
		}); err != nil {
			t.Fatalf("PutPolicy: %v", err)
		}
	}

	grants, err := db.ListUserClusterGrants(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListUserClusterGrants: %v", err)
	}
	if len(grants) != 2 {
		t.Fatalf("grants = %d, want 2", len(grants))
	}
	if grants[0].ClusterName != store.LocalClusterName {
		t.Fatalf("grants[0].ClusterName = %q, want local first", grants[0].ClusterName)
	}
}
