package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func createMCPCallTestConversation(t *testing.T, db *store.DB) (*store.User, *store.Conversation) {
	t.Helper()
	ctx := context.Background()
	user := createStoreTestUser(t, db, "mcp-calls@example.com")
	cluster := createStoreTestCluster(t, db, "mcp-calls")
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "mcp calls",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	return user, conversation
}

// assertMCPCallArguments compares JSON values semantically because jsonb
// reorders object keys and adds whitespace when reading them back.
func assertMCPCallArguments(t *testing.T, what string, got, want json.RawMessage) {
	t.Helper()
	var gotVal, wantVal any
	if err := json.Unmarshal(got, &gotVal); err != nil {
		t.Fatalf("decode got %s: %v", what, err)
	}
	if err := json.Unmarshal(want, &wantVal); err != nil {
		t.Fatalf("decode want %s: %v", what, err)
	}
	if !reflect.DeepEqual(gotVal, wantVal) {
		t.Fatalf("%s = %s, want %s", what, got, want)
	}
}

func TestMCPCallLifecycle(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, conversation := createMCPCallTestConversation(t, db)

	args := json.RawMessage(`{"owner":"acme","repo":"web"}`)
	call, err := db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: conversation.ID,
		ToolCallID:     "call_mcp_1",
		ServerName:     "github",
		ToolName:       "list_issues",
		Arguments:      args,
		AutoRun:        false,
		Status:         "awaiting_confirmation",
	})
	if err != nil {
		t.Fatalf("CreateMCPCall: %v", err)
	}
	if call.ID == uuid.Nil || call.ConversationID != conversation.ID {
		t.Fatalf("created call = %+v", call)
	}
	if call.ToolCallID != "call_mcp_1" || call.ServerName != "github" || call.ToolName != "list_issues" {
		t.Fatalf("metadata = %+v", call)
	}
	if call.AutoRun || call.Status != "awaiting_confirmation" {
		t.Fatalf("auto_run = %v, status = %q; want false, awaiting_confirmation", call.AutoRun, call.Status)
	}
	if call.IsError || call.Output != "" || call.OutputBytes != 0 || call.Reason != "" {
		t.Fatalf("result fields set on a new row: %+v", call)
	}
	if call.StartedAt != nil || call.FinishedAt != nil {
		t.Fatalf("optional timestamps set on a new row: %+v", call)
	}
	if call.CreatedAt.IsZero() {
		t.Fatal("created_at is zero")
	}
	assertMCPCallArguments(t, "Arguments", call.Arguments, args)

	startedAt := time.Now().UTC().Truncate(time.Microsecond)
	if err := db.UpdateMCPCall(ctx, call.ID, store.MCPCallUpdate{
		Status: "running", StartedAt: &startedAt,
	}); err != nil {
		t.Fatalf("UpdateMCPCall running: %v", err)
	}
	started, err := db.GetMCPCallForUser(ctx, call.ID, conversation.UserID)
	if err != nil {
		t.Fatalf("GetMCPCallForUser after running: %v", err)
	}
	if started.Status != "running" || started.StartedAt == nil || !started.StartedAt.Equal(startedAt) {
		t.Fatalf("call after running = %+v, want running with started_at %v", started, startedAt)
	}
	if started.FinishedAt != nil {
		t.Fatalf("finished_at = %v after running, want nil", started.FinishedAt)
	}

	output := "ok"
	outputBytes := int64(len(output))
	finishedAt := startedAt.Add(time.Second)
	isError := false
	if err := db.UpdateMCPCall(ctx, call.ID, store.MCPCallUpdate{
		Status: "finished", IsError: &isError, Output: &output, OutputBytes: &outputBytes,
		FinishedAt: &finishedAt,
	}); err != nil {
		t.Fatalf("UpdateMCPCall finished: %v", err)
	}

	second, err := db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: conversation.ID, ToolCallID: "call_mcp_2",
		ServerName: "github", ToolName: "get_issue", AutoRun: true, Status: "running",
	})
	if err != nil {
		t.Fatalf("CreateMCPCall second: %v", err)
	}
	assertMCPCallArguments(t, "empty Arguments", second.Arguments, json.RawMessage(`{}`))

	// Pin created_at so the list order does not depend on insert timing.
	earlier := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	later := earlier.Add(time.Minute)
	if _, err := db.Pool.Exec(ctx,
		`UPDATE assistant_mcp_calls SET created_at = $2 WHERE id = $1`,
		call.ID, earlier); err != nil {
		t.Fatalf("set first created_at: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE assistant_mcp_calls SET created_at = $2 WHERE id = $1`,
		second.ID, later); err != nil {
		t.Fatalf("set second created_at: %v", err)
	}

	calls, err := db.ListMCPCalls(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListMCPCalls: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("len(calls) = %d, want 2", len(calls))
	}
	if calls[0].ID != call.ID || calls[1].ID != second.ID {
		t.Fatalf("list order = %s, %s; want %s, %s",
			calls[0].ID, calls[1].ID, call.ID, second.ID)
	}
	finished := calls[0]
	if finished.Status != "finished" || finished.IsError {
		t.Fatalf("finished status/is_error = %q/%v, want finished/false", finished.Status, finished.IsError)
	}
	if finished.Output != output || finished.OutputBytes != outputBytes {
		t.Fatalf("output = %q (%d bytes), want %q (%d bytes)",
			finished.Output, finished.OutputBytes, output, outputBytes)
	}
	if finished.StartedAt == nil || !finished.StartedAt.Equal(startedAt) {
		t.Fatalf("started_at = %v, want %v", finished.StartedAt, startedAt)
	}
	if finished.FinishedAt == nil || !finished.FinishedAt.Equal(finishedAt) {
		t.Fatalf("finished_at = %v, want %v", finished.FinishedAt, finishedAt)
	}
	assertMCPCallArguments(t, "listed Arguments", finished.Arguments, args)

	if calls[1].Status != "running" || !calls[1].AutoRun {
		t.Fatalf("second status/auto_run = %q/%v, want running/true", calls[1].Status, calls[1].AutoRun)
	}
	assertMCPCallArguments(t, "second Arguments", calls[1].Arguments, json.RawMessage(`{}`))
	if calls[1].StartedAt != nil || calls[1].FinishedAt != nil {
		t.Fatalf("second timestamps = %v, %v; want nil", calls[1].StartedAt, calls[1].FinishedAt)
	}

	if err := db.UpdateMCPCall(ctx, uuid.New(), store.MCPCallUpdate{Status: "failed"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("UpdateMCPCall unknown err = %v, want ErrNotFound", err)
	}

	empty, err := db.ListMCPCalls(ctx, uuid.New())
	if err != nil {
		t.Fatalf("ListMCPCalls empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty list = %#v, want non-nil empty slice", empty)
	}
}

func TestGetMCPCallForUser(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	owner, conversation := createMCPCallTestConversation(t, db)

	args := json.RawMessage(`{"issue":42}`)
	call, err := db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: conversation.ID, ToolCallID: "call_mcp_owner",
		ServerName: "github", ToolName: "get_issue", Arguments: args,
		Status: "awaiting_confirmation",
	})
	if err != nil {
		t.Fatalf("CreateMCPCall: %v", err)
	}

	got, err := db.GetMCPCallForUser(ctx, call.ID, owner.ID)
	if err != nil {
		t.Fatalf("GetMCPCallForUser owner: %v", err)
	}
	if got.ID != call.ID || got.ConversationID != conversation.ID ||
		got.ServerName != "github" || got.ToolName != "get_issue" ||
		got.Status != "awaiting_confirmation" {
		t.Fatalf("owner call = %+v, want %+v", got, call)
	}
	assertMCPCallArguments(t, "Arguments", got.Arguments, args)

	other := createStoreTestUser(t, db, "mcp-calls-other@example.com")
	if _, err := db.GetMCPCallForUser(ctx, call.ID, other.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("other user err = %v, want ErrNotFound", err)
	}
	if _, err := db.GetMCPCallForUser(ctx, uuid.New(), owner.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown call err = %v, want ErrNotFound", err)
	}

	if err := db.DeleteConversationForUser(ctx, conversation.ID, owner.ID); err != nil {
		t.Fatalf("DeleteConversationForUser: %v", err)
	}
	var count int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM assistant_mcp_calls WHERE conversation_id = $1`,
		conversation.ID).Scan(&count); err != nil {
		t.Fatalf("count calls: %v", err)
	}
	if count != 0 {
		t.Fatalf("calls after conversation delete = %d, want 0", count)
	}
	if _, err := db.GetMCPCallForUser(ctx, call.ID, owner.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted call err = %v, want ErrNotFound", err)
	}
}

func TestMarkRunningMCPCallsInterrupted(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, conversation := createMCPCallTestConversation(t, db)

	statuses := []string{
		"awaiting_confirmation", "running", "finished", "failed", "denied", "interrupted",
	}
	calls := make(map[string]*store.MCPCall, len(statuses))
	for _, status := range statuses {
		call, err := db.CreateMCPCall(ctx, store.NewMCPCall{
			ConversationID: conversation.ID, ToolCallID: "call_" + status,
			ServerName: "github", ToolName: "list_issues", Status: status,
		})
		if err != nil {
			t.Fatalf("CreateMCPCall(%s): %v", status, err)
		}
		calls[status] = call
	}
	doneAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	if err := db.UpdateMCPCall(ctx, calls["finished"].ID, store.MCPCallUpdate{
		Status: "finished", FinishedAt: &doneAt,
	}); err != nil {
		t.Fatalf("UpdateMCPCall finished: %v", err)
	}

	count, err := db.MarkRunningMCPCallsInterrupted(ctx)
	if err != nil {
		t.Fatalf("MarkRunningMCPCallsInterrupted: %v", err)
	}
	if count != 2 {
		t.Fatalf("interrupted = %d, want 2", count)
	}

	listed, err := db.ListMCPCalls(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListMCPCalls: %v", err)
	}
	byID := make(map[uuid.UUID]store.MCPCall, len(listed))
	for _, call := range listed {
		byID[call.ID] = call
	}
	for _, status := range []string{"awaiting_confirmation", "running"} {
		got, ok := byID[calls[status].ID]
		if !ok {
			t.Fatalf("%s call %s missing after mark", status, calls[status].ID)
		}
		if got.Status != "interrupted" || got.FinishedAt == nil {
			t.Fatalf("%s call after mark = %+v, want interrupted with finished_at", status, got)
		}
	}
	for _, status := range []string{"failed", "denied", "interrupted"} {
		got, ok := byID[calls[status].ID]
		if !ok {
			t.Fatalf("%s call %s missing after mark", status, calls[status].ID)
		}
		if got.Status != status || got.FinishedAt != nil {
			t.Fatalf("%s call after mark = %+v, want status %q with finished_at nil", status, got, status)
		}
	}
	finished, ok := byID[calls["finished"].ID]
	if !ok {
		t.Fatalf("finished call %s missing after mark", calls["finished"].ID)
	}
	if finished.Status != "finished" {
		t.Fatalf("finished call status = %q, want finished unchanged", finished.Status)
	}
	if finished.FinishedAt == nil || !finished.FinishedAt.Equal(doneAt) {
		t.Fatalf("finished call finished_at = %v, want %v unchanged", finished.FinishedAt, doneAt)
	}
}

func TestMCPCallStatusCheck(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, conversation := createMCPCallTestConversation(t, db)

	if _, err := db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: conversation.ID, ServerName: "github", ToolName: "list_issues",
		Status: "bogus",
	}); err == nil {
		t.Fatal("CreateMCPCall with invalid status succeeded, want check constraint error")
	}

	call, err := db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: conversation.ID, ServerName: "github", ToolName: "list_issues",
		Status: "awaiting_confirmation",
	})
	if err != nil {
		t.Fatalf("CreateMCPCall: %v", err)
	}
	if err := db.UpdateMCPCall(ctx, call.ID, store.MCPCallUpdate{Status: "bogus"}); err == nil {
		t.Fatal("UpdateMCPCall with invalid status succeeded, want check constraint error")
	}
}
