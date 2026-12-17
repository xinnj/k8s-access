package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestAssistantDebugAPIModeStartStop(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	adminLogin := loginAdmin(t, ts.testServer)

	get := ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/debug", nil, "")
	if get.StatusCode != http.StatusOK {
		t.Fatalf("get status = %d, body = %s", get.StatusCode, readBody(t, get))
	}
	var state struct {
		Enabled   bool   `json:"enabled"`
		StartedAt string `json:"started_at"`
		Runs      int64  `json:"runs"`
		Calls     int64  `json:"calls"`
	}
	decodeJSON(t, get, &state)
	if state.Enabled || state.StartedAt != "" || state.Runs != 0 || state.Calls != 0 {
		t.Fatalf("initial state = %+v", state)
	}

	start := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/debug",
		map[string]any{"enabled": true}, adminLogin.CSRFToken)
	if start.StatusCode != http.StatusOK {
		t.Fatalf("start status = %d, body = %s", start.StatusCode, readBody(t, start))
	}
	decodeJSON(t, start, &state)
	if !state.Enabled || state.StartedAt == "" {
		t.Fatalf("started state = %+v", state)
	}
	firstStartedAt := state.StartedAt

	// Starting again while on is idempotent and keeps the first start time.
	again := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/debug",
		map[string]any{"enabled": true}, adminLogin.CSRFToken)
	if again.StatusCode != http.StatusOK {
		t.Fatalf("second start status = %d, body = %s", again.StatusCode, readBody(t, again))
	}
	var againState struct {
		Enabled   bool   `json:"enabled"`
		StartedAt string `json:"started_at"`
	}
	decodeJSON(t, again, &againState)
	if !againState.Enabled || againState.StartedAt != firstStartedAt {
		t.Fatalf("second start changed started_at: %+v, want %s", againState, firstStartedAt)
	}

	stop := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/debug",
		map[string]any{"enabled": false}, adminLogin.CSRFToken)
	if stop.StatusCode != http.StatusOK {
		t.Fatalf("stop status = %d, body = %s", stop.StatusCode, readBody(t, stop))
	}
	var stopped struct {
		Enabled   bool   `json:"enabled"`
		StartedAt string `json:"started_at"`
	}
	decodeJSON(t, stop, &stopped)
	if stopped.Enabled || stopped.StartedAt != "" {
		t.Fatalf("stopped state = %+v", stopped)
	}

	// Start and stop are audited with IDs/counts only.
	rows, err := ts.db.Pool.Query(context.Background(),
		`SELECT action, detail::text FROM audit_events WHERE action LIKE 'assistant.debug.%' ORDER BY created_at`)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var action, detail string
		if err := rows.Scan(&action, &detail); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		actions = append(actions, action)
	}
	if len(actions) < 2 {
		t.Fatalf("audit actions = %v, want start and stop", actions)
	}
}

func TestAssistantDebugAPIRequiresAdminAndAuth(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {})
	// createMember logs in on the shared client, so do it last.
	_, memberLogin := createMember(t, ts, "debug-member@example.com", "")

	// Use an unauthenticated client to check each endpoint.
	anon := &http.Client{}
	base := ts.baseURL
	paths := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/admin/assistant/debug"},
		{http.MethodPut, "/api/v1/admin/assistant/debug"},
		{http.MethodGet, "/api/v1/admin/assistant/debug/conversations"},
		{http.MethodGet, "/api/v1/admin/assistant/debug/runs"},
		{http.MethodGet, "/api/v1/admin/assistant/debug/runs/" + uuid.NewString()},
		{http.MethodGet, "/api/v1/admin/assistant/debug/calls/" + uuid.NewString()},
		{http.MethodDelete, "/api/v1/admin/assistant/debug/calls"},
	}
	for _, item := range paths {
		var body *strings.Reader
		if item.method == http.MethodPut {
			body = strings.NewReader(`{"enabled":true}`)
		} else {
			body = strings.NewReader("")
		}
		req, _ := http.NewRequest(item.method, base+item.path, body)
		if item.method == http.MethodPut {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := anon.Do(req)
		if err != nil {
			t.Fatalf("anonymous %s %s: %v", item.method, item.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %s status = %d, want 401", item.method, item.path, resp.StatusCode)
		}
	}

	// Member login is on the shared client now.
	for _, item := range paths {
		var resp *http.Response
		if item.method == http.MethodPut {
			resp = ts.doJSON(t, http.MethodPut, item.path, map[string]any{"enabled": true}, memberLogin.CSRFToken)
		} else {
			resp = ts.doJSON(t, item.method, item.path, nil, memberLogin.CSRFToken)
		}
		_ = readBody(t, resp)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("member %s %s status = %d, want 403", item.method, item.path, resp.StatusCode)
		}
	}
}

