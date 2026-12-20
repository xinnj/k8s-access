package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

// JSON wire types mirroring the admin MCP API contract, kept independent of the
// handler response structs so a wrong JSON tag fails the tests.
type mcpHeaderJSON struct {
	Name string `json:"name"`
	Hint string `json:"hint"`
}

type mcpToolJSON struct {
	Name         string `json:"name"`
	ProviderName string `json:"provider_name"`
	Description  string `json:"description"`
	ReadOnly     bool   `json:"read_only"`
}

type mcpOverrideJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Included bool   `json:"included"`
}

type mcpServerJSON struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	URL         string            `json:"url"`
	Enabled     bool              `json:"enabled"`
	Global      bool              `json:"global"`
	AutoRun     bool              `json:"auto_run"`
	Headers     []mcpHeaderJSON   `json:"headers"`
	Tools       []mcpToolJSON     `json:"tools"`
	Overrides   []mcpOverrideJSON `json:"overrides"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

type mcpClusterServerJSON struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Global      bool   `json:"global"`
	AutoRun     bool   `json:"auto_run"`
	ToolCount   int    `json:"tool_count"`
	Effective   bool   `json:"effective"`
	Overridden  bool   `json:"overridden"`
}

// fakeMCPServer is a minimal Streamable HTTP MCP server recording request
// headers and answering initialize, tools/list and tools/call.
type fakeMCPRequest struct {
	Method string
	Header http.Header
}

type fakeMCPServer struct {
	srv      *httptest.Server
	mu       sync.Mutex
	tools    []map[string]any
	requests []fakeMCPRequest
	failCode int
	failBody string
}

func newFakeMCPServer(t *testing.T, tools []map[string]any) *fakeMCPServer {
	t.Helper()
	f := &fakeMCPServer{tools: tools}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMCPServer) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(body, &fields)
	var method string
	if raw, ok := fields["method"]; ok {
		_ = json.Unmarshal(raw, &method)
	}
	f.mu.Lock()
	f.requests = append(f.requests, fakeMCPRequest{Method: method, Header: r.Header.Clone()})
	tools := make([]map[string]any, len(f.tools))
	copy(tools, f.tools)
	failCode, failBody := f.failCode, f.failBody
	f.mu.Unlock()

	if failCode != 0 {
		w.WriteHeader(failCode)
		_, _ = io.WriteString(w, failBody)
		return
	}
	id := fields["id"]
	switch method {
	case "initialize":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"fake","version":"1"}}}`, id)
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "tools/list":
		payload, _ := json.Marshal(map[string]any{"tools": tools})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, id, payload)
	case "tools/call":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"called"}]}}`, id)
	default:
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unknown method"}}`, id)
	}
}

func (f *fakeMCPServer) URL() string { return f.srv.URL }

func (f *fakeMCPServer) SetTools(tools []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tools = tools
}

func (f *fakeMCPServer) SetFailure(status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failCode = status
	f.failBody = body
}

func (f *fakeMCPServer) ClearFailure() {
	f.SetFailure(0, "")
}

func (f *fakeMCPServer) ResetRequests() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

func (f *fakeMCPServer) Requests() []fakeMCPRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeMCPRequest, len(f.requests))
	copy(out, f.requests)
	return out
}

func (f *fakeMCPServer) LastHeader(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.requests) - 1; i >= 0; i-- {
		if value := f.requests[i].Header.Get(name); value != "" {
			return value
		}
	}
	return ""
}

func fakeMCPTool(name, description string, readOnly bool) map[string]any {
	tool := map[string]any{
		"name":        name,
		"description": description,
		"inputSchema": map[string]any{"type": "object"},
	}
	if readOnly {
		tool["annotations"] = map[string]any{"readOnlyHint": true}
	}
	return tool
}

func readMCPServerResponse(t *testing.T, resp *http.Response, wantStatus int) (mcpServerJSON, string) {
	t.Helper()
	raw := readBody(t, resp)
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, wantStatus, raw)
	}
	var payload struct {
		Server mcpServerJSON `json:"server"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("decode server response %q: %v", raw, err)
	}
	return payload.Server, raw
}

func decodeClusterMCPResponse(t *testing.T, resp *http.Response, wantStatus int) ([]mcpClusterServerJSON, string) {
	t.Helper()
	raw := readBody(t, resp)
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, wantStatus, raw)
	}
	var payload struct {
		Servers []mcpClusterServerJSON `json:"servers"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("decode cluster MCP response %q: %v", raw, err)
	}
	return payload.Servers, raw
}

func expectErrorResp(t *testing.T, resp *http.Response, wantStatus int, wantMessage string) {
	t.Helper()
	raw := readBody(t, resp)
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, wantStatus, raw)
	}
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("decode error body %q: %v", raw, err)
	}
	if wantMessage != "" && payload.Error != wantMessage {
		t.Fatalf("error = %q, want %q", payload.Error, wantMessage)
	}
}

func expectErrorContains(t *testing.T, resp *http.Response, wantStatus int, wantSubstring string) string {
	t.Helper()
	raw := readBody(t, resp)
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, wantStatus, raw)
	}
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("decode error body %q: %v", raw, err)
	}
	if !strings.Contains(payload.Error, wantSubstring) {
		t.Fatalf("error = %q, want substring %q", payload.Error, wantSubstring)
	}
	return payload.Error
}

func createMCPServerOK(t *testing.T, ts *apiTestServer, login loginResponse, body map[string]any) mcpServerJSON {
	t.Helper()
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/mcp-servers", body, login.CSRFToken)
	server, _ := readMCPServerResponse(t, resp, http.StatusCreated)
	return server
}

func auditEventByAction(t *testing.T, ts *apiTestServer, action string) store.AuditEvent {
	t.Helper()
	events, err := ts.db.ListAudit(context.Background(), 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	for _, event := range events {
		if event.Action == action {
			return event
		}
	}
	t.Fatalf("missing audit event %s", action)
	return store.AuditEvent{}
}

func auditDetail(t *testing.T, event store.AuditEvent) map[string]any {
	t.Helper()
	var detail map[string]any
	if err := json.Unmarshal(event.Detail, &detail); err != nil {
		t.Fatalf("decode audit detail %s: %v", event.Detail, err)
	}
	return detail
}

func detailStrings(t *testing.T, detail map[string]any, key string) []string {
	t.Helper()
	value, ok := detail[key]
	if !ok {
		t.Fatalf("audit detail missing %q: %v", key, detail)
	}
	list, ok := value.([]any)
	if !ok {
		t.Fatalf("audit detail[%q] = %T, want array: %v", key, value, detail)
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("audit detail[%q] item = %T, want string", key, item)
		}
		out = append(out, s)
	}
	return out
}

func sameStringSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	counts := make(map[string]int, len(got))
	for _, item := range got {
		counts[item]++
	}
	for _, item := range want {
		counts[item]--
		if counts[item] < 0 {
			return false
		}
	}
	return true
}

func mcpServersEqual(a, b mcpServerJSON) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Description == b.Description && a.URL == b.URL &&
		a.Enabled == b.Enabled && a.Global == b.Global && a.AutoRun == b.AutoRun &&
		reflect.DeepEqual(a.Headers, b.Headers) && reflect.DeepEqual(a.Tools, b.Tools) &&
		reflect.DeepEqual(a.Overrides, b.Overrides) &&
		a.CreatedAt.Equal(b.CreatedAt) && a.UpdatedAt.Equal(b.UpdatedAt)
}

func clusterStatesByName(states []mcpClusterServerJSON) map[string]mcpClusterServerJSON {
	out := make(map[string]mcpClusterServerJSON, len(states))
	for _, state := range states {
		out[state.Name] = state
	}
	return out
}

