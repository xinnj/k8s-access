package portal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
)

// seedAssistantCluster gives the user a group, a ready cluster, and a read grant.
func seedAssistantCluster(t *testing.T, ts *apiTestServer, userID uuid.UUID, name string) *store.Cluster {
	t.Helper()
	ctx := context.Background()
	group, err := ts.db.CreateGroup(ctx, name+"-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, userID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: name, AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.ProfileRead,
		Namespaces: []string{"default"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	if err := ts.db.SetClusterValidationState(ctx, cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	return cluster
}

func enableAssistant(t *testing.T, ts *apiTestServer) {
	t.Helper()
	cipher, err := secret.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	encrypted, err := cipher.Encrypt([]byte("api-key"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if err := ts.db.SaveLLMSettings(context.Background(), store.LLMSettings{
		Provider: "anthropic", BaseURL: "https://api.anthropic.com", Model: "claude-opus-5-5",
		APIKeyEnc: encrypted, MaxOutputTokens: 4096, TimeoutSeconds: 120, Enabled: true,
	}); err != nil {
		t.Fatalf("SaveLLMSettings: %v", err)
	}
}

func TestConsoleAvailableWithoutLLMSettings(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	if _, err := ts.db.GetLLMSettings(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected no settings row, got %v", err)
	}
	ok, err := ts.server.consoleAvailable(context.Background())
	if err != nil {
		t.Fatalf("consoleAvailable: %v", err)
	}
	if !ok {
		t.Fatal("console should be available with the executor and gateway configured")
	}
	ai, err := ts.server.aiEnabled(context.Background())
	if err != nil {
		t.Fatalf("aiEnabled: %v", err)
	}
	if ai {
		t.Fatal("AI must be off when no settings row exists")
	}
}

func TestConsoleUnavailableWithoutGateway(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = ""
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	enableAssistant(t, ts)
	ok, err := ts.server.consoleAvailable(context.Background())
	if err != nil {
		t.Fatalf("consoleAvailable: %v", err)
	}
	if ok {
		t.Fatal("console must be unavailable without the gateway URL")
	}
	ai, err := ts.server.aiEnabled(context.Background())
	if err != nil {
		t.Fatalf("aiEnabled: %v", err)
	}
	if ai {
		t.Fatal("AI requires the console")
	}
}

func TestStatusReportsConsoleAndAI(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	loginAdmin(t, ts.testServer)
	resp := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/status", nil, "")
	var body struct {
		Enabled          bool `json:"enabled"`
		Configured       bool `json:"configured"`
		ConsoleAvailable bool `json:"console_available"`
		AIEnabled        bool `json:"ai_enabled"`
	}
	decodeJSON(t, resp, &body)
	if !body.ConsoleAvailable {
		t.Fatal("console_available must be true")
	}
	if body.AIEnabled || body.Enabled {
		t.Fatalf("ai_enabled and enabled must be false with no settings row: %+v", body)
	}
	enableAssistant(t, ts)
	resp = ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/status", nil, "")
	decodeJSON(t, resp, &body)
	if !body.ConsoleAvailable || !body.AIEnabled || !body.Enabled {
		t.Fatalf("after enabling: %+v", body)
	}
}

func TestStatusReportsTheConversationLimit(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	loginAdmin(t, ts.testServer)
	resp := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/status", nil, "")
	var body struct {
		ConversationLimit *int `json:"conversation_limit"`
	}
	decodeJSON(t, resp, &body)
	if body.ConversationLimit == nil || *body.ConversationLimit != 20 {
		t.Fatalf("conversation_limit = %v, want the 20 default", body.ConversationLimit)
	}
	if _, err := ts.db.UpdateRetentionSettings(context.Background(), 30, 5); err != nil {
		t.Fatalf("UpdateRetentionSettings: %v", err)
	}
	resp = ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/status", nil, "")
	decodeJSON(t, resp, &body)
	if body.ConversationLimit == nil || *body.ConversationLimit != 5 {
		t.Fatalf("conversation_limit = %v, want 5", body.ConversationLimit)
	}
}

func TestAssistantConversationAPI(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}

	status := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/status", nil, "")
	var statusBody struct {
		Enabled    bool `json:"enabled"`
		Configured bool `json:"configured"`
	}
	decodeJSON(t, status, &statusBody)
	if statusBody.Enabled || statusBody.Configured {
		t.Fatalf("status before settings = %+v", statusBody)
	}

	cluster := seedAssistantCluster(t, ts, admin.ID, "assistant-api")
	enableAssistant(t, ts)

	clusters := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/clusters", nil, "")
	var clustersBody struct {
		Clusters []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"clusters"`
	}
	decodeJSON(t, clusters, &clustersBody)
	if len(clustersBody.Clusters) != 1 || clustersBody.Clusters[0].ID != cluster.ID.String() {
		t.Fatalf("clusters = %+v", clustersBody)
	}

	create := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations", map[string]any{
		"cluster_id": cluster.ID.String(), "title": "first chat",
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", create.StatusCode)
	}
	var created struct {
		Conversation struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"conversation"`
	}
	decodeJSON(t, create, &created)
	if created.Conversation.ID == uuid.Nil.String() {
		t.Fatal("conversation id is empty")
	}

	detail := ts.doJSON(t, http.MethodGet,
		"/api/v1/me/assistant/conversations/"+created.Conversation.ID, nil, "")
	if detail.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d", detail.StatusCode)
	}

	patch := ts.doJSON(t, http.MethodPatch,
		"/api/v1/me/assistant/conversations/"+created.Conversation.ID,
		map[string]any{"title": "renamed chat"}, login.CSRFToken)
	if patch.StatusCode != http.StatusOK {
		t.Fatalf("patch status = %d", patch.StatusCode)
	}
	list := ts.doJSON(t, http.MethodGet,
		"/api/v1/me/assistant/conversations?cluster_id="+cluster.ID.String(), nil, "")
	var listBody struct {
		Conversations []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"conversations"`
	}
	decodeJSON(t, list, &listBody)
	if len(listBody.Conversations) != 1 || listBody.Conversations[0].Title != "renamed chat" {
		t.Fatalf("renamed conversation listed = %+v", listBody)
	}

	del := ts.doJSON(t, http.MethodDelete,
		"/api/v1/me/assistant/conversations/"+created.Conversation.ID, nil, login.CSRFToken)
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d", del.StatusCode)
	}
}

func TestAssistantConversationRequiresConfigurationAndAccess(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, _ := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)

	// No provider settings: creating is allowed, because a conversation is where typed
	// commands live and it needs only the console (D50).
	cluster := seedAssistantCluster(t, ts, admin.ID, "assistant-unconfigured")
	create := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations", map[string]any{
		"cluster_id": cluster.ID.String(),
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create without a provider status = %d, want 201", create.StatusCode)
	}

	enableAssistant(t, ts)
	// A cluster the user has no grant on is rejected.
	stranger, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "assistant-stranger", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := ts.db.SetClusterValidationState(ctx, stranger.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	forbidden := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations", map[string]any{
		"cluster_id": stranger.ID.String(),
	}, login.CSRFToken)
	if forbidden.StatusCode != http.StatusForbidden {
		t.Fatalf("no-grant create status = %d, want 403", forbidden.StatusCode)
	}
}

func TestAssistantConversationRequiresConsole(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = ""
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	login := loginAdmin(t, ts.testServer)
	admin, _ := ts.db.GetUserByEmail(context.Background(), ts.cfg.DefaultAdminEmail)
	cluster := seedAssistantCluster(t, ts, admin.ID, "assistant-no-console")

	create := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations", map[string]any{
		"cluster_id": cluster.ID.String(),
	}, login.CSRFToken)
	if create.StatusCode != http.StatusConflict {
		t.Fatalf("create without a console status = %d, want 409", create.StatusCode)
	}
}

func TestAssistantClustersReportLogsAvailable(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}

	// Each cluster starts with a read grant from seedAssistantCluster.
	searchable := seedAssistantCluster(t, ts, admin.ID, "logs-available")
	readOnly := seedAssistantCluster(t, ts, admin.ID, "logs-read-only")
	disabled := seedAssistantCluster(t, ts, admin.ID, "logs-disabled")
	missing := seedAssistantCluster(t, ts, admin.ID, "logs-missing")
	wildcard := seedAssistantCluster(t, ts, admin.ID, "logs-wildcard")

	group, err := ts.db.CreateGroup(ctx, "logs-available-search")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, admin.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	put := func(clusterID uuid.UUID, namespaces ...string) {
		t.Helper()
		if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
			GroupID: group.ID, ClusterID: clusterID, Profile: store.ProfileLogSearch,
			Namespaces: namespaces,
		}); err != nil {
			t.Fatalf("PutPolicy log-search: %v", err)
		}
	}
	put(searchable.ID, "my")
	put(disabled.ID, "my")
	put(missing.ID, "my")
	// A wildcard grant has an empty namespaces list but still grants every namespace.
	put(wildcard.ID, "*")

	saveTestLogSource(t, ts, searchable.ID, true)
	// An enabled source alone is not enough: readOnly has only a read grant.
	saveTestLogSource(t, ts, readOnly.ID, true)
	saveTestLogSource(t, ts, disabled.ID, false)
	saveTestLogSource(t, ts, wildcard.ID, true)
	// missing has no source row at all.

	resp := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/clusters", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clusters status = %d", resp.StatusCode)
	}
	var body struct {
		Clusters []struct {
			ID            string `json:"id"`
			LogsAvailable *bool  `json:"logs_available"`
		} `json:"clusters"`
	}
	decodeJSON(t, resp, &body)
	available := make(map[string]bool, len(body.Clusters))
	for _, cluster := range body.Clusters {
		if cluster.LogsAvailable == nil {
			t.Fatalf("cluster %s does not report logs_available", cluster.ID)
		}
		available[cluster.ID] = *cluster.LogsAvailable
	}
	for _, tc := range []struct {
		name    string
		cluster *store.Cluster
		want    bool
	}{
		{name: "enabled source and log-search grant", cluster: searchable, want: true},
		{name: "wildcard log-search grant", cluster: wildcard, want: true},
		{name: "read grant only", cluster: readOnly, want: false},
		{name: "disabled source", cluster: disabled, want: false},
		{name: "no source", cluster: missing, want: false},
	} {
		got, ok := available[tc.cluster.ID.String()]
		if !ok {
			t.Fatalf("%s: cluster missing from the response", tc.name)
		}
		if got != tc.want {
			t.Fatalf("%s: logs_available = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestConversationDetailIncludesLogSearches(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster := seedAssistantCluster(t, ts, admin.ID, "assistant-log-detail")

	create := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations", map[string]any{
		"cluster_id": cluster.ID.String(),
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", create.StatusCode)
	}
	var created struct {
		Conversation struct {
			ID string `json:"id"`
		} `json:"conversation"`
	}
	decodeJSON(t, create, &created)
	conversationID := mustUUID(t, created.Conversation.ID)
	detailPath := "/api/v1/me/assistant/conversations/" + created.Conversation.ID

	// A conversation with no search still lists an empty array, never null.
	empty := ts.doJSON(t, http.MethodGet, detailPath, nil, "")
	var emptyBody map[string]json.RawMessage
	decodeJSON(t, empty, &emptyBody)
	if string(emptyBody["log_searches"]) != "[]" {
		t.Fatalf("log_searches without searches = %s, want []", emptyBody["log_searches"])
	}

	query := json.RawMessage(`{"mode":"sample","namespaces":["my"],"text":"connection"}`)
	search, err := ts.db.CreateLogSearch(ctx, store.NewLogSearch{
		ConversationID: conversationID, ToolCallID: "call-1",
		Query: query, Summary: "connection errors in my", Mode: "sample",
	})
	if err != nil {
		t.Fatalf("CreateLogSearch: %v", err)
	}
	total := int64(7)
	returned := 3
	truncated := true
	output := "ERROR boom"
	finished := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)
	if err := ts.db.FinishLogSearch(ctx, search.ID, store.LogSearchUpdate{
		Status: "finished", TotalHits: &total, ReturnedHits: &returned,
		Truncated: &truncated, Output: &output, FinishedAt: &finished,
	}); err != nil {
		t.Fatalf("FinishLogSearch: %v", err)
	}

	detail := ts.doJSON(t, http.MethodGet, detailPath, nil, "")
	if detail.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d", detail.StatusCode)
	}
	var body struct {
		LogSearches []map[string]any `json:"log_searches"`
	}
	decodeJSON(t, detail, &body)
	if len(body.LogSearches) != 1 {
		t.Fatalf("log_searches = %+v, want one", body.LogSearches)
	}
	got := body.LogSearches[0]
	if got["id"] != search.ID.String() {
		t.Fatalf("id = %v, want %s", got["id"], search.ID)
	}
	if got["tool_call_id"] != "call-1" {
		t.Fatalf("tool_call_id = %v, want call-1", got["tool_call_id"])
	}
	queryValue, ok := got["query"].(map[string]any)
	if !ok {
		t.Fatalf("query = %T, want a JSON object", got["query"])
	}
	if queryValue["text"] != "connection" {
		t.Fatalf("query.text = %v, want connection", queryValue["text"])
	}
	if got["summary"] != "connection errors in my" {
		t.Fatalf("summary = %v", got["summary"])
	}
	if got["mode"] != "sample" || got["status"] != "finished" {
		t.Fatalf("mode/status = %v/%v", got["mode"], got["status"])
	}
	if got["total_hits"] != float64(7) {
		t.Fatalf("total_hits = %v, want 7", got["total_hits"])
	}
	if got["returned_hits"] != float64(3) {
		t.Fatalf("returned_hits = %v, want 3", got["returned_hits"])
	}
	if got["truncated"] != true {
		t.Fatalf("truncated = %v, want true", got["truncated"])
	}
	if got["output"] != "ERROR boom" {
		t.Fatalf("output = %v", got["output"])
	}
	if _, ok := got["created_at"].(string); !ok {
		t.Fatalf("created_at = %v, want an RFC3339 string", got["created_at"])
	}
	if finishedAt, ok := got["finished_at"].(string); !ok || finishedAt == "" {
		t.Fatalf("finished_at = %v, want an RFC3339 string", got["finished_at"])
	}
	for _, absent := range []string{"conversation_id", "message_id"} {
		if _, ok := got[absent]; ok {
			t.Fatalf("the response exposes %s", absent)
		}
	}
}

func TestAssistantListConversationsWithoutFilter(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, _ := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	cluster := seedAssistantCluster(t, ts, admin.ID, "assistant-list")
	enableAssistant(t, ts)

	create := ts.doJSON(t, http.MethodPost, "/api/v1/me/assistant/conversations", map[string]any{
		"cluster_id": cluster.ID.String(),
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", create.StatusCode)
	}
	_ = readBody(t, create)

	list := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/conversations", nil, "")
	var body struct {
		Conversations []struct {
			ID string `json:"id"`
		} `json:"conversations"`
	}
	decodeJSON(t, list, &body)
	if len(body.Conversations) != 1 {
		t.Fatalf("unfiltered conversations = %+v, want 1", body)
	}
}