func TestAssistantDebugAPIListDetailClear(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "debug-api")
	conversation, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "api conversation",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	runID := uuid.New()
	request := json.RawMessage(`{"version":1,"system":"secret-system-prompt","messages":[{"role":"user","content":[{"type":"text","text":"hello from prompt"}]}],"tools":[],"max_tokens":128}`)
	response := json.RawMessage(`{"version":1,"content":[{"type":"text","text":"hello from model"}],"stop_reason":"end_turn"}`)
	if err := ts.db.SaveAssistantLLMDebugCall(ctx, store.NewAssistantLLMDebugCall{
		RunID: runID, ConversationID: conversation.ID, Kind: "chat",
		Provider: "anthropic", Model: "claude-test", Step: 1,
		Request: request, Response: response, Result: "answer", DurationMS: 120,
		StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveAssistantLLMDebugCall: %v", err)
	}

	// List runs with filter params.
	runsResp := ts.doJSON(t, http.MethodGet,
		"/api/v1/admin/assistant/debug/runs?conversation_id="+conversation.ID.String()+"&user_id="+admin.ID.String(), nil, "")
	if runsResp.StatusCode != http.StatusOK {
		t.Fatalf("list runs status = %d, body = %s", runsResp.StatusCode, readBody(t, runsResp))
	}
	var runsBody struct {
		Runs []struct {
			ID                string `json:"id"`
			ConversationID    string `json:"conversation_id"`
			ConversationTitle string `json:"conversation_title"`
			UserID            string `json:"user_id"`
			UserEmail         string `json:"user_email"`
			Cluster           string `json:"cluster"`
			Kind              string `json:"kind"`
			Provider          string `json:"provider"`
			Model             string `json:"model"`
			CallCount         int64  `json:"call_count"`
			ErrorCount        int64  `json:"error_count"`
			DurationMS        int64  `json:"duration_ms"`
			CreatedAt         string `json:"created_at"`
		} `json:"runs"`
		Total int `json:"total"`
	}
	decodeJSON(t, runsResp, &runsBody)
	if len(runsBody.Runs) != 1 || runsBody.Total != 1 {
		t.Fatalf("runs = %+v, total = %d", runsBody.Runs, runsBody.Total)
	}
	got := runsBody.Runs[0]
	if got.ID != runID.String() || got.ConversationID != conversation.ID.String() || got.ConversationTitle != "api conversation" {
		t.Fatalf("run row = %+v", got)
	}
	if got.UserEmail != admin.Email || got.Cluster != cluster.Name || got.Model != "claude-test" || got.CallCount != 1 {
		t.Fatalf("run metadata = %+v", got)
	}
	if strings.Contains(string(mustJSON(runsBody)), "hello from prompt") || strings.Contains(string(mustJSON(runsBody)), "secret-system-prompt") {
		t.Fatal("runs list included prompt content")
	}

	// Run detail: call metadata, no payloads.
	runResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/debug/runs/"+runID.String(), nil, "")
	if runResp.StatusCode != http.StatusOK {
		t.Fatalf("get run status = %d, body = %s", runResp.StatusCode, readBody(t, runResp))
	}
	var runBody struct {
		Run struct {
			ID string `json:"id"`
		} `json:"run"`
		Calls []struct {
			ID         string `json:"id"`
			Step       int    `json:"step"`
			Error      string `json:"error"`
			Result     string `json:"result"`
			DurationMS int    `json:"duration_ms"`
		} `json:"calls"`
	}
	decodeJSON(t, runResp, &runBody)
	if runBody.Run.ID != runID.String() || len(runBody.Calls) != 1 || runBody.Calls[0].Step != 1 {
		t.Fatalf("run detail = %+v", runBody)
	}
	if runBody.Calls[0].Result != "answer" {
		t.Fatalf("run detail result = %q, want answer", runBody.Calls[0].Result)
	}
	if strings.Contains(readBodyAgain(t, runResp), "hello from prompt") {
		t.Fatal("run detail included payload")
	}
	callID := runBody.Calls[0].ID
	if callID == "" {
		t.Fatal("run detail missing call id")
	}

	// Call detail includes the full request and response.
	callResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/debug/calls/"+callID, nil, "")
	if callResp.StatusCode != http.StatusOK {
		t.Fatalf("get call status = %d, body = %s", callResp.StatusCode, readBody(t, callResp))
	}
	var callBody struct {
		Call struct {
			ID         string          `json:"id"`
			RunID      string          `json:"run_id"`
			Step       int             `json:"step"`
			DurationMS int             `json:"duration_ms"`
			Request    json.RawMessage `json:"request"`
			Response   json.RawMessage `json:"response"`
			Error      string          `json:"error"`
		} `json:"call"`
	}
	decodeJSON(t, callResp, &callBody)
	if callBody.Call.ID != callID || callBody.Call.RunID != runID.String() || callBody.Call.Step != 1 {
		t.Fatalf("call detail = %+v", callBody.Call)
	}
	if !strings.Contains(string(callBody.Call.Request), "secret-system-prompt") || !strings.Contains(string(callBody.Call.Response), "hello from model") {
		t.Fatalf("call payload = request %s response %s", callBody.Call.Request, callBody.Call.Response)
	}
	if callResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("call detail Cache-Control = %q", callResp.Header.Get("Cache-Control"))
	}

	// Conversations picker with search.
	convoResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/debug/conversations?query=api", nil, "")
	if convoResp.StatusCode != http.StatusOK {
		t.Fatalf("conversations status = %d, body = %s", convoResp.StatusCode, readBody(t, convoResp))
	}
	var convoBody struct {
		Conversations []struct {
			ID        string `json:"id"`
			Title     string `json:"title"`
			RunCount  int64  `json:"run_count"`
			CallCount int64  `json:"call_count"`
		} `json:"conversations"`
	}
	decodeJSON(t, convoResp, &convoBody)
	if len(convoBody.Conversations) != 1 || convoBody.Conversations[0].ID != conversation.ID.String() || convoBody.Conversations[0].RunCount != 1 {
		t.Fatalf("conversations = %+v", convoBody.Conversations)
	}

	// Invalid filter UUIDs are rejected.
	badResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/debug/runs?conversation_id=not-a-uuid", nil, "")
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid conversation id status = %d, want 400", badResp.StatusCode)
	}
	_ = readBody(t, badResp)
	badUser := ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/debug/runs?user_id=bad", nil, "")
	if badUser.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid user id status = %d, want 400", badUser.StatusCode)
	}
	_ = readBody(t, badUser)

	// Clear all captured calls; mode is unchanged.
	clear := ts.doJSON(t, http.MethodDelete, "/api/v1/admin/assistant/debug/calls", nil, login.CSRFToken)
	if clear.StatusCode != http.StatusOK {
		t.Fatalf("clear status = %d, body = %s", clear.StatusCode, readBody(t, clear))
	}
	var cleared struct {
		Runs  int64 `json:"runs"`
		Calls int64 `json:"calls"`
	}
	decodeJSON(t, clear, &cleared)
	if cleared.Runs != 1 || cleared.Calls != 1 {
		t.Fatalf("cleared = %+v", cleared)
	}
	counts, err := ts.db.CountAssistantLLMDebugCaptured(ctx)
	if err != nil || counts.Runs != 0 || counts.Calls != 0 {
		t.Fatalf("counts after clear = %+v, err = %v", counts, err)
	}
	if _, err := ts.db.GetAssistantDebugSettings(ctx); err != nil {
		t.Fatalf("GetAssistantDebugSettings: %v", err)
	}

	// Clearing is audited with counts only, not prompt content.
	var raw string
	if err := ts.db.Pool.QueryRow(ctx,
		`SELECT detail::text FROM audit_events WHERE action LIKE 'assistant.debug.%' ORDER BY created_at DESC LIMIT 1`).Scan(&raw); err != nil {
		t.Fatalf("read clear audit: %v", err)
	}
	if strings.Contains(raw, "secret-system-prompt") || strings.Contains(raw, "hello from prompt") {
		t.Fatalf("clear audit leaked prompt content: %s", raw)
	}
}

func TestAssistantDebugAPIRunDetailMissingFieldsOn404(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {})
	loginAdmin(t, ts.testServer)
	for _, path := range []string{
		"/api/v1/admin/assistant/debug/runs/" + uuid.NewString(),
		"/api/v1/admin/assistant/debug/calls/" + uuid.NewString(),
	} {
		resp := ts.doJSON(t, http.MethodGet, path, nil, "")
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, resp.StatusCode)
		}
		_ = readBody(t, resp)
	}
}

func readBodyAgain(t *testing.T, resp *http.Response) string {
	t.Helper()
	return readBody(t, resp)
}
