package store_test

import (
	"context"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestConversationAllowRules(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := createStoreTestUser(t, db, "allow-rules@example.com")
	cluster := createStoreTestCluster(t, db, "allow-rules")
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "rules",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if err := db.AddConversationAllowRule(ctx, conversation.ID, ""); err == nil {
		t.Fatal("empty key accepted")
	}
	key := "cmd:kubectl|delete|pod|default"
	other := "mcp|support|ask_agent"
	if err := db.AddConversationAllowRule(ctx, conversation.ID, key); err != nil {
		t.Fatalf("AddConversationAllowRule: %v", err)
	}
	if err := db.AddConversationAllowRule(ctx, conversation.ID, key); err != nil {
		t.Fatalf("duplicate AddConversationAllowRule: %v", err)
	}
	ok, err := db.ConversationAllowRuleExists(ctx, conversation.ID, key)
	if err != nil || !ok {
		t.Fatalf("exists(%q) = %v, %v; want true", key, ok, err)
	}
	ok, err = db.ConversationAllowRuleExists(ctx, conversation.ID, other)
	if err != nil || ok {
		t.Fatalf("exists(%q) = %v, %v; want false", other, ok, err)
	}
	if err := db.AddConversationAllowRule(ctx, conversation.ID, other); err != nil {
		t.Fatalf("AddConversationAllowRule other: %v", err)
	}
	rules, err := db.ListConversationAllowRules(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListConversationAllowRules: %v", err)
	}
	if len(rules) != 2 || rules[0] != key || rules[1] != other {
		t.Fatalf("rules = %v, want [%s %s]", rules, key, other)
	}
	if err := db.DeleteConversationForUser(ctx, conversation.ID, user.ID); err != nil {
		t.Fatalf("DeleteConversationForUser: %v", err)
	}
	if ok, _ := db.ConversationAllowRuleExists(ctx, conversation.ID, key); ok {
		t.Fatal("rule survived conversation deletion")
	}
}