func makeMCPTools(serverName string, count int) []store.MCPServerTool {
	tools := make([]store.MCPServerTool, 0, count)
	for i := 0; i < count; i++ {
		tools = append(tools, store.MCPServerTool{
			Name:         fmt.Sprintf("tool-%02d", i),
			ProviderName: fmt.Sprintf("mcp_%s_tool_%02d", serverName, i),
			Description:  fmt.Sprintf("Tool %d", i),
			InputSchema:  json.RawMessage(`{"type":"object"}`),
			ReadOnly:     i%2 == 0,
		})
	}
	return tools
}

func seedMCPServer(t *testing.T, ts *apiTestServer, userID uuid.UUID, name string, enabled, global, autoRun bool, tools []store.MCPServerTool) *store.MCPServer {
	t.Helper()
	server, err := ts.db.CreateMCPServer(context.Background(), store.CreateMCPServerParams{
		Name: name, Description: name + " description",
		URL:     "https://" + name + ".example.test/mcp",
		Enabled: enabled, Global: global, AutoRun: autoRun,
		Tools: tools, CreatedBy: userID,
	})
	if err != nil {
		t.Fatalf("CreateMCPServer(%s): %v", name, err)
	}
	return server
}

func TestAdminMCPCreateListGetDelete(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	fake := newFakeMCPServer(t, []map[string]any{
		fakeMCPTool("ask_agent", "Ask the agent", true),
		fakeMCPTool("get_agent_response", "Get a response", false),
	})
	const secret = "Bearer secrettoken1234"

	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/mcp-servers", map[string]any{
		"name":        "support",
		"description": "Support assistant",
		"url":         fake.URL(),
		"headers":     []map[string]any{{"name": "Authorization", "value": secret}},
	}, login.CSRFToken)
	rawCreate := readBody(t, create)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", create.StatusCode, rawCreate)
	}
	if strings.Contains(rawCreate, "secrettoken") || strings.Contains(rawCreate, secret) {
		t.Fatalf("create response leaked the header value: %s", rawCreate)
	}
	for _, key := range []string{
		`"id"`, `"name"`, `"description"`, `"url"`, `"enabled"`, `"global"`, `"auto_run"`,
		`"headers"`, `"tools"`, `"overrides"`, `"created_at"`, `"updated_at"`,
		`"provider_name"`, `"read_only"`, `"hint"`,
	} {
		if !strings.Contains(rawCreate, key) {
			t.Fatalf("create response missing key %s: %s", key, rawCreate)
		}
	}
	if strings.Contains(rawCreate, `"overrides":null`) || strings.Contains(rawCreate, `"tools":null`) {
		t.Fatalf("create response has null arrays: %s", rawCreate)
	}
	var createdPayload struct {
		Server mcpServerJSON `json:"server"`
	}
	if err := json.Unmarshal([]byte(rawCreate), &createdPayload); err != nil {
		t.Fatalf("decode create response %q: %v", rawCreate, err)
	}
	created := createdPayload.Server
	if _, err := uuid.Parse(created.ID); err != nil {
		t.Fatalf("created id = %q: %v", created.ID, err)
	}
	if created.Name != "support" || created.Description != "Support assistant" || created.URL != fake.URL() {
		t.Fatalf("created server = %+v", created)
	}
	if !created.Enabled || created.Global || created.AutoRun {
		t.Fatalf("created defaults = enabled %v global %v auto_run %v, want true/false/false",
			created.Enabled, created.Global, created.AutoRun)
	}
	if len(created.Headers) != 1 || created.Headers[0].Name != "Authorization" {
		t.Fatalf("created headers = %+v", created.Headers)
	}
	if created.Headers[0].Hint != apiKeyHint(secret) || created.Headers[0].Hint == "" {
		t.Fatalf("header hint = %q, want %q", created.Headers[0].Hint, apiKeyHint(secret))
	}
	toolsByName := map[string]mcpToolJSON{}
	for _, tool := range created.Tools {
		toolsByName[tool.Name] = tool
	}
	ask, ok := toolsByName["ask_agent"]
	if !ok || ask.ProviderName != "mcp_support_ask_agent" || ask.Description != "Ask the agent" || !ask.ReadOnly {
		t.Fatalf("ask_agent tool = %+v (all: %+v)", ask, created.Tools)
	}
	get, ok := toolsByName["get_agent_response"]
	if !ok || get.ProviderName != "mcp_support_get_agent_response" || get.Description != "Get a response" || get.ReadOnly {
		t.Fatalf("get_agent_response tool = %+v (all: %+v)", get, created.Tools)
	}
	if len(created.Overrides) != 0 {
		t.Fatalf("created overrides = %+v", created.Overrides)
	}

	id, _ := uuid.Parse(created.ID)
	stored, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if stored.HeadersEnc == "" || strings.Contains(stored.HeadersEnc, "secrettoken") {
		t.Fatalf("stored headers are not encrypted: %q", stored.HeadersEnc)
	}
	plaintext, err := ts.cipher.Decrypt(stored.HeadersEnc)
	if err != nil {
		t.Fatalf("decrypt stored headers: %v", err)
	}
	var storedHeaders []map[string]string
	if err := json.Unmarshal(plaintext, &storedHeaders); err != nil {
		t.Fatalf("decode stored headers %q: %v", plaintext, err)
	}
	if len(storedHeaders) != 1 || storedHeaders[0]["name"] != "Authorization" || storedHeaders[0]["value"] != secret {
		t.Fatalf("stored headers = %+v", storedHeaders)
	}
	if stored.ToolsFetchedAt == nil {
		t.Fatal("tools_fetched_at was not set on create")
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/mcp-servers", nil, "")
	rawList := readBody(t, list)
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", list.StatusCode, rawList)
	}
	if strings.Contains(rawList, "secrettoken") || strings.Contains(rawList, secret) {
		t.Fatalf("list response leaked the header value: %s", rawList)
	}
	var listed struct {
		Servers []mcpServerJSON `json:"servers"`
	}
	if err := json.Unmarshal([]byte(rawList), &listed); err != nil {
		t.Fatalf("decode list response %q: %v", rawList, err)
	}
	if len(listed.Servers) != 1 || !mcpServersEqual(listed.Servers[0], created) {
		t.Fatalf("list response = %+v, want %+v", listed.Servers, created)
	}

	detail := ts.doJSON(t, http.MethodGet, "/api/v1/admin/mcp-servers/"+created.ID, nil, "")
	rawDetail := readBody(t, detail)
	if detail.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", detail.StatusCode, rawDetail)
	}
	if strings.Contains(rawDetail, "secrettoken") || strings.Contains(rawDetail, secret) {
		t.Fatalf("detail response leaked the header value: %s", rawDetail)
	}
	var detailed struct {
		Server mcpServerJSON `json:"server"`
	}
	if err := json.Unmarshal([]byte(rawDetail), &detailed); err != nil {
		t.Fatalf("decode detail response %q: %v", rawDetail, err)
	}
	if !mcpServersEqual(detailed.Server, created) {
		t.Fatalf("detail response = %+v, want %+v", detailed.Server, created)
	}

	createEvent := auditEventByAction(t, ts, "assistant.mcp_server.create")
	if createEvent.TargetType != "assistant_mcp_server" || createEvent.TargetID != created.ID {
		t.Fatalf("create audit target = %s/%s", createEvent.TargetType, createEvent.TargetID)
	}
	if strings.Contains(string(createEvent.Detail), "secrettoken") || strings.Contains(string(createEvent.Detail), secret) {
		t.Fatalf("create audit detail leaked the header value: %s", createEvent.Detail)
	}
	createDetail := auditDetail(t, createEvent)
	if createDetail["name"] != "support" || createDetail["url"] != fake.URL() ||
		createDetail["enabled"] != true || createDetail["global"] != false || createDetail["auto_run"] != false ||
		createDetail["tools"] != float64(2) || createDetail["overrides"] != float64(0) {
		t.Fatalf("create audit detail = %v", createDetail)
	}
	if names := detailStrings(t, createDetail, "header_names"); len(names) != 1 || names[0] != "Authorization" {
		t.Fatalf("create audit header_names = %v", names)
	}
	if _, ok := createDetail["headers"]; ok {
		t.Fatalf("create audit detail includes headers: %v", createDetail)
	}

	unknown := uuid.NewString()
	for _, tc := range []struct {
		method string
		path   string
		body   any
		csrf   string
	}{
		{http.MethodGet, "/api/v1/admin/mcp-servers/" + unknown, nil, ""},
		{http.MethodPut, "/api/v1/admin/mcp-servers/" + unknown, map[string]any{"name": "x", "url": "https://x.example/mcp"}, login.CSRFToken},
		{http.MethodDelete, "/api/v1/admin/mcp-servers/" + unknown, nil, login.CSRFToken},
		{http.MethodPut, "/api/v1/admin/mcp-servers/" + unknown + "/settings", map[string]any{"enabled": true, "global": false, "auto_run": false}, login.CSRFToken},
		{http.MethodPost, "/api/v1/admin/mcp-servers/" + unknown + "/refresh-tools", nil, login.CSRFToken},
	} {
		resp := ts.doJSON(t, tc.method, tc.path, tc.body, tc.csrf)
		expectErrorResp(t, resp, http.StatusNotFound, "MCP server not found")
	}

	del := ts.doJSON(t, http.MethodDelete, "/api/v1/admin/mcp-servers/"+created.ID, nil, login.CSRFToken)
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d, body = %s", del.StatusCode, readBody(t, del))
	}
	_ = del.Body.Close()
	missing := ts.doJSON(t, http.MethodGet, "/api/v1/admin/mcp-servers/"+created.ID, nil, "")
	expectErrorResp(t, missing, http.StatusNotFound, "MCP server not found")
	deleteEvent := auditEventByAction(t, ts, "assistant.mcp_server.delete")
	if deleteEvent.TargetType != "assistant_mcp_server" || deleteEvent.TargetID != created.ID {
		t.Fatalf("delete audit target = %s/%s", deleteEvent.TargetType, deleteEvent.TargetID)
	}
	if strings.Contains(string(deleteEvent.Detail), secret) {
		t.Fatalf("delete audit detail leaked the header value: %s", deleteEvent.Detail)
	}
	deleteDetail := auditDetail(t, deleteEvent)
	if deleteDetail["name"] != "support" || deleteDetail["tools"] != float64(2) {
		t.Fatalf("delete audit detail = %v", deleteDetail)
	}

	hash, err := ts.server.hasher.Hash("member-password-123")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if _, err := ts.db.CreateUser(ctx, store.CreateUserParams{
		Email: "mcp-member@example.com", PasswordHash: &hash,
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	loginResp, member := ts.login(t, "mcp-member@example.com", "member-password-123")
	_ = loginResp.Body.Close()
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/admin/mcp-servers"},
		{http.MethodPost, "/api/v1/admin/mcp-servers"},
		{http.MethodPost, "/api/v1/admin/mcp-servers/test"},
		{http.MethodGet, "/api/v1/admin/mcp-servers/" + uuid.NewString()},
		{http.MethodPut, "/api/v1/admin/mcp-servers/" + uuid.NewString()},
		{http.MethodDelete, "/api/v1/admin/mcp-servers/" + uuid.NewString()},
		{http.MethodPut, "/api/v1/admin/mcp-servers/" + uuid.NewString() + "/settings"},
		{http.MethodPost, "/api/v1/admin/mcp-servers/" + uuid.NewString() + "/refresh-tools"},
		{http.MethodGet, "/api/v1/admin/clusters/" + uuid.NewString() + "/mcp-servers"},
		{http.MethodPut, "/api/v1/admin/clusters/" + uuid.NewString() + "/mcp-servers"},
	} {
		resp := ts.doJSON(t, tc.method, tc.path, map[string]any{}, member.CSRFToken)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s status = %d, want 403", tc.method, tc.path, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
}

func TestAdminMCPValidation(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	fake := newFakeMCPServer(t, []map[string]any{fakeMCPTool("ask_agent", "Ask", false)})
	post := func(body map[string]any) *http.Response {
		return ts.doJSON(t, http.MethodPost, "/api/v1/admin/mcp-servers", body, login.CSRFToken)
	}
	headerBody := func(headers []map[string]any) map[string]any {
		return map[string]any{"name": "valid-name", "url": fake.URL(), "headers": headers}
	}

	for _, name := range []string{"UPPER", "a--b", strings.Repeat("a", 33), "", "-leading", "trailing-"} {
		expectErrorResp(t, post(map[string]any{"name": name, "url": fake.URL()}),
			http.StatusBadRequest, "mcp server name is invalid")
	}
	expectErrorResp(t, post(map[string]any{
		"name": "valid-name", "url": fake.URL(), "description": strings.Repeat("é", 201),
	}), http.StatusBadRequest, "description is too long (max 200 characters)")
	for _, rawURL := range []string{"http://example.com/mcp", "ftp://example.com/mcp", "", "not-a-url"} {
		expectErrorResp(t, post(map[string]any{"name": "valid-name", "url": rawURL}),
			http.StatusBadRequest, "url must be an https URL")
	}
	expectErrorResp(t, post(headerBody([]map[string]any{{"name": "Bad Header", "value": "v"}})),
		http.StatusBadRequest, "header name is invalid")
	expectErrorResp(t, post(headerBody([]map[string]any{{"name": strings.Repeat("A", 65), "value": "v"}})),
		http.StatusBadRequest, "header name is invalid")
	many := make([]map[string]any, 0, 21)
	for i := 0; i < 21; i++ {
		many = append(many, map[string]any{"name": fmt.Sprintf("X-Header-%d", i), "value": "v"})
	}
	expectErrorResp(t, post(headerBody(many)), http.StatusBadRequest, "too many headers (max 20)")
	expectErrorResp(t, post(headerBody([]map[string]any{
		{"name": "Authorization", "value": "a"}, {"name": "authorization", "value": "b"},
	})), http.StatusBadRequest, "duplicate header name: authorization")
	expectErrorResp(t, post(headerBody([]map[string]any{
		{"name": "Authorization", "value": strings.Repeat("x", 4*1024+1)},
	})), http.StatusBadRequest, "header value is too long (max 4 KiB)")
	expectErrorResp(t, post(headerBody([]map[string]any{{"name": "Authorization", "value": ""}})),
		http.StatusBadRequest, "header value is required for Authorization")

	if got := len(fake.Requests()); got != 0 {
		t.Fatalf("validation failures reached the MCP server (%d requests)", got)
	}

	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	unreachable := post(map[string]any{
		"name": "unreachable", "url": deadURL,
		"headers": []map[string]any{{"name": "Authorization", "value": "unreachable-secret-token-1234"}},
	})
	rawUnreachable := readBody(t, unreachable)
	if unreachable.StatusCode != http.StatusBadRequest {
		t.Fatalf("unreachable status = %d, body = %s", unreachable.StatusCode, rawUnreachable)
	}
	var unreachableErr struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(rawUnreachable), &unreachableErr); err != nil {
		t.Fatalf("decode unreachable error %q: %v", rawUnreachable, err)
	}
	if !strings.HasPrefix(unreachableErr.Error, "could not connect to the MCP server: ") {
		t.Fatalf("unreachable error = %q", unreachableErr.Error)
	}
	if strings.Contains(rawUnreachable, "unreachable-secret-token-1234") {
		t.Fatalf("unreachable error leaked the header value: %s", rawUnreachable)
	}
	servers, err := ts.db.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(servers) != 0 {
		t.Fatalf("failed create left %d server rows", len(servers))
	}

	// Loopback http is accepted; 200 runes of multibyte description is accepted.
	okBody := map[string]any{
		"name": "loopback-ok", "description": strings.Repeat("é", 200), "url": fake.URL(),
	}
	okResp := post(okBody)
	if okResp.StatusCode != http.StatusCreated {
		t.Fatalf("loopback create status = %d, body = %s", okResp.StatusCode, readBody(t, okResp))
	}
	rawOK := readBody(t, okResp)
	var okPayload struct {
		Server mcpServerJSON `json:"server"`
	}
	if err := json.Unmarshal([]byte(rawOK), &okPayload); err != nil {
		t.Fatalf("decode loopback create response %q: %v", rawOK, err)
	}
	if okPayload.Server.Description != strings.Repeat("é", 200) {
		t.Fatalf("create response description = %q, want 200 runes", okPayload.Server.Description)
	}
	dup := post(okBody)
	expectErrorResp(t, dup, http.StatusConflict, "MCP server name already exists")
}

