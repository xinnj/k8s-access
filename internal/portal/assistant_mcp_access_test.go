package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

type userMCPToolPayload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type userMCPServerPayload struct {
	Name        string               `json:"name"`
	Description string               `json:"description"`
	AutoRun     bool                 `json:"auto_run"`
	Tools       []userMCPToolPayload `json:"tools"`
}

type userMCPPayload struct {
	Enabled bool                   `json:"enabled"`
	Servers []userMCPServerPayload `json:"servers"`
}

func TestPolicyValidationRejectsMCPProfile(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()

	group, err := ts.db.CreateGroup(ctx, "mcp-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "policy-mcp", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/policies", map[string]any{
		"group_id":   group.ID.String(),
		"cluster_id": cluster.ID.String(),
		"profile":    "mcp",
		"namespaces": []string{"default"},
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mcp policy status = %d, want 400", resp.StatusCode)
	}
	var body map[string]string
	decodeJSON(t, resp, &body)
	if !strings.Contains(body["error"], "invalid profile") {
		t.Fatalf("mcp profile error = %q", body["error"])
	}
}

// seedMCPAccessCluster creates a Ready cluster. When profile is non-empty it also
// grants the profile to the user on that cluster.
func seedMCPAccessCluster(t *testing.T, ts *apiTestServer, userID uuid.UUID, name string, profile store.Profile) *store.Cluster {
	t.Helper()
	ctx := context.Background()
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: name, AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster(%s): %v", name, err)
	}
	if err := ts.db.SetClusterValidationState(ctx, cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState(%s): %v", name, err)
	}
	if profile == "" {
		return cluster
	}
	group, err := ts.db.CreateGroup(ctx, name+"-team")
	if err != nil {
		t.Fatalf("CreateGroup(%s): %v", name, err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, userID); err != nil {
		t.Fatalf("AddGroupMember(%s): %v", name, err)
	}
	namespaces := []string{"*"}
	if profile != store.ProfileClusterAdmin {
		namespaces = []string{"default"}
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: profile, Namespaces: namespaces,
	}); err != nil {
		t.Fatalf("PutPolicy(%s): %v", name, err)
	}
	return cluster
}

func assertMCPMapKeys(t *testing.T, object map[string]any, want ...string) {
	t.Helper()
	if len(object) != len(want) {
		t.Fatalf("keys = %v, want %v", object, want)
	}
	for _, key := range want {
		if _, ok := object[key]; !ok {
			t.Fatalf("missing key %q in %v", key, object)
		}
	}
}

// assertMCPResponseShape checks the exact JSON keys of the user endpoint response:
// no secrets, provider names, schemas or arguments may appear.
func assertMCPResponseShape(t *testing.T, raw string) {
	t.Helper()
	for _, forbidden := range []string{`"url"`, `"headers"`, `"provider_name"`, `"input_schema"`, `"mcp_`} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("response contains forbidden content %q: %s", forbidden, raw)
		}
	}
	var top map[string]any
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		t.Fatalf("decode response %q: %v", raw, err)
	}
	assertMCPMapKeys(t, top, "enabled", "servers")
	servers, ok := top["servers"].([]any)
	if !ok {
		t.Fatalf("servers is not an array: %s", raw)
	}
	for _, entry := range servers {
		server, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("server is not an object: %s", raw)
		}
		assertMCPMapKeys(t, server, "name", "description", "auto_run", "tools")
		tools, ok := server["tools"].([]any)
		if !ok {
			t.Fatalf("tools is not an array: %s", raw)
		}
		for _, toolEntry := range tools {
			tool, ok := toolEntry.(map[string]any)
			if !ok {
				t.Fatalf("tool is not an object: %s", raw)
			}
			assertMCPMapKeys(t, tool, "name", "description")
		}
	}
}

func getUserMCP(t *testing.T, ts *apiTestServer, clusterID uuid.UUID) (userMCPPayload, string) {
	t.Helper()
	resp := ts.doJSON(t, http.MethodGet, "/api/v1/me/assistant/clusters/"+clusterID.String()+"/mcp-servers", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET mcp-servers status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	raw := readBody(t, resp)
	assertMCPResponseShape(t, raw)
	var body userMCPPayload
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("decode mcp-servers response %q: %v", raw, err)
	}
	return body, raw
}

