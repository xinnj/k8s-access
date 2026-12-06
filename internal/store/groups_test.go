package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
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

func TestGroupAIAccess(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	group, err := db.CreateGroup(ctx, "ai-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if group.AIAccess {
		t.Fatal("a new group must not allow AI")
	}

	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "ai-member@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	allowed, err := db.UserHasGroupAIAccess(ctx, user.ID)
	if err != nil || allowed {
		t.Fatalf("AI access before membership = %v, %v; want false", allowed, err)
	}

	if err := db.AddGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	allowed, err = db.UserHasGroupAIAccess(ctx, user.ID)
	if err != nil || allowed {
		t.Fatalf("AI access with the switch off = %v, %v; want false", allowed, err)
	}

	updated, err := db.SetGroupAIAccess(ctx, group.ID, true)
	if err != nil || !updated.AIAccess {
		t.Fatalf("SetGroupAIAccess = %+v, %v", updated, err)
	}
	allowed, err = db.UserHasGroupAIAccess(ctx, user.ID)
	if err != nil || !allowed {
		t.Fatalf("AI access with the switch on = %v, %v; want true", allowed, err)
	}

	list, err := db.ListGroups(ctx)
	if err != nil || len(list) != 1 || !list[0].AIAccess {
		t.Fatalf("ListGroups = %+v, %v", list, err)
	}
	found, err := db.GetGroupByName(ctx, "ai-team")
	if err != nil || !found.AIAccess {
		t.Fatalf("GetGroupByName = %+v, %v", found, err)
	}

	if err := db.RemoveGroupMember(ctx, group.ID, user.ID); err != nil {
		t.Fatalf("RemoveGroupMember: %v", err)
	}
	allowed, _ = db.UserHasGroupAIAccess(ctx, user.ID)
	if allowed {
		t.Fatal("removing the membership must revoke AI access")
	}

	if _, err := db.SetGroupAIAccess(ctx, uuid.New(), true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetGroupAIAccess on a missing group = %v, want ErrNotFound", err)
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