func TestAdminMCPEncryptionNotConfigured(t *testing.T) {
	ts := newTestServer(t, nil)
	login := loginAdmin(t, ts)
	ctx := context.Background()

	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/mcp-servers", map[string]any{
		"name": "support", "url": "http://127.0.0.1:9/mcp",
	}, login.CSRFToken)
	expectErrorResp(t, create, http.StatusServiceUnavailable, "encryption is not configured")

	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	seeded, err := ts.db.CreateMCPServer(ctx, store.CreateMCPServerParams{
		Name: "seeded", URL: "http://127.0.0.1:9/mcp", HeadersEnc: "v1:not-real",
		Enabled: true, Tools: []store.MCPServerTool{}, CreatedBy: admin.ID,
	})
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	put := ts.doJSON(t, http.MethodPut, "/api/v1/admin/mcp-servers/"+seeded.ID.String(), map[string]any{
		"name": "seeded", "url": "http://127.0.0.1:9/mcp",
		"headers": []map[string]any{{"name": "Authorization", "value": "token-1234"}},
	}, login.CSRFToken)
	expectErrorResp(t, put, http.StatusServiceUnavailable, "encryption is not configured")

	testResp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/mcp-servers/test", map[string]any{
		"id": seeded.ID.String(), "url": "http://127.0.0.1:9/mcp",
	}, login.CSRFToken)
	expectErrorResp(t, testResp, http.StatusServiceUnavailable, "encryption is not configured")
}

