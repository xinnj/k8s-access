package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

func TestLogSourceRoundTripAndDelete(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "logs@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "logs-test", AccessMode: store.AccessModeTunnel,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	_ = user // the log-search lifecycle test below uses it

	source := store.LogSource{
		ClusterID: cluster.ID, Kind: "elasticsearch", AccessMode: "api_proxy",
		URL: "http://elasticsearch.logging.svc:9200", IndexPattern: "logstash-*",
		AuthType: "none", FieldMap: json.RawMessage(`{"time":"@timestamp"}`), Enabled: true,
	}
	if err := db.SaveLogSource(ctx, source); err != nil {
		t.Fatalf("SaveLogSource: %v", err)
	}
	got, err := db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource: %v", err)
	}
	if got.ClusterID != cluster.ID {
		t.Fatalf("ClusterID = %s, want %s", got.ClusterID, cluster.ID)
	}
	if got.Kind != source.Kind || got.AccessMode != source.AccessMode || got.URL != source.URL ||
		got.IndexPattern != source.IndexPattern || got.AuthType != source.AuthType ||
		got.Username != source.Username || got.SecretEnc != source.SecretEnc ||
		got.CAPEM != source.CAPEM || got.Enabled != source.Enabled {
		t.Fatalf("log source = %+v, want %+v", got, source)
	}
	assertJSONBytesEqual(t, "FieldMap", got.FieldMap, source.FieldMap)
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatalf("timestamps = %v, %v; want non-zero", got.CreatedAt, got.UpdatedAt)
	}
	createdAt := got.CreatedAt

	// SaveLogSource is an upsert: a second save changes the columns but keeps the row.
	source.URL = "http://elasticsearch.logging.svc:9201"
	source.Enabled = false
	source.AuthType = "basic"
	source.Username = "elastic"
	source.SecretEnc = "v1:secret-cipher"
	source.CAPEM = "-----BEGIN CERTIFICATE-----"
	source.FieldMap = json.RawMessage(`{"message":"msg"}`)
	if err := db.SaveLogSource(ctx, source); err != nil {
		t.Fatalf("SaveLogSource update: %v", err)
	}
	updated, err := db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource after update: %v", err)
	}
	if updated.URL != source.URL || updated.Enabled != source.Enabled ||
		updated.AuthType != source.AuthType || updated.Username != source.Username ||
		updated.SecretEnc != source.SecretEnc || updated.CAPEM != source.CAPEM {
		t.Fatalf("updated source = %+v, want %+v", updated, source)
	}
	assertJSONBytesEqual(t, "FieldMap after update", updated.FieldMap, source.FieldMap)
	if !updated.CreatedAt.Equal(createdAt) {
		t.Fatalf("created_at = %v, want %v unchanged by the upsert", updated.CreatedAt, createdAt)
	}

	if err := db.DeleteLogSource(ctx, cluster.ID); err != nil {
		t.Fatalf("DeleteLogSource: %v", err)
	}
	if _, err := db.GetLogSource(ctx, cluster.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetLogSource after delete err = %v, want ErrNotFound", err)
	}
}

func TestLogSourceCascadesWithCluster(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "logs-cascade", AccessMode: store.AccessModeTunnel,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SaveLogSource(ctx, store.LogSource{
		ClusterID: cluster.ID, Kind: "elasticsearch", AccessMode: "api_proxy",
		URL: "http://elasticsearch.logging.svc:9200", IndexPattern: "logstash-*",
		AuthType: "none", FieldMap: json.RawMessage(`{}`), Enabled: true,
	}); err != nil {
		t.Fatalf("SaveLogSource: %v", err)
	}
	if _, err := db.GetLogSource(ctx, cluster.ID); err != nil {
		t.Fatalf("GetLogSource: %v", err)
	}
	if err := db.DeleteCluster(ctx, cluster.ID); err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}
	if _, err := db.GetLogSource(ctx, cluster.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetLogSource after cluster delete err = %v, want ErrNotFound", err)
	}
}

