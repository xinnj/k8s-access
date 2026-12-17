package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestAssistantDebugSettingsStartStop(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	admin := createStoreTestUser(t, db, "debug-settings-admin@example.com")

	settings, err := db.GetAssistantDebugSettings(ctx)
	if err != nil {
		t.Fatalf("GetAssistantDebugSettings: %v", err)
	}
	if settings.EnabledAt != nil {
		t.Fatalf("debug mode starts enabled: %v", settings.EnabledAt)
	}

	started, err := db.SetAssistantDebugEnabled(ctx, true, admin.ID)
	if err != nil {
		t.Fatalf("SetAssistantDebugEnabled(true): %v", err)
	}
	if started.EnabledAt == nil {
		t.Fatal("debug mode stays off after start")
	}
	if started.UpdatedBy == nil || *started.UpdatedBy != admin.ID {
		t.Fatalf("updated_by = %v, want %v", started.UpdatedBy, admin.ID)
	}

	again, err := db.SetAssistantDebugEnabled(ctx, true, admin.ID)
	if err != nil {
		t.Fatalf("SetAssistantDebugEnabled(true) again: %v", err)
	}
	if again.EnabledAt == nil || !again.EnabledAt.Equal(*started.EnabledAt) {
		t.Fatalf("second start changed enabled_at: %v then %v", started.EnabledAt, again.EnabledAt)
	}

	stopped, err := db.SetAssistantDebugEnabled(ctx, false, admin.ID)
	if err != nil {
		t.Fatalf("SetAssistantDebugEnabled(false): %v", err)
	}
	if stopped.EnabledAt != nil {
		t.Fatalf("debug mode stayed on after stop: %v", stopped.EnabledAt)
	}
}