func TestAdminMCPConnectionUpdateHeaderSemantics(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	const original = "Bearer secrettoken1234"
	const rotated = "Bearer rotatedtoken9876"
	fake := newFakeMCPServer(t, []map[string]any{fakeMCPTool("ask_agent", "Ask the agent", true)})
	created := createMCPServerOK(t, ts, login, map[string]any{
		"name": "support", "url": fake.URL(),
		"headers": []map[string]any{{"name": "Authorization", "value": original}},
	})
	if got := fake.LastHeader("Authorization"); got != original {
		t.Fatalf("discovery header = %q, want the configured value", got)
	}
	id, _ := uuid.Parse(created.ID)
	path := "/api/v1/admin/mcp-servers/" + created.ID

	decryptStored := func() (string, []map[string]string) {
		stored, err := ts.db.GetMCPServer(ctx, id)
		if err != nil {
			t.Fatalf("GetMCPServer: %v", err)
		}
		if stored.HeadersEnc == "" {
			return stored.HeadersEnc, []map[string]string{}
		}
		plaintext, err := ts.cipher.Decrypt(stored.HeadersEnc)
		if err != nil {
			t.Fatalf("decrypt stored headers: %v", err)
		}
		var headers []map[string]string
		if err := json.Unmarshal(plaintext, &headers); err != nil {
			t.Fatalf("decode stored headers %q: %v", plaintext, err)
		}
		return stored.HeadersEnc, headers
	}

	// Same header name (case-insensitive) with an empty value keeps the stored value.
	fake.ResetRequests()
	put := ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "description": "updated description", "url": fake.URL(),
		"headers": []map[string]any{{"name": "authorization", "value": ""}},
	}, login.CSRFToken)
	updated, raw := readMCPServerResponse(t, put, http.StatusOK)
	if strings.Contains(raw, "secrettoken") || strings.Contains(raw, original) {
		t.Fatalf("update response leaked the header value: %s", raw)
	}
	if updated.Description != "updated description" {
		t.Fatalf("updated description = %q", updated.Description)
	}
	if len(updated.Headers) != 1 || updated.Headers[0].Hint != apiKeyHint(original) {
		t.Fatalf("updated headers = %+v, want hint %q", updated.Headers, apiKeyHint(original))
	}
	if got := fake.LastHeader("Authorization"); got != original {
		t.Fatalf("discovery after empty-value update sent %q, want the stored value", got)
	}
	if _, headers := decryptStored(); len(headers) != 1 || headers[0]["value"] != original {
		t.Fatalf("stored headers after empty-value update = %+v", headers)
	}
	updateEvent := auditEventByAction(t, ts, "assistant.mcp_server.update")
	if updateEvent.TargetType != "assistant_mcp_server" || updateEvent.TargetID != created.ID {
		t.Fatalf("update audit target = %s/%s", updateEvent.TargetType, updateEvent.TargetID)
	}
	if strings.Contains(string(updateEvent.Detail), "secrettoken") || strings.Contains(string(updateEvent.Detail), original) {
		t.Fatalf("update audit detail leaked the header value: %s", updateEvent.Detail)
	}
	updateDetail := auditDetail(t, updateEvent)
	if updateDetail["name"] != "support" || updateDetail["tools"] != float64(1) {
		t.Fatalf("update audit detail = %v", updateDetail)
	}
	if names := detailStrings(t, updateDetail, "header_names"); len(names) != 1 || names[0] != "Authorization" {
		t.Fatalf("update audit header_names = %v", names)
	}

	// A new value replaces the stored one.
	fake.ResetRequests()
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "description": "updated description", "url": fake.URL(),
		"headers": []map[string]any{{"name": "Authorization", "value": rotated}},
	}, login.CSRFToken)
	updated, raw = readMCPServerResponse(t, put, http.StatusOK)
	if strings.Contains(raw, "rotatedtoken") || strings.Contains(raw, rotated) {
		t.Fatalf("update response leaked the new header value: %s", raw)
	}
	if len(updated.Headers) != 1 || updated.Headers[0].Hint != apiKeyHint(rotated) {
		t.Fatalf("updated headers = %+v, want hint %q", updated.Headers, apiKeyHint(rotated))
	}
	if got := fake.LastHeader("Authorization"); got != rotated {
		t.Fatalf("discovery after rotation sent %q, want the new value", got)
	}
	if _, headers := decryptStored(); len(headers) != 1 || headers[0]["value"] != rotated {
		t.Fatalf("stored headers after rotation = %+v", headers)
	}

	// Omitting the header removes it.
	fake.ResetRequests()
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "description": "updated description", "url": fake.URL(),
	}, login.CSRFToken)
	updated, _ = readMCPServerResponse(t, put, http.StatusOK)
	if len(updated.Headers) != 0 {
		t.Fatalf("headers after removal = %+v", updated.Headers)
	}
	requests := fake.Requests()
	if len(requests) == 0 {
		t.Fatal("connection update did not contact the MCP server")
	}
	for _, req := range requests {
		if got := req.Header.Get("Authorization"); got != "" {
			t.Fatalf("removed header was still sent: %q", got)
		}
	}
	if _, headers := decryptStored(); len(headers) != 0 {
		t.Fatalf("stored headers after removal = %+v", headers)
	}

	// A new header name with an empty value is rejected.
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "url": fake.URL(),
		"headers": []map[string]any{{"name": "X-New", "value": ""}},
	}, login.CSRFToken)
	expectErrorResp(t, put, http.StatusBadRequest, "header value is required for X-New")
	if _, headers := decryptStored(); len(headers) != 0 {
		t.Fatalf("rejected update changed stored headers: %+v", headers)
	}

	// Restore a header for the failure checks.
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "description": "updated description", "url": fake.URL(),
		"headers": []map[string]any{{"name": "Authorization", "value": original}},
	}, login.CSRFToken)
	_, _ = readMCPServerResponse(t, put, http.StatusOK)

	// A short value still returns the header name, with an empty hint.
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "description": "updated description", "url": fake.URL(),
		"headers": []map[string]any{{"name": "X-Short", "value": "abc"}},
	}, login.CSRFToken)
	updated, raw = readMCPServerResponse(t, put, http.StatusOK)
	if len(updated.Headers) != 1 || updated.Headers[0].Name != "X-Short" || updated.Headers[0].Hint != "" {
		t.Fatalf("short header response = %+v, want name X-Short and empty hint", updated.Headers)
	}
	if strings.Contains(raw, `"abc"`) {
		t.Fatalf("short header response leaked the value: %s", raw)
	}
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "description": "updated description", "url": fake.URL(),
		"headers": []map[string]any{{"name": "Authorization", "value": original}},
	}, login.CSRFToken)
	_, _ = readMCPServerResponse(t, put, http.StatusOK)

	// Renaming to an existing server name is a conflict.
	_ = createMCPServerOK(t, ts, login, map[string]any{"name": "alpha", "url": fake.URL()})
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "alpha", "description": "should not save", "url": fake.URL(),
		"headers": []map[string]any{{"name": "Authorization", "value": original}},
	}, login.CSRFToken)
	expectErrorResp(t, put, http.StatusConflict, "MCP server name already exists")
	storedRow, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if storedRow.Name != "support" || storedRow.Description != "updated description" {
		t.Fatalf("conflicting rename changed the row: %+v", storedRow)
	}

	// A discovery failure leaves the row unchanged and scrubs the header value.
	beforeFailed, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	fake.SetFailure(http.StatusInternalServerError, "upstream exploded "+original)
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "description": "should not save", "url": fake.URL(),
		"headers": []map[string]any{{"name": "Authorization", "value": original}},
	}, login.CSRFToken)
	rawFailed := readBody(t, put)
	if put.StatusCode != http.StatusBadRequest {
		t.Fatalf("discovery failure status = %d, body = %s", put.StatusCode, rawFailed)
	}
	var failedErr struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(rawFailed), &failedErr); err != nil {
		t.Fatalf("decode failure body %q: %v", rawFailed, err)
	}
	if !strings.HasPrefix(failedErr.Error, "could not connect to the MCP server: ") {
		t.Fatalf("discovery failure error = %q", failedErr.Error)
	}
	if strings.Contains(rawFailed, "secrettoken") || strings.Contains(rawFailed, original) {
		t.Fatalf("discovery failure leaked the header value: %s", rawFailed)
	}
	if !strings.Contains(rawFailed, "[redacted]") {
		t.Fatalf("discovery failure did not scrub the header value: %s", rawFailed)
	}
	fake.ClearFailure()
	afterFailed, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if afterFailed.Name != beforeFailed.Name || afterFailed.Description != beforeFailed.Description ||
		afterFailed.URL != beforeFailed.URL || afterFailed.HeadersEnc != beforeFailed.HeadersEnc ||
		len(afterFailed.Tools) != len(beforeFailed.Tools) || !afterFailed.UpdatedAt.Equal(beforeFailed.UpdatedAt) {
		t.Fatalf("failed connection update changed the row: before %+v after %+v", beforeFailed, afterFailed)
	}

	// A connection update that pushes a cluster over the 64-tool cap is rejected.
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "mcp-cap-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	seedMCPServer(t, ts, admin.ID, "huge", true, true, false, makeMCPTools("huge", 63))
	pick := ts.doJSON(t, http.MethodPut, "/api/v1/admin/clusters/"+cluster.ID.String()+"/mcp-servers",
		map[string]any{"servers": []map[string]any{{"id": created.ID, "included": true}}}, login.CSRFToken)
	if pick.StatusCode != http.StatusOK {
		t.Fatalf("pick status = %d, body = %s", pick.StatusCode, readBody(t, pick))
	}
	_ = pick.Body.Close()
	beforeCap, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	fake.SetTools([]map[string]any{
		fakeMCPTool("ask_agent", "Ask the agent", true),
		fakeMCPTool("ask_two", "Second tool", false),
	})
	put = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"name": "support", "description": "should not save cap", "url": fake.URL(),
		"headers": []map[string]any{{"name": "Authorization", "value": original}},
	}, login.CSRFToken)
	capErrText := expectErrorContains(t, put, http.StatusBadRequest, "mcp-cap-cluster")
	if !strings.Contains(capErrText, "maximum is 64") || !strings.Contains(capErrText, "65") {
		t.Fatalf("cap error = %q", capErrText)
	}
	afterCap, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if afterCap.Name != beforeCap.Name || afterCap.Description != beforeCap.Description ||
		afterCap.URL != beforeCap.URL || afterCap.HeadersEnc != beforeCap.HeadersEnc ||
		len(afterCap.Tools) != len(beforeCap.Tools) || !afterCap.UpdatedAt.Equal(beforeCap.UpdatedAt) {
		t.Fatalf("cap-rejected update changed the row: before %+v after %+v", beforeCap, afterCap)
	}
}

