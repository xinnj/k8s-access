package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestCreateGroupAndMembership(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	group, err := db.CreateGroup(ctx, "Payment-Team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if group.Name != "payment-team" {
		t.Fatalf("group name = %q, want lower-case payment-team", group.Name)
	}

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "member@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if err := db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	// Adding the same member twice is idempotent.
	if err := db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("second AddGroupMember: %v", err)
	}

	groups, err := db.ListUserGroups(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListUserGroups: %v", err)
	}
	if len(groups) != 1 || groups[0] != "payment-team" {
		t.Fatalf("ListUserGroups = %v, want [payment-team]", groups)
	}

	members, err := db.ListGroupMembers(ctx, group.ID)
	if err != nil {
		t.Fatalf("ListGroupMembers: %v", err)
	}
	if len(members) != 1 || members[0].ID != user.ID {
		t.Fatalf("ListGroupMembers = %v, want the one user", members)
	}

	found, err := db.GetGroupByName(ctx, "PAYMENT-team")
	if err != nil {
		t.Fatalf("GetGroupByName: %v", err)
	}
	if found.ID != group.ID {
		t.Fatalf("GetGroupByName ID = %s, want %s", found.ID, group.ID)
	}

	if err := db.RemoveGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("RemoveGroupMember: %v", err)
	}
	groups, err = db.ListUserGroups(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListUserGroups after removal: %v", err)
	}
	if len(groups) != 0 {
		t.Fatalf("ListUserGroups after removal = %v, want empty", groups)
	}
}

func TestRemoveMissingGroupMember(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	group, err := db.CreateGroup(ctx, "empty")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "missing-member@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if err := db.RemoveGroupMember(ctx, group.ID, user.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("RemoveGroupMember error = %v, want ErrNotFound", err)
	}
}

func TestGroupNameIsUniqueCaseInsensitive(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	if _, err := db.CreateGroup(ctx, "platform"); err != nil {
		t.Fatalf("first CreateGroup: %v", err)
	}
	if _, err := db.CreateGroup(ctx, "Platform"); err == nil {
		t.Fatal("second CreateGroup with the same name succeeded")
	}
}

func TestListGroupsIsSorted(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	for _, name := range []string{"zeta", "alpha", "middle"} {
		if _, err := db.CreateGroup(ctx, name); err != nil {
			t.Fatalf("CreateGroup(%s): %v", name, err)
		}
	}

	groups, err := db.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 3 {
		t.Fatalf("ListGroups returned %d groups, want 3", len(groups))
	}
	for i, want := range []string{"alpha", "middle", "zeta"} {
		if groups[i].Name != want {
			t.Fatalf("groups[%d].Name = %q, want %q", i, groups[i].Name, want)
		}
	}
}