func assertNoMCPAccess(t *testing.T, ts *apiTestServer, clusterID uuid.UUID) {
	t.Helper()
	body, raw := getUserMCP(t, ts, clusterID)
	if body.Enabled || len(body.Servers) != 0 {
		t.Fatalf("response = %s, want enabled false and no servers", raw)
	}
	if !strings.Contains(raw, `"servers":[]`) {
		t.Fatalf("servers is not an empty array: %s", raw)
	}
}

func TestUserClusterMCPEndpoint(t *testing.T) {
	ts := newAPITestServer(t, nil)
	loginAdmin(t, ts.testServer)
	ctx := context.Background()
	admin := adminUser(t, ts)

	support := seedMCPServer(t, ts, admin.ID, "support", true, true, true, []store.MCPServerTool{
		{
			Name: "ask_agent", ProviderName: "mcp_support_ask_agent", Description: "Ask the agent",
			InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true,
		},
		{
			Name: "create_ticket", ProviderName: "mcp_support_create_ticket", Description: "Create a ticket",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"}}}`), ReadOnly: false,
		},
	})
	docsSearch := seedMCPServer(t, ts, admin.ID, "docs-search", true, true, false, nil)
	seedMCPServer(t, ts, admin.ID, "internal-only", true, false, false, []store.MCPServerTool{
		{
			Name: "ping", ProviderName: "mcp_internal_only_ping", Description: "Ping",
			InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true,
		},
	})

	// No grant: disabled with an empty list, no error.
	noGrant := seedMCPAccessCluster(t, ts, admin.ID, "mcp-no-grant", "")
	assertNoMCPAccess(t, ts, noGrant.ID)

	// Unknown cluster: same empty response without leaking existence.
	assertNoMCPAccess(t, ts, uuid.New())

	// Any grant on an enabled Ready cluster enables MCP for an AI user and lists
	// effective servers that have tools. The zero-tool global server and the unpicked
	// non-global server are omitted.
	prod := seedMCPAccessCluster(t, ts, admin.ID, "mcp-prod", store.ProfileRead)
	body, raw := getUserMCP(t, ts, prod.ID)
	if !body.Enabled {
		t.Fatalf("enabled = false, want true: %s", raw)
	}
	if len(body.Servers) != 1 {
		t.Fatalf("servers = %+v, want only support", body.Servers)
	}
	server := body.Servers[0]
	if server.Name != "support" || server.Description != "support description" || !server.AutoRun {
		t.Fatalf("server = %+v", server)
	}
	if len(server.Tools) != 2 {
		t.Fatalf("tools = %+v, want 2", server.Tools)
	}
	if server.Tools[0].Name != "ask_agent" || server.Tools[0].Description != "Ask the agent" {
		t.Fatalf("tool 0 = %+v", server.Tools[0])
	}
	if server.Tools[1].Name != "create_ticket" || server.Tools[1].Description != "Create a ticket" {
		t.Fatalf("tool 1 = %+v", server.Tools[1])
	}

	// Disabled cluster does not enable MCP even with a grant.
	disabled := seedMCPAccessCluster(t, ts, admin.ID, "mcp-disabled", store.ProfileRead)
	if err := ts.db.SetClusterDisabled(ctx, disabled.ID, true); err != nil {
		t.Fatalf("SetClusterDisabled: %v", err)
	}
	assertNoMCPAccess(t, ts, disabled.ID)

	// A cluster-admin grant enables MCP.
	adminCluster := seedMCPAccessCluster(t, ts, admin.ID, "mcp-cluster-admin", store.ProfileClusterAdmin)
	body, raw = getUserMCP(t, ts, adminCluster.ID)
	if !body.Enabled || len(body.Servers) != 1 || body.Servers[0].Name != "support" {
		t.Fatalf("cluster-admin response = %s", raw)
	}

	// Enabled stays true even when no effective server contributes tools.
	emptyCluster := seedMCPAccessCluster(t, ts, admin.ID, "mcp-empty", store.ProfileRead)
	if err := ts.db.SetClusterMCPServers(ctx, emptyCluster.ID, map[uuid.UUID]bool{
		support.ID: false, docsSearch.ID: false,
	}); err != nil {
		t.Fatalf("SetClusterMCPServers: %v", err)
	}
	body, raw = getUserMCP(t, ts, emptyCluster.ID)
	if !body.Enabled {
		t.Fatalf("enabled = false, want true even with no servers: %s", raw)
	}
	if len(body.Servers) != 0 {
		t.Fatalf("servers = %+v, want none", body.Servers)
	}
	if !strings.Contains(raw, `"servers":[]`) {
		t.Fatalf("servers is not an empty array: %s", raw)
	}
}