func TestLogSearchRowLifecycle(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	conversation := createLogSearchConversation(t, db)

	query := json.RawMessage(`{"query":{"match_all":{}}}`)
	search, err := db.CreateLogSearch(ctx, store.NewLogSearch{
		ConversationID: conversation.ID, ToolCallID: "call_logs_1",
		Query: query, Summary: "recent errors in checkout", Mode: "sample",
	})
	if err != nil {
		t.Fatalf("CreateLogSearch: %v", err)
	}
	if search.ID == uuid.Nil || search.ConversationID != conversation.ID {
		t.Fatalf("created search = %+v", search)
	}
	if search.Status != "running" {
		t.Fatalf("status = %q, want running", search.Status)
	}
	if search.MessageID != nil || search.FinishedAt != nil {
		t.Fatalf("optional fields set on a new row: %+v", search)
	}
	if search.TotalHits != nil || search.ReturnedHits != nil || search.Truncated ||
		search.Output != "" || search.OutputBytes != 0 {
		t.Fatalf("result fields set on a new row: %+v", search)
	}
	if search.ToolCallID != "call_logs_1" || search.Summary != "recent errors in checkout" ||
		search.Mode != "sample" {
		t.Fatalf("metadata = %+v", search)
	}
	assertJSONBytesEqual(t, "Query", search.Query, query)
	if search.CreatedAt.IsZero() {
		t.Fatal("created_at is zero")
	}

	hits := int64(12345)
	returned := 2
	truncated := true
	output := `[{"message":"boom"}]`
	outputBytes := int64(len(output))
	finishedAt := time.Now().UTC().Truncate(time.Microsecond)
	if err := db.FinishLogSearch(ctx, search.ID, store.LogSearchUpdate{
		Status: "finished", TotalHits: &hits, ReturnedHits: &returned,
		Truncated: &truncated, Output: &output, OutputBytes: &outputBytes,
		FinishedAt: &finishedAt,
	}); err != nil {
		t.Fatalf("FinishLogSearch: %v", err)
	}

	second, err := db.CreateLogSearch(ctx, store.NewLogSearch{
		ConversationID: conversation.ID, ToolCallID: "call_logs_2",
		Query: json.RawMessage(`{"query":{"match_all":{}}}`), Summary: "a count", Mode: "count",
	})
	if err != nil {
		t.Fatalf("CreateLogSearch second: %v", err)
	}
	// Pin created_at so the list order is deterministic rather than depending on
	// two inserts landing in different microseconds.
	earlier := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	later := earlier.Add(time.Minute)
	if _, err := db.Pool.Exec(ctx,
		`UPDATE assistant_log_searches SET created_at = $2 WHERE id = $1`,
		search.ID, earlier); err != nil {
		t.Fatalf("set first created_at: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE assistant_log_searches SET created_at = $2 WHERE id = $1`,
		second.ID, later); err != nil {
		t.Fatalf("set second created_at: %v", err)
	}

	searches, err := db.ListLogSearches(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListLogSearches: %v", err)
	}
	if len(searches) != 2 {
		t.Fatalf("len(searches) = %d, want 2", len(searches))
	}
	if searches[0].ID != search.ID || searches[1].ID != second.ID {
		t.Fatalf("list order = %s, %s; want %s, %s",
			searches[0].ID, searches[1].ID, search.ID, second.ID)
	}
	finished := searches[0]
	if finished.Status != "finished" {
		t.Fatalf("status = %q, want finished", finished.Status)
	}
	if finished.TotalHits == nil || *finished.TotalHits != hits {
		t.Fatalf("total hits = %v, want %d", finished.TotalHits, hits)
	}
	if finished.ReturnedHits == nil || *finished.ReturnedHits != returned {
		t.Fatalf("returned hits = %v, want %d", finished.ReturnedHits, returned)
	}
	if !finished.Truncated {
		t.Fatal("truncated = false, want true")
	}
	if finished.Output != output || finished.OutputBytes != outputBytes {
		t.Fatalf("output = %q (%d bytes), want %q (%d bytes)",
			finished.Output, finished.OutputBytes, output, outputBytes)
	}
	if finished.FinishedAt == nil || !finished.FinishedAt.Equal(finishedAt) {
		t.Fatalf("finished_at = %v, want %v", finished.FinishedAt, finishedAt)
	}
	if searches[1].Status != "running" {
		t.Fatalf("second status = %q, want running", searches[1].Status)
	}

	if err := db.FinishLogSearch(ctx, uuid.New(), store.LogSearchUpdate{Status: "failed"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("FinishLogSearch unknown err = %v, want ErrNotFound", err)
	}
}

func TestConversationDeleteCascadesLogSearches(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	conversation := createLogSearchConversation(t, db)
	if _, err := db.CreateLogSearch(ctx, store.NewLogSearch{
		ConversationID: conversation.ID, ToolCallID: "call_logs_cascade",
		Query: json.RawMessage(`{"query":{"match_all":{}}}`), Summary: "cascade", Mode: "sample",
	}); err != nil {
		t.Fatalf("CreateLogSearch: %v", err)
	}
	if err := db.DeleteConversationForUser(ctx, conversation.ID, conversation.UserID); err != nil {
		t.Fatalf("DeleteConversationForUser: %v", err)
	}
	searches, err := db.ListLogSearches(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListLogSearches after delete: %v", err)
	}
	if len(searches) != 0 {
		t.Fatalf("searches after conversation delete = %+v, want none", searches)
	}
}

func TestMarkRunningLogSearchesInterrupted(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	conversation := createLogSearchConversation(t, db)

	running, err := db.CreateLogSearch(ctx, store.NewLogSearch{
		ConversationID: conversation.ID, ToolCallID: "call_running",
		Query: json.RawMessage(`{"query":{"match_all":{}}}`), Summary: "running", Mode: "sample",
	})
	if err != nil {
		t.Fatalf("CreateLogSearch running: %v", err)
	}
	finished, err := db.CreateLogSearch(ctx, store.NewLogSearch{
		ConversationID: conversation.ID, ToolCallID: "call_finished",
		Query: json.RawMessage(`{"query":{"match_all":{}}}`), Summary: "finished", Mode: "count",
	})
	if err != nil {
		t.Fatalf("CreateLogSearch finished: %v", err)
	}
	hitTotal := int64(7)
	doneAt := time.Now().UTC().Truncate(time.Microsecond)
	if err := db.FinishLogSearch(ctx, finished.ID, store.LogSearchUpdate{
		Status: "finished", TotalHits: &hitTotal, FinishedAt: &doneAt,
	}); err != nil {
		t.Fatalf("FinishLogSearch: %v", err)
	}

	count, err := db.MarkRunningLogSearchesInterrupted(ctx)
	if err != nil {
		t.Fatalf("MarkRunningLogSearchesInterrupted: %v", err)
	}
	if count != 1 {
		t.Fatalf("interrupted = %d, want 1", count)
	}

	searches, err := db.ListLogSearches(ctx, conversation.ID)
	if err != nil {
		t.Fatalf("ListLogSearches: %v", err)
	}
	byID := make(map[uuid.UUID]store.LogSearch, len(searches))
	for _, search := range searches {
		byID[search.ID] = search
	}
	gotRunning, ok := byID[running.ID]
	if !ok {
		t.Fatalf("running search %s missing after mark", running.ID)
	}
	if gotRunning.Status != "interrupted" || gotRunning.FinishedAt == nil {
		t.Fatalf("running search after mark = %+v, want interrupted with finished_at", gotRunning)
	}
	gotFinished, ok := byID[finished.ID]
	if !ok {
		t.Fatalf("finished search %s missing after mark", finished.ID)
	}
	if gotFinished.Status != "finished" {
		t.Fatalf("finished search status = %q, want finished unchanged", gotFinished.Status)
	}
	if gotFinished.FinishedAt == nil || !gotFinished.FinishedAt.Equal(doneAt) {
		t.Fatalf("finished search finished_at = %v, want %v unchanged", gotFinished.FinishedAt, doneAt)
	}
	if gotFinished.TotalHits == nil || *gotFinished.TotalHits != hitTotal {
		t.Fatalf("finished search total hits = %v, want %d unchanged", gotFinished.TotalHits, hitTotal)
	}
}

func createLogSearchConversation(t *testing.T, db *store.DB) *store.Conversation {
	t.Helper()
	ctx := context.Background()
	user, err := db.CreateUser(ctx, store.CreateUserParams{Email: "log-search@example.com"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "log-search", AccessMode: store.AccessModeTunnel,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	conversation, err := db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: cluster.ID, Title: "logs",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	return conversation
}

// assertJSONBytesEqual compares two JSON values after removing insignificant
// whitespace. Postgres returns jsonb in its canonical text form, which adds a
// space after ':' and ',', so the stored bytes differ from the compact literal.
func assertJSONBytesEqual(t *testing.T, what string, got, want json.RawMessage) {
	t.Helper()
	var gotBuf, wantBuf bytes.Buffer
	if err := json.Compact(&gotBuf, got); err != nil {
		t.Fatalf("compact %s: %v", what, err)
	}
	if err := json.Compact(&wantBuf, want); err != nil {
		t.Fatalf("compact want %s: %v", what, err)
	}
	if !bytes.Equal(gotBuf.Bytes(), wantBuf.Bytes()) {
		t.Fatalf("%s = %s, want %s", what, got, want)
	}
}

func TestLogSourceVictoriaLogsRoundTrip(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "logs-victorialogs", AccessMode: store.AccessModeTunnel,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	source := store.LogSource{
		ClusterID: cluster.ID, Kind: "victorialogs", AccessMode: "api_proxy",
		URL: "http://vlsingle-victoria-logs.logging.svc:9428", IndexPattern: "",
		AuthType: "none", FieldMap: json.RawMessage(`{}`), Enabled: true,
	}
	if err := db.SaveLogSource(ctx, source); err != nil {
		t.Fatalf("SaveLogSource: %v", err)
	}
	got, err := db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource: %v", err)
	}
	if got.Kind != source.Kind || got.URL != source.URL || got.IndexPattern != "" {
		t.Fatalf("log source = %+v, want kind victorialogs, empty index pattern", got)
	}
}