func TestAdminMCPSettingsAndCap(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	fake := newFakeMCPServer(t, []map[string]any{fakeMCPTool("ask_agent", "Ask the agent", true)})
	created := createMCPServerOK(t, ts, login, map[string]any{"name": "toggle", "url": fake.URL()})
	if !created.Enabled || created.Global || created.AutoRun {
		t.Fatalf("defaults = %+v", created)
	}
	path := "/api/v1/admin/mcp-servers/" + created.ID + "/settings"

	for _, body := range []map[string]any{
		{"global": true, "auto_run": true},
		{"enabled": true, "auto_run": true},
		{"enabled": true, "global": true},
		{},
	} {
		resp := ts.doJSON(t, http.MethodPut, path, body, login.CSRFToken)
		expectErrorResp(t, resp, http.StatusBadRequest, "enabled, global and auto_run are required")
	}

	resp := ts.doJSON(t, http.MethodPut, path, map[string]any{
		"enabled": true, "global": true, "auto_run": true,
	}, login.CSRFToken)
	updated, _ := readMCPServerResponse(t, resp, http.StatusOK)
	if !updated.Enabled || !updated.Global || !updated.AutoRun {
		t.Fatalf("settings all true = %+v", updated)
	}
	resp = ts.doJSON(t, http.MethodPut, path, map[string]any{
		"enabled": false, "global": false, "auto_run": false,
	}, login.CSRFToken)
	updated, _ = readMCPServerResponse(t, resp, http.StatusOK)
	if updated.Enabled || updated.Global || updated.AutoRun {
		t.Fatalf("settings all false = %+v", updated)
	}
	event := auditEventByAction(t, ts, "assistant.mcp_server.settings")
	detail := auditDetail(t, event)
	if detail["name"] != "toggle" || detail["enabled"] != false || detail["global"] != false || detail["auto_run"] != false {
		t.Fatalf("settings audit detail = %v", detail)
	}
	unknown := ts.doJSON(t, http.MethodPut, "/api/v1/admin/mcp-servers/"+uuid.NewString()+"/settings",
		map[string]any{"enabled": true, "global": false, "auto_run": false}, login.CSRFToken)
	expectErrorResp(t, unknown, http.StatusNotFound, "MCP server not found")

	// Cap: a cluster already at 64 effective tools rejects switching Global on.
	if _, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "mcp-cap-cluster", AccessMode: store.AccessModeDirect,
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	seedMCPServer(t, ts, admin.ID, "full", true, true, false, makeMCPTools("full", 64))
	extra := seedMCPServer(t, ts, admin.ID, "extra", true, false, false, makeMCPTools("extra", 1))
	capResp := ts.doJSON(t, http.MethodPut, "/api/v1/admin/mcp-servers/"+extra.ID.String()+"/settings",
		map[string]any{"enabled": true, "global": true, "auto_run": true}, login.CSRFToken)
	capErrText := expectErrorContains(t, capResp, http.StatusBadRequest, "mcp-cap-cluster")
	if capErrText != "mcp-cap-cluster would have 65 effective MCP tools; the maximum is 64" {
		t.Fatalf("cap error = %q", capErrText)
	}
	get := ts.doJSON(t, http.MethodGet, "/api/v1/admin/mcp-servers/"+extra.ID.String(), nil, "")
	unchanged, _ := readMCPServerResponse(t, get, http.StatusOK)
	if !unchanged.Enabled || unchanged.Global || unchanged.AutoRun {
		t.Fatalf("cap-rejected settings changed the server: %+v", unchanged)
	}
}

