package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

func mcpTestUser(t *testing.T, db *store.DB, email string) *store.User {
	t.Helper()
	user, err := db.CreateUser(context.Background(), store.CreateUserParams{
		Email: email, DisplayName: "MCP Admin",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return user
}

func mcpTestCluster(t *testing.T, db *store.DB, name string) *store.Cluster {
	t.Helper()
	cluster, err := db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name: name, AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster(%s): %v", name, err)
	}
	return cluster
}

func mcpTools(server string, n int) []store.MCPServerTool {
	tools := make([]store.MCPServerTool, 0, n)
	for i := 0; i < n; i++ {
		tools = append(tools, store.MCPServerTool{
			Name:         fmt.Sprintf("tool-%02d", i),
			ProviderName: fmt.Sprintf("mcp_%s_tool_%02d", server, i),
			Description:  fmt.Sprintf("Tool %d", i),
			InputSchema:  json.RawMessage(`{"type":"object"}`),
			ReadOnly:     i%2 == 0,
		})
	}
	return tools
}

func mustCreateMCPServer(t *testing.T, db *store.DB, userID uuid.UUID, name string, enabled, global bool, tools []store.MCPServerTool) *store.MCPServer {
	t.Helper()
	server, err := db.CreateMCPServer(context.Background(), store.CreateMCPServerParams{
		Name: name, Description: name + " description",
		URL: "https://" + name + ".example.test/mcp", HeadersEnc: "enc",
		Enabled: enabled, Global: global, Tools: tools, CreatedBy: userID,
	})
	if err != nil {
		t.Fatalf("CreateMCPServer(%s): %v", name, err)
	}
	return server
}

func mcpSchemaEqual(got, want json.RawMessage) bool {
	if len(got) == 0 && len(want) == 0 {
		return true
	}
	var gotVal, wantVal any
	if err := json.Unmarshal(got, &gotVal); err != nil {
		return false
	}
	if err := json.Unmarshal(want, &wantVal); err != nil {
		return false
	}
	return reflect.DeepEqual(gotVal, wantVal)
}

func mcpToolsEqual(got, want []store.MCPServerTool) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].ProviderName != want[i].ProviderName ||
			got[i].Description != want[i].Description || got[i].ReadOnly != want[i].ReadOnly ||
			!mcpSchemaEqual(got[i].InputSchema, want[i].InputSchema) {
			return false
		}
	}
	return true
}

func effectiveMCPNames(servers []store.EffectiveMCPServer) []string {
	names := make([]string, 0, len(servers))
	for _, server := range servers {
		names = append(names, server.Name)
	}
	return names
}

func mcpStatesByName(states []store.ClusterMCPServerState) map[string]store.ClusterMCPServerState {
	byName := make(map[string]store.ClusterMCPServerState, len(states))
	for _, state := range states {
		byName[state.Name] = state
	}
	return byName
}

func mcpSettings(enabled, global, autoRun bool, updatedBy uuid.UUID) store.UpdateMCPServerSettingsParams {
	return store.UpdateMCPServerSettingsParams{
		Enabled: enabled, Global: global, AutoRun: autoRun, UpdatedBy: updatedBy,
	}
}

func requireMCPToolLimit(t *testing.T, err error, clusterName string, count int) {
	t.Helper()
	var limitErr *store.MCPToolLimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("error = %v, want *MCPToolLimitError", err)
	}
	if limitErr.ClusterName != clusterName || limitErr.Count != count {
		t.Fatalf("limit error = %+v, want %s/%d", limitErr, clusterName, count)
	}
	want := fmt.Sprintf("%s would have %d effective MCP tools; the maximum is 64", clusterName, count)
	if limitErr.Error() != want {
		t.Fatalf("limit error message = %q, want %q", limitErr.Error(), want)
	}
}