func TestAssistantDebugCaptureReadFilterAndSearch(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	alice := createStoreTestUser(t, db, "alice-debug@example.com")
	bob := createStoreTestUser(t, db, "bob-debug@example.com")
	if _, err := db.Pool.Exec(ctx, `UPDATE users SET display_name = 'Alice Example' WHERE id = $1`, alice.ID); err != nil {
		t.Fatalf("set alice display name: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `UPDATE users SET display_name = 'Bob Example' WHERE id = $1`, bob.ID); err != nil {
		t.Fatalf("set bob display name: %v", err)
	}
	cluster := createStoreTestCluster(t, db, "debug-cluster")
	aliceConversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: alice.ID, ClusterID: cluster.ID, Title: "Why is api restarting?",
	})
	if err != nil {
		t.Fatalf("CreateConversation alice: %v", err)
	}
	bobConversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: bob.ID, ClusterID: cluster.ID, Title: "Rollout failed",
	})
	if err != nil {
		t.Fatalf("CreateConversation bob: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	run1 := uuid.New()
	run2 := uuid.New()
	run3 := uuid.New()

	save := func(call store.NewAssistantLLMDebugCall) {
		t.Helper()
		if err := db.SaveAssistantLLMDebugCall(ctx, call); err != nil {
			t.Fatalf("SaveAssistantLLMDebugCall(run %s step %d): %v", call.RunID, call.Step, err)
		}
	}

	requestOne := json.RawMessage(`{"system":"s1","messages":[{"role":"user","content":[{"type":"text","text":"help"}]}]}`)
	responseOne := json.RawMessage(`{"content":[{"type":"tool_call","tool_name":"run_command"}],"stop_reason":"tool_use"}`)
	requestTwo := json.RawMessage(`{"system":"s1","messages":[{"role":"user","content":[{"type":"text","text":"help"}]},{"role":"assistant","content":[]},{"role":"user","content":[{"type":"tool_result","text":"ok"}]}]}`)
	responseTwo := json.RawMessage(`{"content":[{"type":"text","text":"done"}],"stop_reason":"end_turn"}`)

	save(store.NewAssistantLLMDebugCall{
		RunID: run1, ConversationID: aliceConversation.ID, Kind: "chat",
		Provider: "anthropic", Model: "claude-test", Step: 1,
		Request: requestOne, Response: responseOne, DurationMS: 100,
		StartedAt: now.Add(-3 * time.Hour),
	})
	save(store.NewAssistantLLMDebugCall{
		RunID: run1, ConversationID: aliceConversation.ID, Kind: "chat",
		Provider: "anthropic", Model: "claude-test", Step: 2,
		Request: requestTwo, Response: responseTwo, DurationMS: 200,
		StartedAt: now.Add(-3 * time.Hour),
	})
	save(store.NewAssistantLLMDebugCall{
		RunID: run2, ConversationID: aliceConversation.ID, Kind: "analyze",
		Provider: "openai", Model: "gpt-test", Step: 1,
		Request: requestOne, Error: "provider returned 429", DurationMS: 50,
		StartedAt: now.Add(-2 * time.Hour),
	})
	save(store.NewAssistantLLMDebugCall{
		RunID: run3, ConversationID: bobConversation.ID, Kind: "chat",
		Provider: "anthropic", Model: "claude-test", Step: 1,
		Request: requestOne, Response: responseTwo, DurationMS: 150,
		StartedAt: now.Add(-1 * time.Hour),
	})

	counts, err := db.CountAssistantLLMDebugCaptured(ctx)
	if err != nil {
		t.Fatalf("CountAssistantLLMDebugCaptured: %v", err)
	}
	if counts.Runs != 3 || counts.Calls != 4 {
		t.Fatalf("counts = %+v, want 3 runs / 4 calls", counts)
	}

	runs, total, err := db.ListAssistantLLMDebugRuns(ctx, store.AssistantLLMDebugRunFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListAssistantLLMDebugRuns: %v", err)
	}
	if total != 3 || len(runs) != 3 {
		t.Fatalf("runs = %d, total = %d; want 3, 3", len(runs), total)
	}
	if runs[0].ID != run3 || runs[1].ID != run2 || runs[2].ID != run1 {
		t.Fatalf("run order = %v, %v, %v; want newest first", runs[0].ID, runs[1].ID, runs[2].ID)
	}

	first := runs[2]
	if first.ConversationTitle != "Why is api restarting?" {
		t.Fatalf("conversation title = %q", first.ConversationTitle)
	}
	if first.UserEmail != alice.Email || first.UserDisplayName != "Alice Example" {
		t.Fatalf("user = %q / %q", first.UserDisplayName, first.UserEmail)
	}
	if first.ClusterName != cluster.Name || first.Kind != "chat" || first.Provider != "anthropic" || first.Model != "claude-test" {
		t.Fatalf("run metadata = %+v", first)
	}
	if first.CallCount != 2 || first.ErrorCount != 0 || first.DurationMS != 300 {
		t.Fatalf("first summary = %+v", first)
	}
	if !first.CreatedAt.Equal(now.Add(-3 * time.Hour)) {
		t.Fatalf("created_at = %v, want %v", first.CreatedAt, now.Add(-3*time.Hour))
	}
	if runs[1].CallCount != 1 || runs[1].ErrorCount != 1 || runs[1].DurationMS != 50 {
		t.Fatalf("failed run summary = %+v", runs[1])
	}

	gotRun, err := db.GetAssistantLLMDebugRun(ctx, run1)
	if err != nil {
		t.Fatalf("GetAssistantLLMDebugRun: %v", err)
	}
	if gotRun.ID != run1 || gotRun.CallCount != 2 || gotRun.ConversationID != aliceConversation.ID {
		t.Fatalf("got run = %+v", gotRun)
	}
	if _, err := db.GetAssistantLLMDebugRun(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing run error = %v, want ErrNotFound", err)
	}

	callSummaries, err := db.ListAssistantLLMDebugCallSummaries(ctx, run1)
	if err != nil {
		t.Fatalf("ListAssistantLLMDebugCallSummaries: %v", err)
	}
	if len(callSummaries) != 2 || callSummaries[0].Step != 1 || callSummaries[1].Step != 2 {
		t.Fatalf("call summaries = %+v", callSummaries)
	}
	if callSummaries[0].DurationMS != 100 || callSummaries[1].DurationMS != 200 {
		t.Fatalf("call durations = %+v", callSummaries)
	}

	call1, err := db.GetAssistantLLMDebugCall(ctx, callSummaries[0].ID)
	if err != nil {
		t.Fatalf("GetAssistantLLMDebugCall: %v", err)
	}
	if call1.RunID != run1 || call1.Step != 1 || call1.Error != "" {
		t.Fatalf("call1 = %+v", call1)
	}
	assertJSONBytesEqual(t, "request", call1.Request, requestOne)
	assertJSONBytesEqual(t, "response", call1.Response, responseOne)

	failedSummaries, err := db.ListAssistantLLMDebugCallSummaries(ctx, run2)
	if err != nil || len(failedSummaries) != 1 {
		t.Fatalf("failed call summaries = %+v, err = %v", failedSummaries, err)
	}
	failedCall, err := db.GetAssistantLLMDebugCall(ctx, failedSummaries[0].ID)
	if err != nil {
		t.Fatalf("GetAssistantLLMDebugCall failed: %v", err)
	}
	if failedCall.Error != "provider returned 429" {
		t.Fatalf("failed call error = %q", failedCall.Error)
	}
	if len(failedCall.Response) != 0 {
		t.Fatalf("failed call response = %s, want nil", failedCall.Response)
	}
	if _, err := db.GetAssistantLLMDebugCall(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing call error = %v, want ErrNotFound", err)
	}

	byConversation, filteredTotal, err := db.ListAssistantLLMDebugRuns(ctx, store.AssistantLLMDebugRunFilter{
		ConversationID: &aliceConversation.ID, Limit: 10,
	})
	if err != nil {
		t.Fatalf("list by conversation: %v", err)
	}
	if filteredTotal != 2 || len(byConversation) != 2 || byConversation[0].ID != run2 || byConversation[1].ID != run1 {
		t.Fatalf("conversation filter = %+v (total %d)", byConversation, filteredTotal)
	}

	byUser, filteredTotal, err := db.ListAssistantLLMDebugRuns(ctx, store.AssistantLLMDebugRunFilter{
		UserID: &bob.ID, Limit: 10,
	})
	if err != nil {
		t.Fatalf("list by user: %v", err)
	}
	if filteredTotal != 1 || len(byUser) != 1 || byUser[0].ID != run3 {
		t.Fatalf("user filter = %+v (total %d)", byUser, filteredTotal)
	}

	combined, filteredTotal, err := db.ListAssistantLLMDebugRuns(ctx, store.AssistantLLMDebugRunFilter{
		ConversationID: &aliceConversation.ID, UserID: &bob.ID, Limit: 10,
	})
	if err != nil {
		t.Fatalf("combined filter: %v", err)
	}
	if filteredTotal != 0 || len(combined) != 0 {
		t.Fatalf("combined filter = %+v (total %d), want none", combined, filteredTotal)
	}

	limited, filteredTotal, err := db.ListAssistantLLMDebugRuns(ctx, store.AssistantLLMDebugRunFilter{Limit: 1})
	if err != nil {
		t.Fatalf("limited list: %v", err)
	}
	if filteredTotal != 3 || len(limited) != 1 || limited[0].ID != run3 {
		t.Fatalf("limited list = %+v (total %d)", limited, filteredTotal)
	}
	older, filteredTotal, err := db.ListAssistantLLMDebugRuns(ctx, store.AssistantLLMDebugRunFilter{
		Before: &limited[0].CreatedAt, Limit: 1,
	})
	if err != nil {
		t.Fatalf("older list: %v", err)
	}
	if filteredTotal != 3 || len(older) != 1 || older[0].ID != run2 {
		t.Fatalf("older list = %+v (total %d)", older, filteredTotal)
	}

	conversations, err := db.ListAssistantLLMDebugConversations(ctx, "", 10)
	if err != nil {
		t.Fatalf("ListAssistantLLMDebugConversations: %v", err)
	}
	if len(conversations) != 2 {
		t.Fatalf("conversations = %d, want 2", len(conversations))
	}
	if conversations[0].ID != bobConversation.ID || conversations[0].RunCount != 1 || conversations[0].CallCount != 1 {
		t.Fatalf("newest conversation = %+v", conversations[0])
	}
	if conversations[1].ID != aliceConversation.ID || conversations[1].RunCount != 2 || conversations[1].CallCount != 3 {
		t.Fatalf("alice conversation = %+v", conversations[1])
	}

	search := func(query string) []store.AssistantLLMDebugConversation {
		t.Helper()
		found, err := db.ListAssistantLLMDebugConversations(ctx, query, 10)
		if err != nil {
			t.Fatalf("search %q: %v", query, err)
		}
		return found
	}
	if found := search("api restart"); len(found) != 1 || found[0].ID != aliceConversation.ID {
		t.Fatalf("title search = %+v", found)
	}
	if found := search("bob-debug@example.com"); len(found) != 1 || found[0].ID != bobConversation.ID {
		t.Fatalf("email search = %+v", found)
	}
	if found := search("Alice Example"); len(found) != 1 || found[0].ID != aliceConversation.ID {
		t.Fatalf("display-name search = %+v", found)
	}
	if found := search("no-such-conversation"); len(found) != 0 {
		t.Fatalf("empty search = %+v", found)
	}
	if found, err := db.ListAssistantLLMDebugConversations(ctx, "", 1); err != nil || len(found) != 1 || found[0].ID != bobConversation.ID {
		t.Fatalf("limited conversations = %+v, err = %v", found, err)
	}
}

func TestAssistantDebugCaptureCascadesWithConversation(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := createStoreTestUser(t, db, "debug-cascade@example.com")
	cluster := createStoreTestCluster(t, db, "debug-cascade")
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "cascade",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	runID := uuid.New()
	if err := db.SaveAssistantLLMDebugCall(ctx, store.NewAssistantLLMDebugCall{
		RunID: runID, ConversationID: conversation.ID, Kind: "chat",
		Provider: "anthropic", Model: "claude-test", Step: 1,
		Request: json.RawMessage(`{"system":"s"}`), DurationMS: 10,
		StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveAssistantLLMDebugCall: %v", err)
	}

	if err := db.DeleteConversationForUser(ctx, conversation.ID, user.ID); err != nil {
		t.Fatalf("DeleteConversationForUser: %v", err)
	}
	counts, err := db.CountAssistantLLMDebugCaptured(ctx)
	if err != nil {
		t.Fatalf("CountAssistantLLMDebugCaptured: %v", err)
	}
	if counts.Runs != 0 || counts.Calls != 0 {
		t.Fatalf("counts after conversation delete = %+v", counts)
	}
	if _, err := db.GetAssistantLLMDebugRun(ctx, runID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted run error = %v, want ErrNotFound", err)
	}
}

func TestAssistantDebugClearKeepsMode(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	admin := createStoreTestUser(t, db, "debug-clear@example.com")
	user := createStoreTestUser(t, db, "debug-clear-user@example.com")
	cluster := createStoreTestCluster(t, db, "debug-clear")
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "clear",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	if _, err := db.SetAssistantDebugEnabled(ctx, true, admin.ID); err != nil {
		t.Fatalf("SetAssistantDebugEnabled: %v", err)
	}
	for i := 0; i < 2; i++ {
		runID := uuid.New()
		for step := 1; step <= 2; step++ {
			if err := db.SaveAssistantLLMDebugCall(ctx, store.NewAssistantLLMDebugCall{
				RunID: runID, ConversationID: conversation.ID, Kind: "chat",
				Provider: "anthropic", Model: "claude-test", Step: step,
				Request: json.RawMessage(`{"system":"s"}`), DurationMS: 25,
				StartedAt: time.Now().UTC(),
			}); err != nil {
				t.Fatalf("SaveAssistantLLMDebugCall: %v", err)
			}
		}
	}

	cleared, err := db.ClearAssistantLLMDebugCalls(ctx)
	if err != nil {
		t.Fatalf("ClearAssistantLLMDebugCalls: %v", err)
	}
	if cleared.Runs != 2 || cleared.Calls != 4 {
		t.Fatalf("cleared = %+v, want 2 runs / 4 calls", cleared)
	}
	counts, err := db.CountAssistantLLMDebugCaptured(ctx)
	if err != nil || counts.Runs != 0 || counts.Calls != 0 {
		t.Fatalf("counts after clear = %+v, err = %v", counts, err)
	}
	settings, err := db.GetAssistantDebugSettings(ctx)
	if err != nil {
		t.Fatalf("GetAssistantDebugSettings: %v", err)
	}
	if settings.EnabledAt == nil {
		t.Fatal("clear turned debug mode off")
	}
}