func TestAdminMCPRefreshAndTestConnection(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	const secret = "Bearer refreshsecret1234"
	fake := newFakeMCPServer(t, []map[string]any{
		fakeMCPTool("ask_agent", "Ask the agent", true),
		fakeMCPTool("get_agent_response", "Get a response", false),
	})
	created := createMCPServerOK(t, ts, login, map[string]any{
		"name": "support", "description": "Support", "url": fake.URL(),
		"headers":  []map[string]any{{"name": "Authorization", "value": secret}},
		"auto_run": true,
	})
	if !created.Enabled || created.Global || !created.AutoRun {
		t.Fatalf("created = %+v", created)
	}
	id, _ := uuid.Parse(created.ID)
	if _, err := ts.db.Pool.Exec(ctx,
		`UPDATE assistant_mcp_servers SET tools_fetched_at = now() - interval '1 hour' WHERE id = $1`, id); err != nil {
		t.Fatalf("age tools_fetched_at: %v", err)
	}
	before, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	refreshPath := "/api/v1/admin/mcp-servers/" + created.ID + "/refresh-tools"

	fake.ResetRequests()
	fake.SetTools([]map[string]any{
		fakeMCPTool("ask_agent", "Ask the agent", true),
		fakeMCPTool("get_agent_response", "Get a response", false),
		fakeMCPTool("cancel_agent", "Cancel the work", false),
	})
	refresh := ts.doJSON(t, http.MethodPost, refreshPath, nil, login.CSRFToken)
	refreshed, rawRefresh := readMCPServerResponse(t, refresh, http.StatusOK)
	if strings.Contains(rawRefresh, "refreshsecret") || strings.Contains(rawRefresh, secret) {
		t.Fatalf("refresh response leaked the header value: %s", rawRefresh)
	}
	if len(refreshed.Tools) != 3 {
		t.Fatalf("refreshed tools = %+v", refreshed.Tools)
	}
	foundCancel := false
	for _, tool := range refreshed.Tools {
		if tool.Name == "cancel_agent" {
			foundCancel = tool.ProviderName == "mcp_support_cancel_agent" && tool.Description == "Cancel the work"
		}
	}
	if !foundCancel {
		t.Fatalf("refreshed tools missing cancel_agent: %+v", refreshed.Tools)
	}
	if got := fake.LastHeader("Authorization"); got != secret {
		t.Fatalf("refresh discovery header = %q, want the stored value", got)
	}
	if refreshed.Name != "support" || refreshed.Description != "Support" || refreshed.URL != fake.URL() ||
		!refreshed.Enabled || refreshed.Global || !refreshed.AutoRun {
		t.Fatalf("refresh changed connection fields: %+v", refreshed)
	}
	if len(refreshed.Headers) != 1 || refreshed.Headers[0].Name != "Authorization" ||
		refreshed.Headers[0].Hint != apiKeyHint(secret) {
		t.Fatalf("refresh changed headers: %+v", refreshed.Headers)
	}
	after, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if before.ToolsFetchedAt == nil || after.ToolsFetchedAt == nil || !after.ToolsFetchedAt.After(*before.ToolsFetchedAt) {
		t.Fatalf("tools_fetched_at did not advance: before %v after %v", before.ToolsFetchedAt, after.ToolsFetchedAt)
	}
	if len(after.Tools) != 3 {
		t.Fatalf("stored tools after refresh = %+v", after.Tools)
	}
	refreshEvent := auditEventByAction(t, ts, "assistant.mcp_server.refresh")
	if refreshEvent.TargetType != "assistant_mcp_server" || refreshEvent.TargetID != created.ID {
		t.Fatalf("refresh audit target = %s/%s", refreshEvent.TargetType, refreshEvent.TargetID)
	}
	if strings.Contains(string(refreshEvent.Detail), secret) {
		t.Fatalf("refresh audit detail leaked the header value: %s", refreshEvent.Detail)
	}
	refreshDetail := auditDetail(t, refreshEvent)
	if refreshDetail["tools"] != float64(3) || refreshDetail["name"] != "support" || refreshDetail["auto_run"] != true {
		t.Fatalf("refresh audit detail = %v", refreshDetail)
	}
	if names := detailStrings(t, refreshDetail, "header_names"); len(names) != 1 || names[0] != "Authorization" {
		t.Fatalf("refresh audit header_names = %v", names)
	}

	// A discovery failure leaves the cache unchanged and scrubs the header value.
	beforeFailure, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	fake.SetFailure(http.StatusInternalServerError, "refresh exploded "+secret)
	fail := ts.doJSON(t, http.MethodPost, refreshPath, nil, login.CSRFToken)
	rawFail := readBody(t, fail)
	if fail.StatusCode != http.StatusBadRequest {
		t.Fatalf("refresh failure status = %d, body = %s", fail.StatusCode, rawFail)
	}
	var failErr struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(rawFail), &failErr); err != nil {
		t.Fatalf("decode refresh failure %q: %v", rawFail, err)
	}
	if !strings.HasPrefix(failErr.Error, "could not connect to the MCP server: ") {
		t.Fatalf("refresh failure error = %q", failErr.Error)
	}
	if strings.Contains(rawFail, "refreshsecret") || strings.Contains(rawFail, secret) {
		t.Fatalf("refresh failure leaked the header value: %s", rawFail)
	}
	if !strings.Contains(rawFail, "[redacted]") {
		t.Fatalf("refresh failure did not scrub the header value: %s", rawFail)
	}
	fake.ClearFailure()
	afterFailure, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if len(afterFailure.Tools) != len(beforeFailure.Tools) ||
		!afterFailure.ToolsFetchedAt.Equal(*beforeFailure.ToolsFetchedAt) {
		t.Fatalf("failed refresh changed the cache: before %+v after %+v", beforeFailure, afterFailure)
	}

	// A refresh that pushes a cluster over the cap is rejected.
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "refresh-cap", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	seedMCPServer(t, ts, admin.ID, "bulk", true, true, false, makeMCPTools("bulk", 61))
	pick := ts.doJSON(t, http.MethodPut, "/api/v1/admin/clusters/"+cluster.ID.String()+"/mcp-servers",
		map[string]any{"servers": []map[string]any{{"id": created.ID, "included": true}}}, login.CSRFToken)
	if pick.StatusCode != http.StatusOK {
		t.Fatalf("pick status = %d, body = %s", pick.StatusCode, readBody(t, pick))
	}
	_ = pick.Body.Close()
	beforeCap, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	fake.SetTools([]map[string]any{
		fakeMCPTool("ask_agent", "Ask the agent", true),
		fakeMCPTool("get_agent_response", "Get a response", false),
		fakeMCPTool("cancel_agent", "Cancel the work", false),
		fakeMCPTool("extra_tool", "Extra", true),
	})
	capResp := ts.doJSON(t, http.MethodPost, refreshPath, nil, login.CSRFToken)
	capErrText := expectErrorContains(t, capResp, http.StatusBadRequest, "refresh-cap")
	if !strings.Contains(capErrText, "maximum is 64") {
		t.Fatalf("refresh cap error = %q", capErrText)
	}
	afterCap, err := ts.db.GetMCPServer(ctx, id)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if len(afterCap.Tools) != 3 || !afterCap.ToolsFetchedAt.Equal(*beforeCap.ToolsFetchedAt) {
		t.Fatalf("cap-rejected refresh changed the cache: before %+v after %+v", beforeCap, afterCap)
	}

	testPath := "/api/v1/admin/mcp-servers/test"

	// Test connection with an id and no headers reuses the stored headers.
	fake.ResetRequests()
	resp := ts.doJSON(t, http.MethodPost, testPath, map[string]any{
		"id": created.ID, "url": fake.URL(),
	}, login.CSRFToken)
	rawTest := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("test connection status = %d, body = %s", resp.StatusCode, rawTest)
	}
	if strings.Contains(rawTest, "refreshsecret") || strings.Contains(rawTest, secret) {
		t.Fatalf("test connection response leaked the header value: %s", rawTest)
	}
	var tested struct {
		Tools []mcpToolJSON `json:"tools"`
	}
	if err := json.Unmarshal([]byte(rawTest), &tested); err != nil {
		t.Fatalf("decode test connection response %q: %v", rawTest, err)
	}
	if len(tested.Tools) != 4 {
		t.Fatalf("test connection tools = %+v", tested.Tools)
	}
	toolByName := map[string]mcpToolJSON{}
	for _, tool := range tested.Tools {
		toolByName[tool.Name] = tool
	}
	if ask := toolByName["ask_agent"]; ask.ProviderName != "mcp_support_ask_agent" || !ask.ReadOnly {
		t.Fatalf("test connection ask_agent = %+v", ask)
	}
	if got := fake.LastHeader("Authorization"); got != secret {
		t.Fatalf("test connection sent header %q, want stored value", got)
	}

	// Explicit header list with an empty value reuses the stored value for that name.
	fake.ResetRequests()
	resp = ts.doJSON(t, http.MethodPost, testPath, map[string]any{
		"id": created.ID, "url": fake.URL(),
		"headers": []map[string]any{{"name": "Authorization", "value": ""}},
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("test connection with empty header value status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	_ = resp.Body.Close()
	if got := fake.LastHeader("Authorization"); got != secret {
		t.Fatalf("test connection with empty header value sent %q, want stored value", got)
	}

	// An unsaved URL with an explicit header works and creates no server row.
	other := newFakeMCPServer(t, []map[string]any{fakeMCPTool("ping", "Ping", true)})
	const unsavedSecret = "unsaved-secret-key-1234"
	resp = ts.doJSON(t, http.MethodPost, testPath, map[string]any{
		"url":     other.URL(),
		"headers": []map[string]any{{"name": "X-Api-Key", "value": unsavedSecret}},
	}, login.CSRFToken)
	rawUnsaved := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unsaved test connection status = %d, body = %s", resp.StatusCode, rawUnsaved)
	}
	if strings.Contains(rawUnsaved, unsavedSecret) {
		t.Fatalf("unsaved test connection leaked the header value: %s", rawUnsaved)
	}
	var unsaved struct {
		Tools []mcpToolJSON `json:"tools"`
	}
	if err := json.Unmarshal([]byte(rawUnsaved), &unsaved); err != nil {
		t.Fatalf("decode unsaved test response %q: %v", rawUnsaved, err)
	}
	if len(unsaved.Tools) != 1 || unsaved.Tools[0].Name != "ping" || !unsaved.Tools[0].ReadOnly {
		t.Fatalf("unsaved test tools = %+v", unsaved.Tools)
	}
	if got := other.LastHeader("X-Api-Key"); got != unsavedSecret {
		t.Fatalf("unsaved test connection sent header %q", got)
	}
	servers, err := ts.db.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("test connection created a server row: %d servers", len(servers))
	}

	// Failure is a 400 with the scrubbed connection error.
	other.SetFailure(http.StatusInternalServerError, "test exploded "+unsavedSecret)
	resp = ts.doJSON(t, http.MethodPost, testPath, map[string]any{
		"url":     other.URL(),
		"headers": []map[string]any{{"name": "X-Api-Key", "value": unsavedSecret}},
	}, login.CSRFToken)
	rawFailTest := readBody(t, resp)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("failed test connection status = %d, body = %s", resp.StatusCode, rawFailTest)
	}
	var failTestErr struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(rawFailTest), &failTestErr); err != nil {
		t.Fatalf("decode test failure %q: %v", rawFailTest, err)
	}
	if !strings.HasPrefix(failTestErr.Error, "could not connect to the MCP server: ") {
		t.Fatalf("test connection error = %q", failTestErr.Error)
	}
	if strings.Contains(rawFailTest, unsavedSecret) {
		t.Fatalf("test connection failure leaked the header value: %s", rawFailTest)
	}
	if !strings.Contains(rawFailTest, "[redacted]") {
		t.Fatalf("test connection failure did not scrub the header value: %s", rawFailTest)
	}
	other.ClearFailure()

	unknownID := ts.doJSON(t, http.MethodPost, testPath, map[string]any{
		"id": uuid.NewString(), "url": fake.URL(),
	}, login.CSRFToken)
	expectErrorResp(t, unknownID, http.StatusNotFound, "MCP server not found")
	badID := ts.doJSON(t, http.MethodPost, testPath, map[string]any{
		"id": "not-a-uuid", "url": fake.URL(),
	}, login.CSRFToken)
	expectErrorResp(t, badID, http.StatusBadRequest, "invalid mcp_server_id")
	badURL := ts.doJSON(t, http.MethodPost, testPath, map[string]any{
		"url": "http://example.com/mcp",
	}, login.CSRFToken)
	expectErrorResp(t, badURL, http.StatusBadRequest, "url must be an https URL")
}