func TestMCPMigrationUpDown(t *testing.T) {
	db, dsn := testdb.NewUnmigratedWithDSN(t)
	ctx := context.Background()

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open migration connection: %v", err)
	}
	defer sqlDB.Close()
	driver, err := migratepgx.WithInstance(sqlDB, &migratepgx.Config{})
	if err != nil {
		t.Fatalf("migration driver: %v", err)
	}
	source, err := iofs.New(os.DirFS("migrations"), ".")
	if err != nil {
		t.Fatalf("migration source: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", source, "pgx5", driver)
	if err != nil {
		t.Fatalf("migrator: %v", err)
	}
	defer func() { _, _ = m.Close() }()

	if err := m.Migrate(21); err != nil {
		t.Fatalf("migrate to 0021: %v", err)
	}
	group, err := db.CreateGroup(ctx, "mcp-migration-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster := mcpTestCluster(t, db, "mcp-migration-cluster")
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.Profile("mcp"),
		Namespaces: []string{"*"},
	}); err == nil {
		t.Fatal("profile mcp accepted before migration 0022")
	}

	if err := m.Migrate(22); err != nil {
		t.Fatalf("migrate to 0022: %v", err)
	}
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.Profile("mcp"),
		Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy mcp after 0022: %v", err)
	}
	tables := []string{"assistant_mcp_servers", "assistant_mcp_server_clusters", "assistant_mcp_calls"}
	for _, table := range tables {
		var exists bool
		if err := db.Pool.QueryRow(ctx,
			`SELECT to_regclass($1::text) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("%s table is missing after 0022", table)
		}
	}
	if err := m.Steps(-1); err == nil {
		t.Fatal("down migration succeeded while an mcp policy exists")
	}
	if _, err := db.Pool.Exec(ctx,
		`DELETE FROM policies WHERE profile = 'mcp'`); err != nil {
		t.Fatalf("delete mcp policy: %v", err)
	}
	// The failed down migration rolled back and left the schema dirty at version 21.
	// Clear the dirty flag at 22 so the retry runs the 0022 down again.
	if err := m.Force(22); err != nil {
		t.Fatalf("force version 22: %v", err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("down migration after deleting mcp policies: %v", err)
	}
	for _, table := range tables {
		var exists bool
		if err := db.Pool.QueryRow(ctx,
			`SELECT to_regclass($1::text) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s after down: %v", table, err)
		}
		if exists {
			t.Fatalf("%s table survived the down migration", table)
		}
	}
	if _, err := db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.Profile("mcp"),
		Namespaces: []string{"*"},
	}); err == nil {
		t.Fatal("profile mcp accepted after down migration")
	}
}

func TestMCPServerCreateListGetDelete(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := mcpTestUser(t, db, "mcp-owner@example.com")
	cluster := mcpTestCluster(t, db, "mcp-create-cluster")

	tools := []store.MCPServerTool{
		{
			Name: "get_pod", ProviderName: "mcp_checkout_get_pod", Description: "Get a pod",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`),
			ReadOnly:    true,
		},
		{
			Name: "delete_pod", ProviderName: "mcp_checkout_delete_pod", Description: "Delete a pod",
			InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: false,
		},
	}
	created, err := db.CreateMCPServer(ctx, store.CreateMCPServerParams{
		Name: "checkout", Description: "Checkout service",
		URL: "https://mcp.example.test/checkout", HeadersEnc: "enc",
		Enabled: true, Global: true, AutoRun: true, Tools: tools, CreatedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if created.ID == uuid.Nil || created.Name != "checkout" || created.Description != "Checkout service" ||
		created.URL != "https://mcp.example.test/checkout" || created.HeadersEnc != "enc" ||
		!created.Enabled || !created.IsGlobal || !created.AutoRun {
		t.Fatalf("created server = %+v", created)
	}
	if !mcpToolsEqual(created.Tools, tools) {
		t.Fatalf("created tools = %+v", created.Tools)
	}
	if created.ToolsFetchedAt == nil {
		t.Fatal("created ToolsFetchedAt is nil")
	}
	if created.Overrides == nil || len(created.Overrides) != 0 {
		t.Fatalf("created overrides = %#v, want empty non-nil", created.Overrides)
	}

	fetched, err := db.GetMCPServer(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if !mcpToolsEqual(fetched.Tools, tools) || fetched.ToolsFetchedAt == nil ||
		fetched.Overrides == nil || len(fetched.Overrides) != 0 {
		t.Fatalf("fetched server = %+v", fetched)
	}

	empty, err := db.CreateMCPServer(ctx, store.CreateMCPServerParams{
		Name: "empty", URL: "https://mcp.example.test/empty", CreatedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("CreateMCPServer empty: %v", err)
	}
	if empty.Tools == nil || len(empty.Tools) != 0 {
		t.Fatalf("empty tools = %#v, want non-nil empty", empty.Tools)
	}
	if empty.Overrides == nil {
		t.Fatal("empty overrides is nil")
	}
	if empty.ToolsFetchedAt == nil {
		t.Fatal("empty ToolsFetchedAt is nil")
	}

	listed, err := db.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(listed) != 2 || listed[0].Name != "checkout" || listed[1].Name != "empty" {
		t.Fatalf("ListMCPServers = %+v", listed)
	}
	if !mcpToolsEqual(listed[0].Tools, tools) || listed[0].Overrides == nil || len(listed[0].Overrides) != 0 {
		t.Fatalf("listed checkout = %+v", listed[0])
	}
	if listed[1].Tools == nil || len(listed[1].Tools) != 0 || listed[1].Overrides == nil {
		t.Fatalf("listed empty = %+v", listed[1])
	}

	if err := db.SetClusterMCPServers(ctx, cluster.ID, map[uuid.UUID]bool{created.ID: false}); err != nil {
		t.Fatalf("SetClusterMCPServers: %v", err)
	}
	withOverride, err := db.GetMCPServer(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetMCPServer with override: %v", err)
	}
	if len(withOverride.Overrides) != 1 || withOverride.Overrides[0].ClusterID != cluster.ID ||
		withOverride.Overrides[0].ClusterName != "mcp-create-cluster" || withOverride.Overrides[0].Included {
		t.Fatalf("overrides = %+v", withOverride.Overrides)
	}

	if err := db.DeleteMCPServer(ctx, created.ID); err != nil {
		t.Fatalf("DeleteMCPServer: %v", err)
	}
	if _, err := db.GetMCPServer(ctx, created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetMCPServer after delete = %v, want ErrNotFound", err)
	}
	var overrideCount int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM assistant_mcp_server_clusters WHERE server_id = $1`, created.ID).Scan(&overrideCount); err != nil {
		t.Fatalf("count overrides: %v", err)
	}
	if overrideCount != 0 {
		t.Fatalf("overrides after delete = %d, want 0", overrideCount)
	}
	if err := db.DeleteMCPServer(ctx, created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second DeleteMCPServer = %v, want ErrNotFound", err)
	}
	listed, err = db.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers after delete: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != empty.ID {
		t.Fatalf("ListMCPServers after delete = %+v", listed)
	}
}

func TestMCPServerNameUnique(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := mcpTestUser(t, db, "mcp-unique@example.com")
	cluster := mcpTestCluster(t, db, "mcp-unique-cluster")

	firstTools := mcpTools("checkout", 2)
	first := mustCreateMCPServer(t, db, user.ID, "checkout", true, true, firstTools)
	if _, err := db.UpdateMCPServerSettings(ctx, first.ID, mcpSettings(true, true, true, user.ID)); err != nil {
		t.Fatalf("enable auto_run: %v", err)
	}
	if err := db.SetClusterMCPServers(ctx, cluster.ID, map[uuid.UUID]bool{first.ID: false}); err != nil {
		t.Fatalf("SetClusterMCPServers: %v", err)
	}
	second := mustCreateMCPServer(t, db, user.ID, "database", true, false, mcpTools("database", 1))

	if _, err := db.CreateMCPServer(ctx, store.CreateMCPServerParams{
		Name: "checkout", Description: "dupe", URL: "https://dupe.example.test/mcp",
		Tools: mcpTools("checkout", 1), CreatedBy: user.ID,
	}); !errors.Is(err, store.ErrMCPNameExists) {
		t.Fatalf("duplicate create error = %v, want ErrMCPNameExists", err)
	}
	if _, err := db.UpdateMCPServerConnection(ctx, second.ID, store.UpdateMCPServerConnectionParams{
		Name: "checkout", Description: "collide", URL: "https://database.example.test/mcp",
		Tools: mcpTools("database", 1), UpdatedBy: user.ID,
	}); !errors.Is(err, store.ErrMCPNameExists) {
		t.Fatalf("duplicate connection update error = %v, want ErrMCPNameExists", err)
	}
	stillSecond, err := db.GetMCPServer(ctx, second.ID)
	if err != nil {
		t.Fatalf("GetMCPServer second: %v", err)
	}
	if stillSecond.Name != "database" {
		t.Fatalf("second server name after collision = %q, want database", stillSecond.Name)
	}

	// Updating with the server's own name succeeds and keeps settings, overrides and tools.
	updated, err := db.UpdateMCPServerConnection(ctx, first.ID, store.UpdateMCPServerConnectionParams{
		Name: "checkout", Description: "Checkout v2", URL: "https://mcp.example.test/checkout-v2",
		HeadersEnc: "enc2", Tools: firstTools, UpdatedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("connection update same name: %v", err)
	}
	if updated.Name != "checkout" || updated.Description != "Checkout v2" ||
		updated.URL != "https://mcp.example.test/checkout-v2" || updated.HeadersEnc != "enc2" {
		t.Fatalf("updated connection = %+v", updated)
	}
	if !updated.Enabled || !updated.IsGlobal || !updated.AutoRun {
		t.Fatalf("connection update reset settings: %+v", updated)
	}
	if len(updated.Overrides) != 1 || updated.Overrides[0].ClusterID != cluster.ID || updated.Overrides[0].Included {
		t.Fatalf("connection update changed overrides: %+v", updated.Overrides)
	}
	if !mcpToolsEqual(updated.Tools, firstTools) {
		t.Fatalf("connection update changed tools: %+v", updated.Tools)
	}
	if updated.ToolsFetchedAt == nil {
		t.Fatal("connection update cleared ToolsFetchedAt")
	}

	// Renaming to a new unique name succeeds too.
	renamed, err := db.UpdateMCPServerConnection(ctx, first.ID, store.UpdateMCPServerConnectionParams{
		Name: "checkout-v2", Description: "Checkout v2", URL: "https://mcp.example.test/checkout-v2",
		HeadersEnc: "enc2", Tools: firstTools, UpdatedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("rename connection: %v", err)
	}
	if renamed.Name != "checkout-v2" || !renamed.Enabled || !renamed.IsGlobal || !renamed.AutoRun {
		t.Fatalf("renamed server = %+v", renamed)
	}
	if len(renamed.Overrides) != 1 || renamed.Overrides[0].ClusterID != cluster.ID || renamed.Overrides[0].Included {
		t.Fatalf("rename changed overrides: %+v", renamed.Overrides)
	}
	if !mcpToolsEqual(renamed.Tools, firstTools) {
		t.Fatalf("rename changed tools: %+v", renamed.Tools)
	}

	// A connection update replaces the cached tools.
	newTools := mcpTools("checkout-v2", 3)
	replaced, err := db.UpdateMCPServerConnection(ctx, first.ID, store.UpdateMCPServerConnectionParams{
		Name: "checkout-v2", Description: "Checkout v2", URL: "https://mcp.example.test/checkout-v2",
		HeadersEnc: "enc2", Tools: newTools, UpdatedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("replace tools connection update: %v", err)
	}
	if !mcpToolsEqual(replaced.Tools, newTools) {
		t.Fatalf("replaced tools = %+v, want %+v", replaced.Tools, newTools)
	}
	if _, err := db.UpdateMCPServerConnection(ctx, uuid.New(), store.UpdateMCPServerConnectionParams{
		Name: "missing", URL: "https://missing.example.test/mcp", UpdatedBy: user.ID,
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("connection update unknown error = %v, want ErrNotFound", err)
	}
}

func TestMCPServerEffectiveResolution(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := mcpTestUser(t, db, "mcp-resolve@example.com")
	prod := mcpTestCluster(t, db, "prod")
	staging := mcpTestCluster(t, db, "staging")

	a := mustCreateMCPServer(t, db, user.ID, "alpha", true, true, mcpTools("alpha", 2))
	b := mustCreateMCPServer(t, db, user.ID, "beta", true, false, mcpTools("beta", 1))
	c := mustCreateMCPServer(t, db, user.ID, "gamma", true, true, mcpTools("gamma", 1))
	_ = mustCreateMCPServer(t, db, user.ID, "delta", true, true, mcpTools("delta", 2))
	_ = mustCreateMCPServer(t, db, user.ID, "epsilon", true, true, nil)

	if err := db.SetClusterMCPServers(ctx, staging.ID, map[uuid.UUID]bool{a.ID: false}); err != nil {
		t.Fatalf("override alpha off on staging: %v", err)
	}
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{b.ID: true}); err != nil {
		t.Fatalf("pick beta on prod: %v", err)
	}
	if _, err := db.UpdateMCPServerSettings(ctx, c.ID, mcpSettings(false, true, false, user.ID)); err != nil {
		t.Fatalf("disable gamma: %v", err)
	}

	prodEffective, err := db.ListEffectiveMCPServers(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListEffectiveMCPServers prod: %v", err)
	}
	if got := effectiveMCPNames(prodEffective); len(got) != 4 ||
		got[0] != "alpha" || got[1] != "beta" || got[2] != "delta" || got[3] != "epsilon" {
		t.Fatalf("prod effective = %v, want [alpha beta delta epsilon]", got)
	}
	if prodEffective[0].ID != a.ID || prodEffective[0].Description != "alpha description" ||
		!mcpToolsEqual(prodEffective[0].Tools, mcpTools("alpha", 2)) {
		t.Fatalf("prod effective alpha = %+v", prodEffective[0])
	}
	if prodEffective[3].Tools == nil || len(prodEffective[3].Tools) != 0 {
		t.Fatalf("epsilon tools = %#v, want non-nil empty", prodEffective[3].Tools)
	}

	stagingEffective, err := db.ListEffectiveMCPServers(ctx, staging.ID)
	if err != nil {
		t.Fatalf("ListEffectiveMCPServers staging: %v", err)
	}
	if got := effectiveMCPNames(stagingEffective); len(got) != 2 || got[0] != "delta" || got[1] != "epsilon" {
		t.Fatalf("staging effective = %v, want [delta epsilon]", got)
	}

	prodStates, err := db.ListClusterMCPServers(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListClusterMCPServers prod: %v", err)
	}
	if len(prodStates) != 5 {
		t.Fatalf("prod cluster states = %d, want 5", len(prodStates))
	}
	wantOrder := []string{"alpha", "beta", "delta", "epsilon", "gamma"}
	for i, name := range wantOrder {
		if prodStates[i].Name != name {
			t.Fatalf("prod cluster state order = %d %q, want %q", i, prodStates[i].Name, name)
		}
	}
	type wantState struct {
		enabled, global, autoRun, effective, overridden bool
		toolCount                                       int
	}
	wants := map[string]wantState{
		"alpha":   {true, true, false, true, false, 2},
		"beta":    {true, false, false, true, true, 1},
		"gamma":   {false, true, false, false, false, 1},
		"delta":   {true, true, false, true, false, 2},
		"epsilon": {true, true, false, true, false, 0},
	}
	prodByName := mcpStatesByName(prodStates)
	for name, want := range wants {
		got, ok := prodByName[name]
		if !ok {
			t.Fatalf("prod state %s missing: %+v", name, prodStates)
		}
		if got.Enabled != want.enabled || got.IsGlobal != want.global || got.AutoRun != want.autoRun ||
			got.Effective != want.effective || got.Overridden != want.overridden || got.ToolCount != want.toolCount {
			t.Errorf("prod state %s = %+v, want %+v", name, got, want)
		}
	}
	if prodByName["beta"].ID != b.ID {
		t.Fatalf("prod beta id = %s, want %s", prodByName["beta"].ID, b.ID)
	}

	stagingStates, err := db.ListClusterMCPServers(ctx, staging.ID)
	if err != nil {
		t.Fatalf("ListClusterMCPServers staging: %v", err)
	}
	stagingByName := mcpStatesByName(stagingStates)
	if got := stagingByName["alpha"]; got.Effective || !got.Overridden || got.ToolCount != 2 {
		t.Fatalf("staging alpha state = %+v, want inactive+overridden with 2 tools", got)
	}
	if got := stagingByName["beta"]; got.Effective || got.Overridden {
		t.Fatalf("staging beta state = %+v, want inactive+not overridden", got)
	}
	if got := stagingByName["gamma"]; got.Enabled || got.Effective {
		t.Fatalf("staging gamma state = %+v, want disabled+inactive", got)
	}
	if got := stagingByName["delta"]; !got.Effective || got.Overridden {
		t.Fatalf("staging delta state = %+v, want effective+not overridden", got)
	}

	if _, err := db.ListClusterMCPServers(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ListClusterMCPServers unknown cluster = %v, want ErrNotFound", err)
	}
	if _, err := db.ListEffectiveMCPServers(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ListEffectiveMCPServers unknown cluster = %v, want ErrNotFound", err)
	}
}

func TestUpdateMCPServerSettingsAndOverridesSurvive(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := mcpTestUser(t, db, "mcp-toggle@example.com")
	prod := mcpTestCluster(t, db, "mcp-toggle-prod")
	staging := mcpTestCluster(t, db, "mcp-toggle-staging")

	a := mustCreateMCPServer(t, db, user.ID, "alpha", true, true, mcpTools("alpha", 1))
	b := mustCreateMCPServer(t, db, user.ID, "beta", true, false, mcpTools("beta", 1))
	if err := db.SetClusterMCPServers(ctx, staging.ID, map[uuid.UUID]bool{a.ID: false}); err != nil {
		t.Fatalf("override alpha off on staging: %v", err)
	}
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{b.ID: true}); err != nil {
		t.Fatalf("pick beta on prod: %v", err)
	}

	disabled, err := db.UpdateMCPServerSettings(ctx, a.ID, mcpSettings(false, true, true, user.ID))
	if err != nil {
		t.Fatalf("disable alpha: %v", err)
	}
	if disabled.Enabled || !disabled.IsGlobal || !disabled.AutoRun {
		t.Fatalf("disabled settings = %+v, want disabled+global+auto_run", disabled)
	}
	if len(disabled.Overrides) != 1 || disabled.Overrides[0].ClusterID != staging.ID || disabled.Overrides[0].Included {
		t.Fatalf("overrides after disable = %+v", disabled.Overrides)
	}
	enabled, err := db.UpdateMCPServerSettings(ctx, a.ID, mcpSettings(true, true, false, user.ID))
	if err != nil {
		t.Fatalf("re-enable alpha: %v", err)
	}
	if !enabled.Enabled || !enabled.IsGlobal || enabled.AutoRun {
		t.Fatalf("re-enabled settings = %+v, want enabled+global+no auto_run", enabled)
	}
	if len(enabled.Overrides) != 1 || enabled.Overrides[0].ClusterID != staging.ID || enabled.Overrides[0].Included {
		t.Fatalf("overrides after re-enable = %+v", enabled.Overrides)
	}
	stagingStates, err := db.ListClusterMCPServers(ctx, staging.ID)
	if err != nil {
		t.Fatalf("ListClusterMCPServers staging: %v", err)
	}
	alphaStaging := mcpStatesByName(stagingStates)["alpha"]
	if !alphaStaging.Overridden || alphaStaging.Effective {
		t.Fatalf("alpha staging state = %+v, want overridden+inactive", alphaStaging)
	}

	betaGlobal, err := db.UpdateMCPServerSettings(ctx, b.ID, mcpSettings(true, true, false, user.ID))
	if err != nil {
		t.Fatalf("make beta global: %v", err)
	}
	if !betaGlobal.IsGlobal {
		t.Fatalf("beta global = %+v, want true", betaGlobal)
	}
	prodStates, err := db.ListClusterMCPServers(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListClusterMCPServers prod: %v", err)
	}
	betaProd := mcpStatesByName(prodStates)["beta"]
	if !betaProd.Effective || !betaProd.Overridden || !betaProd.IsGlobal {
		t.Fatalf("beta prod state = %+v, want effective+overridden+global", betaProd)
	}

	oldTime := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	if _, err := db.Pool.Exec(ctx,
		`UPDATE assistant_mcp_servers SET tools_fetched_at = $2 WHERE id = $1`, a.ID, oldTime); err != nil {
		t.Fatalf("set old tools_fetched_at: %v", err)
	}
	before, err := db.GetMCPServer(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetMCPServer before refresh: %v", err)
	}
	if before.ToolsFetchedAt == nil || !before.ToolsFetchedAt.Equal(oldTime) {
		t.Fatalf("ToolsFetchedAt before refresh = %v, want %v", before.ToolsFetchedAt, oldTime)
	}
	newTools := mcpTools("alpha", 3)
	refreshed, err := db.RefreshMCPServerTools(ctx, a.ID, newTools, user.ID)
	if err != nil {
		t.Fatalf("RefreshMCPServerTools: %v", err)
	}
	if !mcpToolsEqual(refreshed.Tools, newTools) {
		t.Fatalf("refreshed tools = %+v, want %+v", refreshed.Tools, newTools)
	}
	if refreshed.ToolsFetchedAt == nil || !refreshed.ToolsFetchedAt.After(oldTime) {
		t.Fatalf("ToolsFetchedAt after refresh = %v, want after %v", refreshed.ToolsFetchedAt, oldTime)
	}
	if !refreshed.Enabled || !refreshed.IsGlobal || refreshed.AutoRun {
		t.Fatalf("refresh reset settings: %+v", refreshed)
	}
	if len(refreshed.Overrides) != 1 || refreshed.Overrides[0].ClusterID != staging.ID || refreshed.Overrides[0].Included {
		t.Fatalf("refresh changed overrides: %+v", refreshed.Overrides)
	}
	if _, err := db.RefreshMCPServerTools(ctx, uuid.New(), newTools, user.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refresh unknown error = %v, want ErrNotFound", err)
	}
	if _, err := db.UpdateMCPServerSettings(ctx, uuid.New(), mcpSettings(true, true, false, user.ID)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("settings unknown error = %v, want ErrNotFound", err)
	}
}

func TestSetClusterMCPServersReplacesOverrides(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := mcpTestUser(t, db, "mcp-picks@example.com")
	prod := mcpTestCluster(t, db, "mcp-picks-prod")

	a := mustCreateMCPServer(t, db, user.ID, "alpha", true, true, mcpTools("alpha", 1))
	b := mustCreateMCPServer(t, db, user.ID, "beta", true, false, mcpTools("beta", 1))

	// Choosing the opposite of each default inserts override rows.
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{a.ID: false, b.ID: true}); err != nil {
		t.Fatalf("SetClusterMCPServers: %v", err)
	}
	fetchedA, err := db.GetMCPServer(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetMCPServer alpha: %v", err)
	}
	if len(fetchedA.Overrides) != 1 || fetchedA.Overrides[0].ClusterID != prod.ID || fetchedA.Overrides[0].Included {
		t.Fatalf("alpha overrides = %+v, want one included=false", fetchedA.Overrides)
	}
	fetchedB, err := db.GetMCPServer(ctx, b.ID)
	if err != nil {
		t.Fatalf("GetMCPServer beta: %v", err)
	}
	if len(fetchedB.Overrides) != 1 || fetchedB.Overrides[0].ClusterID != prod.ID || !fetchedB.Overrides[0].Included {
		t.Fatalf("beta overrides = %+v, want one included=true", fetchedB.Overrides)
	}

	// Choosing each server's default removes every override row.
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{a.ID: true, b.ID: false}); err != nil {
		t.Fatalf("SetClusterMCPServers defaults: %v", err)
	}
	fetchedA, err = db.GetMCPServer(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetMCPServer alpha after defaults: %v", err)
	}
	if len(fetchedA.Overrides) != 0 {
		t.Fatalf("alpha overrides after defaults = %+v, want none", fetchedA.Overrides)
	}
	fetchedB, err = db.GetMCPServer(ctx, b.ID)
	if err != nil {
		t.Fatalf("GetMCPServer beta after defaults: %v", err)
	}
	if len(fetchedB.Overrides) != 0 {
		t.Fatalf("beta overrides after defaults = %+v, want none", fetchedB.Overrides)
	}

	// Choices for disabled servers are ignored: no row is created...
	disabledNonGlobal := mustCreateMCPServer(t, db, user.ID, "gamma", true, false, mcpTools("gamma", 1))
	if _, err := db.UpdateMCPServerSettings(ctx, disabledNonGlobal.ID, mcpSettings(false, false, false, user.ID)); err != nil {
		t.Fatalf("disable gamma: %v", err)
	}
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{disabledNonGlobal.ID: true}); err != nil {
		t.Fatalf("SetClusterMCPServers disabled choice: %v", err)
	}
	fetchedG, err := db.GetMCPServer(ctx, disabledNonGlobal.ID)
	if err != nil {
		t.Fatalf("GetMCPServer gamma: %v", err)
	}
	if len(fetchedG.Overrides) != 0 {
		t.Fatalf("disabled server gained overrides = %+v", fetchedG.Overrides)
	}

	// ...and an existing row on a disabled server is preserved.
	disabledGlobal := mustCreateMCPServer(t, db, user.ID, "delta", true, true, mcpTools("delta", 1))
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{disabledGlobal.ID: false}); err != nil {
		t.Fatalf("override delta off on prod: %v", err)
	}
	if _, err := db.UpdateMCPServerSettings(ctx, disabledGlobal.ID, mcpSettings(false, true, false, user.ID)); err != nil {
		t.Fatalf("disable delta: %v", err)
	}
	// Choosing true equals delta's global default and would delete the row if handled.
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{disabledGlobal.ID: true}); err != nil {
		t.Fatalf("SetClusterMCPServers disabled delta choice: %v", err)
	}
	fetchedD, err := db.GetMCPServer(ctx, disabledGlobal.ID)
	if err != nil {
		t.Fatalf("GetMCPServer delta: %v", err)
	}
	if len(fetchedD.Overrides) != 1 || fetchedD.Overrides[0].ClusterID != prod.ID || fetchedD.Overrides[0].Included {
		t.Fatalf("disabled server overrides = %+v, want included=false preserved", fetchedD.Overrides)
	}

	// Enabled servers omitted from choices keep their existing override.
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{a.ID: false}); err != nil {
		t.Fatalf("SetClusterMCPServers override alpha: %v", err)
	}
	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{b.ID: true}); err != nil {
		t.Fatalf("SetClusterMCPServers partial choices: %v", err)
	}
	fetchedA, err = db.GetMCPServer(ctx, a.ID)
	if err != nil {
		t.Fatalf("GetMCPServer alpha after partial save: %v", err)
	}
	if len(fetchedA.Overrides) != 1 || fetchedA.Overrides[0].ClusterID != prod.ID || fetchedA.Overrides[0].Included {
		t.Fatalf("omitted alpha overrides = %+v, want included=false preserved", fetchedA.Overrides)
	}
	fetchedB, err = db.GetMCPServer(ctx, b.ID)
	if err != nil {
		t.Fatalf("GetMCPServer beta after partial save: %v", err)
	}
	if len(fetchedB.Overrides) != 1 || !fetchedB.Overrides[0].Included {
		t.Fatalf("beta overrides after partial save = %+v, want included=true", fetchedB.Overrides)
	}

	if err := db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{uuid.New(): true}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown server error = %v, want ErrNotFound", err)
	}
	if err := db.SetClusterMCPServers(ctx, uuid.New(), map[uuid.UUID]bool{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown cluster error = %v, want ErrNotFound", err)
	}
}