func TestAdminClusterMCPServers(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	prod, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "mcp-prod", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	alpha := seedMCPServer(t, ts, admin.ID, "alpha", true, true, false, makeMCPTools("alpha", 2))
	beta := seedMCPServer(t, ts, admin.ID, "beta", true, false, true, makeMCPTools("beta", 1))
	gamma := seedMCPServer(t, ts, admin.ID, "gamma", true, false, false, makeMCPTools("gamma", 1))

	path := "/api/v1/admin/clusters/" + prod.ID.String() + "/mcp-servers"
	get := ts.doJSON(t, http.MethodGet, path, nil, "")
	rawGet := readBody(t, get)
	if get.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", get.StatusCode, rawGet)
	}
	for _, key := range []string{
		`"id"`, `"name"`, `"description"`, `"enabled"`, `"global"`, `"auto_run"`,
		`"tool_count"`, `"effective"`, `"overridden"`,
	} {
		if !strings.Contains(rawGet, key) {
			t.Fatalf("cluster MCP response missing key %s: %s", key, rawGet)
		}
	}
	var initial struct {
		Servers []mcpClusterServerJSON `json:"servers"`
	}
	if err := json.Unmarshal([]byte(rawGet), &initial); err != nil {
		t.Fatalf("decode cluster MCP response %q: %v", rawGet, err)
	}
	if len(initial.Servers) != 3 {
		t.Fatalf("cluster servers = %+v", initial.Servers)
	}
	states := clusterStatesByName(initial.Servers)
	if got := states["alpha"]; got.ID != alpha.ID.String() || got.Name != "alpha" ||
		got.Description != alpha.Description || !got.Enabled || !got.Global || got.AutoRun ||
		got.ToolCount != 2 || !got.Effective || got.Overridden {
		t.Fatalf("alpha initial state = %+v", got)
	}
	if got := states["beta"]; got.ID != beta.ID.String() || !got.Enabled || got.Global || !got.AutoRun ||
		got.ToolCount != 1 || got.Effective || got.Overridden {
		t.Fatalf("beta initial state = %+v", got)
	}
	if got := states["gamma"]; !got.Enabled || got.Global || got.ToolCount != 1 || got.Effective || got.Overridden {
		t.Fatalf("gamma initial state = %+v", got)
	}

	putBody := func(entries ...map[string]any) map[string]any {
		return map[string]any{"servers": entries}
	}
	put := ts.doJSON(t, http.MethodPut, path, putBody(
		map[string]any{"id": alpha.ID.String(), "included": false},
		map[string]any{"id": beta.ID.String(), "included": true},
		map[string]any{"id": gamma.ID.String(), "included": true},
	), login.CSRFToken)
	updated, _ := decodeClusterMCPResponse(t, put, http.StatusOK)
	states = clusterStatesByName(updated)
	if got := states["alpha"]; !got.Global || got.Effective || !got.Overridden {
		t.Fatalf("alpha after off override = %+v", got)
	}
	if got := states["beta"]; got.Global || !got.Effective || !got.Overridden {
		t.Fatalf("beta after pick = %+v", got)
	}
	if got := states["gamma"]; !got.Effective || !got.Overridden {
		t.Fatalf("gamma after pick = %+v", got)
	}

	event := auditEventByAction(t, ts, "assistant.cluster.mcp.update")
	if event.TargetType != "cluster" || event.TargetID != prod.ID.String() {
		t.Fatalf("cluster audit target = %s/%s", event.TargetType, event.TargetID)
	}
	detail := auditDetail(t, event)
	if on := detailStrings(t, detail, "servers"); !sameStringSet(on, []string{"beta", "gamma"}) {
		t.Fatalf("audit servers = %v, want beta and gamma", on)
	}
	if off := detailStrings(t, detail, "off"); !sameStringSet(off, []string{"alpha"}) {
		t.Fatalf("audit off = %v, want alpha", off)
	}

	// Disabled servers cannot be changed from Configure MCP and keep their rows.
	settings := ts.doJSON(t, http.MethodPut, "/api/v1/admin/mcp-servers/"+gamma.ID.String()+"/settings",
		map[string]any{"enabled": false, "global": false, "auto_run": false}, login.CSRFToken)
	_, _ = readMCPServerResponse(t, settings, http.StatusOK)
	get = ts.doJSON(t, http.MethodGet, path, nil, "")
	updated, _ = decodeClusterMCPResponse(t, get, http.StatusOK)
	states = clusterStatesByName(updated)
	if got := states["gamma"]; got.Enabled || got.Effective || !got.Overridden {
		t.Fatalf("disabled gamma state = %+v", got)
	}
	put = ts.doJSON(t, http.MethodPut, path, putBody(
		map[string]any{"id": gamma.ID.String(), "included": false},
	), login.CSRFToken)
	updated, _ = decodeClusterMCPResponse(t, put, http.StatusOK)
	states = clusterStatesByName(updated)
	if got := states["gamma"]; got.Enabled || got.Effective || !got.Overridden {
		t.Fatalf("gamma after ignored choice = %+v", got)
	}
	if got := states["beta"]; !got.Effective || !got.Overridden {
		t.Fatalf("beta should keep its override: %+v", got)
	}
	gammaStored, err := ts.db.GetMCPServer(ctx, gamma.ID)
	if err != nil {
		t.Fatalf("GetMCPServer(gamma): %v", err)
	}
	if len(gammaStored.Overrides) != 1 || gammaStored.Overrides[0].ClusterID != prod.ID || !gammaStored.Overrides[0].Included {
		t.Fatalf("disabled gamma override row = %+v", gammaStored.Overrides)
	}

	// A choice equal to the global default removes the override row.
	put = ts.doJSON(t, http.MethodPut, path, putBody(
		map[string]any{"id": alpha.ID.String(), "included": true},
	), login.CSRFToken)
	updated, _ = decodeClusterMCPResponse(t, put, http.StatusOK)
	states = clusterStatesByName(updated)
	if got := states["alpha"]; !got.Effective || got.Overridden {
		t.Fatalf("alpha after default choice = %+v", got)
	}
	alphaStored, err := ts.db.GetMCPServer(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("GetMCPServer(alpha): %v", err)
	}
	if len(alphaStored.Overrides) != 0 {
		t.Fatalf("alpha overrides after default choice = %+v", alphaStored.Overrides)
	}

	// A non-global server picked and unpicked sets and clears its override.
	put = ts.doJSON(t, http.MethodPut, path, putBody(
		map[string]any{"id": beta.ID.String(), "included": false},
	), login.CSRFToken)
	updated, _ = decodeClusterMCPResponse(t, put, http.StatusOK)
	states = clusterStatesByName(updated)
	if got := states["beta"]; got.Effective || got.Overridden {
		t.Fatalf("beta after unpick = %+v", got)
	}
	betaStored, err := ts.db.GetMCPServer(ctx, beta.ID)
	if err != nil {
		t.Fatalf("GetMCPServer(beta): %v", err)
	}
	if len(betaStored.Overrides) != 0 {
		t.Fatalf("beta overrides after unpick = %+v", betaStored.Overrides)
	}
	put = ts.doJSON(t, http.MethodPut, path, putBody(
		map[string]any{"id": beta.ID.String(), "included": true},
	), login.CSRFToken)
	updated, _ = decodeClusterMCPResponse(t, put, http.StatusOK)
	states = clusterStatesByName(updated)
	if got := states["beta"]; !got.Effective || !got.Overridden {
		t.Fatalf("beta after re-pick = %+v", got)
	}

	dup := ts.doJSON(t, http.MethodPut, path, putBody(
		map[string]any{"id": beta.ID.String(), "included": true},
		map[string]any{"id": beta.ID.String(), "included": false},
	), login.CSRFToken)
	expectErrorResp(t, dup, http.StatusBadRequest, "duplicate server_id")

	invalid := ts.doJSON(t, http.MethodPut, path, putBody(
		map[string]any{"id": "not-a-uuid", "included": true},
	), login.CSRFToken)
	expectErrorResp(t, invalid, http.StatusBadRequest, "invalid mcp_server_id")

	unknownServer := ts.doJSON(t, http.MethodPut, path, putBody(
		map[string]any{"id": uuid.NewString(), "included": true},
	), login.CSRFToken)
	expectErrorResp(t, unknownServer, http.StatusBadRequest, "unknown server id")

	unknownClusterGet := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+uuid.NewString()+"/mcp-servers", nil, "")
	expectErrorResp(t, unknownClusterGet, http.StatusNotFound, "cluster not found")
	unknownClusterPut := ts.doJSON(t, http.MethodPut, "/api/v1/admin/clusters/"+uuid.NewString()+"/mcp-servers",
		putBody(), login.CSRFToken)
	expectErrorResp(t, unknownClusterPut, http.StatusNotFound, "cluster not found")

	// Cap violation: the cluster has 2 global tools from alpha, so huge (62) fits
	// exactly at 64 and adding tiny (1) is rejected.
	capCluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "mcp-cap", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	huge := seedMCPServer(t, ts, admin.ID, "huge", true, false, false, makeMCPTools("huge", 62))
	tiny := seedMCPServer(t, ts, admin.ID, "tiny", true, false, false, makeMCPTools("tiny", 1))
	capPath := "/api/v1/admin/clusters/" + capCluster.ID.String() + "/mcp-servers"
	put = ts.doJSON(t, http.MethodPut, capPath, putBody(
		map[string]any{"id": huge.ID.String(), "included": true},
	), login.CSRFToken)
	updated, _ = decodeClusterMCPResponse(t, put, http.StatusOK)
	states = clusterStatesByName(updated)
	if got := states["huge"]; !got.Effective || !got.Overridden {
		t.Fatalf("huge at cap boundary = %+v", got)
	}
	capResp := ts.doJSON(t, http.MethodPut, capPath, putBody(
		map[string]any{"id": huge.ID.String(), "included": true},
		map[string]any{"id": tiny.ID.String(), "included": true},
	), login.CSRFToken)
	capErrText := expectErrorContains(t, capResp, http.StatusBadRequest, "mcp-cap")
	if !strings.Contains(capErrText, "maximum is 64") || !strings.Contains(capErrText, "65") {
		t.Fatalf("cluster cap error = %q", capErrText)
	}
	afterCap := ts.doJSON(t, http.MethodGet, capPath, nil, "")
	capStates, _ := decodeClusterMCPResponse(t, afterCap, http.StatusOK)
	states = clusterStatesByName(capStates)
	if !states["huge"].Effective || states["tiny"].Effective || states["tiny"].Overridden {
		t.Fatalf("cap-rejected cluster save changed state: %+v", states)
	}
}