func TestMCPToolCap(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := mcpTestUser(t, db, "mcp-cap@example.com")
	prod := mcpTestCluster(t, db, "prod")

	big := mustCreateMCPServer(t, db, user.ID, "big", true, true, mcpTools("big", 64))

	_, err := db.CreateMCPServer(ctx, store.CreateMCPServerParams{
		Name: "small", Description: "small description", URL: "https://small.example.test/mcp",
		HeadersEnc: "enc", Enabled: true, Global: true,
		Tools: mcpTools("small", 1), CreatedBy: user.ID,
	})
	requireMCPToolLimit(t, err, "prod", 65)
	listed, err := db.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != big.ID {
		t.Fatalf("servers after failed create = %+v, want only big", listed)
	}

	small := mustCreateMCPServer(t, db, user.ID, "small", true, false, mcpTools("small", 1))

	_, err = db.UpdateMCPServerSettings(ctx, small.ID, mcpSettings(true, true, false, user.ID))
	requireMCPToolLimit(t, err, "prod", 65)
	unchanged, err := db.GetMCPServer(ctx, small.ID)
	if err != nil {
		t.Fatalf("GetMCPServer small: %v", err)
	}
	if unchanged.IsGlobal || !unchanged.Enabled {
		t.Fatalf("small settings after failed global = %+v, want enabled+not global", unchanged)
	}

	err = db.SetClusterMCPServers(ctx, prod.ID, map[uuid.UUID]bool{small.ID: true})
	requireMCPToolLimit(t, err, "prod", 65)
	unchanged, err = db.GetMCPServer(ctx, small.ID)
	if err != nil {
		t.Fatalf("GetMCPServer small after failed pick: %v", err)
	}
	if len(unchanged.Overrides) != 0 {
		t.Fatalf("small overrides after failed pick = %+v, want none", unchanged.Overrides)
	}
	effective, err := db.ListEffectiveMCPServers(ctx, prod.ID)
	if err != nil {
		t.Fatalf("ListEffectiveMCPServers: %v", err)
	}
	if got := effectiveMCPNames(effective); len(got) != 1 || got[0] != "big" {
		t.Fatalf("prod effective after failed pick = %v, want [big]", got)
	}

	// A zero-tool server contributes no tools and is allowed at the cap.
	_ = mustCreateMCPServer(t, db, user.ID, "zero", true, true, nil)

	// Disabling the big server makes the pending change pass.
	disabledBig, err := db.UpdateMCPServerSettings(ctx, big.ID, mcpSettings(false, true, false, user.ID))
	if err != nil {
		t.Fatalf("disable big: %v", err)
	}
	if disabledBig.Enabled {
		t.Fatalf("big still enabled after disable: %+v", disabledBig)
	}
	smallGlobal, err := db.UpdateMCPServerSettings(ctx, small.ID, mcpSettings(true, true, false, user.ID))
	if err != nil {
		t.Fatalf("settings global after disabling big: %v", err)
	}
	if !smallGlobal.IsGlobal {
		t.Fatalf("small global after disabling big = %+v, want true", smallGlobal)
	}

	// Fill prod to exactly 64 effective tools (small 1 + filler 63).
	filler := mustCreateMCPServer(t, db, user.ID, "filler", true, true, mcpTools("filler", 63))

	_, err = db.UpdateMCPServerConnection(ctx, small.ID, store.UpdateMCPServerConnectionParams{
		Name: "small", Description: "small changed", URL: "https://small.example.test/mcp-v2",
		HeadersEnc: "enc2", Tools: mcpTools("small", 2), UpdatedBy: user.ID,
	})
	requireMCPToolLimit(t, err, "prod", 65)
	unchanged, err = db.GetMCPServer(ctx, small.ID)
	if err != nil {
		t.Fatalf("GetMCPServer small after failed connection update: %v", err)
	}
	if len(unchanged.Tools) != 1 || unchanged.Description != "small description" ||
		unchanged.URL != "https://small.example.test/mcp" || unchanged.HeadersEnc != "enc" {
		t.Fatalf("small changed after failed connection update: %+v", unchanged)
	}

	_, err = db.RefreshMCPServerTools(ctx, small.ID, mcpTools("small", 2), user.ID)
	requireMCPToolLimit(t, err, "prod", 65)
	unchanged, err = db.GetMCPServer(ctx, small.ID)
	if err != nil {
		t.Fatalf("GetMCPServer small after failed refresh: %v", err)
	}
	if len(unchanged.Tools) != 1 {
		t.Fatalf("small tools after failed refresh = %d, want 1", len(unchanged.Tools))
	}

	// Disabling the filler makes the connection update fit under the cap.
	if _, err := db.UpdateMCPServerSettings(ctx, filler.ID, mcpSettings(false, true, false, user.ID)); err != nil {
		t.Fatalf("disable filler: %v", err)
	}
	updated, err := db.UpdateMCPServerConnection(ctx, small.ID, store.UpdateMCPServerConnectionParams{
		Name: "small", Description: "small description", URL: "https://small.example.test/mcp",
		HeadersEnc: "enc", Tools: mcpTools("small", 2), UpdatedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("connection update after disabling filler: %v", err)
	}
	if len(updated.Tools) != 2 {
		t.Fatalf("small tools after allowed connection update = %d, want 2", len(updated.Tools))
	}
}

func TestMCPToolCapFirstClusterByName(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	user := mcpTestUser(t, db, "mcp-cap-order@example.com")
	alpha := mcpTestCluster(t, db, "alpha-cluster")
	beta := mcpTestCluster(t, db, "beta-cluster")

	big := mustCreateMCPServer(t, db, user.ID, "big", true, true, mcpTools("big", 64))

	smallParams := store.CreateMCPServerParams{
		Name: "small", Description: "small description", URL: "https://small.example.test/mcp",
		HeadersEnc: "enc", Enabled: true, Global: true,
		Tools: mcpTools("small", 1), CreatedBy: user.ID,
	}
	_, err := db.CreateMCPServer(ctx, smallParams)
	requireMCPToolLimit(t, err, "alpha-cluster", 65)

	// Turning big off on alpha-cluster leaves only beta-cluster over the cap.
	if err := db.SetClusterMCPServers(ctx, alpha.ID, map[uuid.UUID]bool{big.ID: false}); err != nil {
		t.Fatalf("override big off on alpha: %v", err)
	}
	_, err = db.CreateMCPServer(ctx, smallParams)
	requireMCPToolLimit(t, err, "beta-cluster", 65)

	// Picking the small server passes on alpha-cluster and is rejected on beta-cluster.
	small := mustCreateMCPServer(t, db, user.ID, "small", true, false, mcpTools("small", 1))
	if err := db.SetClusterMCPServers(ctx, alpha.ID, map[uuid.UUID]bool{small.ID: true}); err != nil {
		t.Fatalf("pick small on alpha: %v", err)
	}
	err = db.SetClusterMCPServers(ctx, beta.ID, map[uuid.UUID]bool{small.ID: true})
	requireMCPToolLimit(t, err, "beta-cluster", 65)
}
