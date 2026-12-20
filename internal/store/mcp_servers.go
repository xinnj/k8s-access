package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// MaxEffectiveMCPToolsPerCluster caps how many MCP tools a single cluster can offer.
const MaxEffectiveMCPToolsPerCluster = 64

// ErrMCPNameExists is returned when an MCP server create or connection update reuses a name.
var ErrMCPNameExists = errors.New("mcp server name already exists")

// MCPToolLimitError reports that a change would make a cluster exceed the effective MCP tool cap.
type MCPToolLimitError struct {
	ClusterName string
	Count       int
}

func (e *MCPToolLimitError) Error() string {
	return fmt.Sprintf("%s would have %d effective MCP tools; the maximum is %d",
		e.ClusterName, e.Count, MaxEffectiveMCPToolsPerCluster)
}

// MCPServerTool is one cached tool discovered from an MCP server.
type MCPServerTool struct {
	Name         string          `json:"name"`
	ProviderName string          `json:"provider_name"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"input_schema"`
	ReadOnly     bool            `json:"read_only"`
}

// MCPClusterRef is one per-cluster override row of an MCP server.
type MCPClusterRef struct {
	ClusterID   uuid.UUID
	ClusterName string
	Included    bool
}

// MCPServer is an administrator-registered external MCP server.
type MCPServer struct {
	ID             uuid.UUID
	Name           string
	Description    string
	URL            string
	HeadersEnc     string
	Enabled        bool
	IsGlobal       bool
	AutoRun        bool
	Tools          []MCPServerTool
	ToolsFetchedAt *time.Time
	Overrides      []MCPClusterRef
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// CreateMCPServerParams describes an MCP server to insert.
type CreateMCPServerParams struct {
	Name        string
	Description string
	URL         string
	HeadersEnc  string
	Enabled     bool
	Global      bool
	AutoRun     bool
	Tools       []MCPServerTool
	CreatedBy   uuid.UUID
}

// UpdateMCPServerConnectionParams describes a connection update. Settings and
// overrides stay; the cached tools are replaced.
type UpdateMCPServerConnectionParams struct {
	Name        string
	Description string
	URL         string
	HeadersEnc  string
	Tools       []MCPServerTool
	UpdatedBy   uuid.UUID
}

// UpdateMCPServerSettingsParams describes a settings-only update.
type UpdateMCPServerSettingsParams struct {
	Enabled   bool
	Global    bool
	AutoRun   bool
	UpdatedBy uuid.UUID
}

// ClusterMCPServerState is one MCP server's availability on a cluster.
type ClusterMCPServerState struct {
	ID          uuid.UUID
	Name        string
	Description string
	Enabled     bool
	IsGlobal    bool
	AutoRun     bool
	ToolCount   int
	Effective   bool
	Overridden  bool
}

// EffectiveMCPServer is an MCP server offered on a cluster, with its cached tools.
type EffectiveMCPServer struct {
	ID          uuid.UUID
	Name        string
	Description string
	AutoRun     bool
	Tools       []MCPServerTool
}

func encodeMCPTools(tools []MCPServerTool) (string, error) {
	if tools == nil {
		tools = []MCPServerTool{}
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return "", fmt.Errorf("encode mcp tools: %w", err)
	}
	return string(encoded), nil
}

func decodeMCPTools(data []byte) ([]MCPServerTool, error) {
	var tools []MCPServerTool
	if err := json.Unmarshal(data, &tools); err != nil {
		return nil, err
	}
	if tools == nil {
		tools = []MCPServerTool{}
	}
	return tools, nil
}

func scanMCPServer(row rowScanner) (*MCPServer, error) {
	var (
		server    MCPServer
		toolsData []byte
	)
	if err := row.Scan(&server.ID, &server.Name, &server.Description, &server.URL,
		&server.HeadersEnc, &server.Enabled, &server.IsGlobal, &server.AutoRun,
		&toolsData, &server.ToolsFetchedAt, &server.CreatedAt, &server.UpdatedAt); err != nil {
		return nil, err
	}
	tools, err := decodeMCPTools(toolsData)
	if err != nil {
		return nil, fmt.Errorf("decode mcp server tools: %w", err)
	}
	server.Tools = tools
	server.Overrides = []MCPClusterRef{}
	return &server, nil
}

func (db *DB) ensureClusterExists(ctx context.Context, clusterID uuid.UUID) error {
	var exists bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM clusters WHERE id = $1)`, clusterID).Scan(&exists); err != nil {
		return fmt.Errorf("load cluster: %w", err)
	}
	if !exists {
		return ErrNotFound
	}
	return nil
}

// ListMCPServers returns every MCP server with its cached tools and overrides.
func (db *DB) ListMCPServers(ctx context.Context) ([]MCPServer, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, name, description, url, headers_enc, enabled, is_global, auto_run,
		       tools, tools_fetched_at, created_at, updated_at
		FROM assistant_mcp_servers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list mcp servers: %w", err)
	}
	defer rows.Close()
	var servers []MCPServer
	index := make(map[uuid.UUID]int)
	for rows.Next() {
		server, err := scanMCPServer(rows)
		if err != nil {
			return nil, fmt.Errorf("scan mcp server: %w", err)
		}
		index[server.ID] = len(servers)
		servers = append(servers, *server)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return servers, nil
	}

	overrideRows, err := db.Pool.Query(ctx, `
		SELECT o.server_id, o.cluster_id, c.name, o.included
		FROM assistant_mcp_server_clusters o
		JOIN clusters c ON c.id = o.cluster_id
		ORDER BY o.server_id, c.name`)
	if err != nil {
		return nil, fmt.Errorf("list mcp server overrides: %w", err)
	}
	defer overrideRows.Close()
	for overrideRows.Next() {
		var serverID uuid.UUID
		var ref MCPClusterRef
		if err := overrideRows.Scan(&serverID, &ref.ClusterID, &ref.ClusterName, &ref.Included); err != nil {
			return nil, fmt.Errorf("scan mcp server override: %w", err)
		}
		if i, ok := index[serverID]; ok {
			servers[i].Overrides = append(servers[i].Overrides, ref)
		}
	}
	if err := overrideRows.Err(); err != nil {
		return nil, err
	}
	return servers, nil
}

// GetMCPServer returns one MCP server with its cached tools and overrides.
func (db *DB) GetMCPServer(ctx context.Context, id uuid.UUID) (*MCPServer, error) {
	server, err := scanMCPServer(db.Pool.QueryRow(ctx, `
		SELECT id, name, description, url, headers_enc, enabled, is_global, auto_run,
		       tools, tools_fetched_at, created_at, updated_at
		FROM assistant_mcp_servers WHERE id = $1`, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get mcp server: %w", err)
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT o.cluster_id, c.name, o.included
		FROM assistant_mcp_server_clusters o
		JOIN clusters c ON c.id = o.cluster_id
		WHERE o.server_id = $1 ORDER BY c.name`, id)
	if err != nil {
		return nil, fmt.Errorf("get mcp server overrides: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ref MCPClusterRef
		if err := rows.Scan(&ref.ClusterID, &ref.ClusterName, &ref.Included); err != nil {
			return nil, fmt.Errorf("scan mcp server override: %w", err)
		}
		server.Overrides = append(server.Overrides, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return server, nil
}

// CreateMCPServer inserts a server with its initial tool cache.
func (db *DB) CreateMCPServer(ctx context.Context, p CreateMCPServerParams) (*MCPServer, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	toolsJSON, err := encodeMCPTools(p.Tools)
	if err != nil {
		return nil, err
	}
	id := uuid.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO assistant_mcp_servers
			(id, name, description, url, headers_enc, enabled, is_global, auto_run,
			 tools, tools_fetched_at, created_by, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, now(), $10, $10)`,
		id, p.Name, p.Description, p.URL, p.HeadersEnc,
		p.Enabled, p.Global, p.AutoRun, toolsJSON, p.CreatedBy); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrMCPNameExists
		}
		return nil, fmt.Errorf("insert mcp server: %w", err)
	}
	if p.Enabled && p.Global {
		if err := checkMCPToolCap(ctx, tx); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return db.GetMCPServer(ctx, id)
}

// UpdateMCPServerConnection changes a server's connection fields and tool cache.
// Settings and overrides stay.
func (db *DB) UpdateMCPServerConnection(ctx context.Context, id uuid.UUID, p UpdateMCPServerConnectionParams) (*MCPServer, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	toolsJSON, err := encodeMCPTools(p.Tools)
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE assistant_mcp_servers
		SET name = $2, description = $3, url = $4, headers_enc = $5,
		    tools = $6::jsonb, tools_fetched_at = now(),
		    updated_by = $7, updated_at = now()
		WHERE id = $1`,
		id, p.Name, p.Description, p.URL, p.HeadersEnc, toolsJSON, p.UpdatedBy)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrMCPNameExists
		}
		return nil, fmt.Errorf("update mcp server connection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	if err := checkMCPToolCap(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return db.GetMCPServer(ctx, id)
}

// UpdateMCPServerSettings changes Enabled, Global and AutoRun when no cluster
// would exceed the effective tool cap.
func (db *DB) UpdateMCPServerSettings(ctx context.Context, id uuid.UUID, p UpdateMCPServerSettingsParams) (*MCPServer, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked int
	if err := tx.QueryRow(ctx, `
		SELECT 1 FROM assistant_mcp_servers WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("load mcp server: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE assistant_mcp_servers
		SET enabled = $2, is_global = $3, auto_run = $4, updated_by = $5, updated_at = now()
		WHERE id = $1`, id, p.Enabled, p.Global, p.AutoRun, p.UpdatedBy); err != nil {
		return nil, fmt.Errorf("update mcp server settings: %w", err)
	}
	if err := checkMCPToolCap(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return db.GetMCPServer(ctx, id)
}

// RefreshMCPServerTools replaces a server's cached tools when no cluster would
// exceed the effective tool cap.
func (db *DB) RefreshMCPServerTools(ctx context.Context, id uuid.UUID, tools []MCPServerTool, updatedBy uuid.UUID) (*MCPServer, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	toolsJSON, err := encodeMCPTools(tools)
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE assistant_mcp_servers
		SET tools = $2::jsonb, tools_fetched_at = now(), updated_by = $3, updated_at = now()
		WHERE id = $1`, id, toolsJSON, updatedBy)
	if err != nil {
		return nil, fmt.Errorf("refresh mcp server tools: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	if err := checkMCPToolCap(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return db.GetMCPServer(ctx, id)
}

// DeleteMCPServer removes a server and its cluster overrides.
func (db *DB) DeleteMCPServer(ctx context.Context, id uuid.UUID) error {
	tag, err := db.Pool.Exec(ctx, `DELETE FROM assistant_mcp_servers WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete mcp server: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListClusterMCPServers returns every MCP server with its effective and override
// state for a cluster.
func (db *DB) ListClusterMCPServers(ctx context.Context, clusterID uuid.UUID) ([]ClusterMCPServerState, error) {
	if err := db.ensureClusterExists(ctx, clusterID); err != nil {
		return nil, err
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT s.id, s.name, s.description, s.enabled, s.is_global, s.auto_run,
		       jsonb_array_length(s.tools) AS tool_count,
		       s.enabled AND COALESCE(o.included, s.is_global) AS effective,
		       o.server_id IS NOT NULL AS overridden
		FROM assistant_mcp_servers s
		LEFT JOIN assistant_mcp_server_clusters o
		  ON o.server_id = s.id AND o.cluster_id = $1
		ORDER BY s.name`, clusterID)
	if err != nil {
		return nil, fmt.Errorf("list cluster mcp servers: %w", err)
	}
	defer rows.Close()
	var states []ClusterMCPServerState
	for rows.Next() {
		var state ClusterMCPServerState
		if err := rows.Scan(&state.ID, &state.Name, &state.Description,
			&state.Enabled, &state.IsGlobal, &state.AutoRun, &state.ToolCount,
			&state.Effective, &state.Overridden); err != nil {
			return nil, fmt.Errorf("scan cluster mcp server: %w", err)
		}
		states = append(states, state)
	}
	return states, rows.Err()
}

// SetClusterMCPServers applies a cluster's choices. choices maps server id to the
// final on/off choice for the enabled servers in the request; a choice equal to
// the server's global default clears its override, choices for disabled servers
// are ignored (their rows stay), and enabled servers omitted from choices keep
// their existing override.
func (db *DB) SetClusterMCPServers(ctx context.Context, clusterID uuid.UUID, choices map[uuid.UUID]bool) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var clusterName string
	if err := tx.QueryRow(ctx, `SELECT name FROM clusters WHERE id = $1`, clusterID).Scan(&clusterName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("load cluster: %w", err)
	}
	type serverInfo struct {
		enabled  bool
		isGlobal bool
	}
	servers := map[uuid.UUID]serverInfo{}
	rows, err := tx.Query(ctx, `SELECT id, enabled, is_global FROM assistant_mcp_servers`)
	if err != nil {
		return fmt.Errorf("load mcp servers: %w", err)
	}
	for rows.Next() {
		var (
			id     uuid.UUID
			server serverInfo
		)
		if err := rows.Scan(&id, &server.enabled, &server.isGlobal); err != nil {
			rows.Close()
			return fmt.Errorf("scan mcp server: %w", err)
		}
		servers[id] = server
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for id := range choices {
		if _, ok := servers[id]; !ok {
			return ErrNotFound
		}
	}
	ids := make([]uuid.UUID, 0, len(choices))
	for id := range choices {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	for _, id := range ids {
		server := servers[id]
		if !server.enabled {
			continue
		}
		choice := choices[id]
		if choice == server.isGlobal {
			if _, err := tx.Exec(ctx, `
				DELETE FROM assistant_mcp_server_clusters
				WHERE server_id = $1 AND cluster_id = $2`, id, clusterID); err != nil {
				return fmt.Errorf("clear cluster mcp server override: %w", err)
			}
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO assistant_mcp_server_clusters (server_id, cluster_id, included)
			VALUES ($1, $2, $3)
			ON CONFLICT (server_id, cluster_id) DO UPDATE SET included = EXCLUDED.included`,
			id, clusterID, choice); err != nil {
			return fmt.Errorf("insert cluster mcp server: %w", err)
		}
	}
	if err := checkMCPToolCap(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ListEffectiveMCPServers returns the enabled, global-or-picked MCP servers of a cluster.
func (db *DB) ListEffectiveMCPServers(ctx context.Context, clusterID uuid.UUID) ([]EffectiveMCPServer, error) {
	if err := db.ensureClusterExists(ctx, clusterID); err != nil {
		return nil, err
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT s.id, s.name, s.description, s.auto_run, s.tools
		FROM assistant_mcp_servers s
		LEFT JOIN assistant_mcp_server_clusters o
		  ON o.server_id = s.id AND o.cluster_id = $1
		WHERE s.enabled AND COALESCE(o.included, s.is_global)
		ORDER BY s.name`, clusterID)
	if err != nil {
		return nil, fmt.Errorf("list effective mcp servers: %w", err)
	}
	defer rows.Close()
	var servers []EffectiveMCPServer
	for rows.Next() {
		var (
			server    EffectiveMCPServer
			toolsData []byte
		)
		if err := rows.Scan(&server.ID, &server.Name, &server.Description,
			&server.AutoRun, &toolsData); err != nil {
			return nil, fmt.Errorf("scan effective mcp server: %w", err)
		}
		tools, err := decodeMCPTools(toolsData)
		if err != nil {
			return nil, fmt.Errorf("decode effective mcp server tools: %w", err)
		}
		server.Tools = tools
		servers = append(servers, server)
	}
	return servers, rows.Err()
}

// checkMCPToolCap counts effective tools on every cluster in the transaction's
// current state and returns the first over-cap cluster ordered by cluster name.
func checkMCPToolCap(ctx context.Context, tx pgx.Tx) error {
	type clusterInfo struct {
		id   uuid.UUID
		name string
	}
	clusterRows, err := tx.Query(ctx, `SELECT id, name FROM clusters ORDER BY name`)
	if err != nil {
		return fmt.Errorf("load clusters: %w", err)
	}
	var clusters []clusterInfo
	for clusterRows.Next() {
		var cluster clusterInfo
		if err := clusterRows.Scan(&cluster.id, &cluster.name); err != nil {
			clusterRows.Close()
			return fmt.Errorf("scan cluster: %w", err)
		}
		clusters = append(clusters, cluster)
	}
	if err := clusterRows.Err(); err != nil {
		clusterRows.Close()
		return err
	}
	clusterRows.Close()

	type serverInfo struct {
		id        uuid.UUID
		enabled   bool
		isGlobal  bool
		toolCount int
	}
	serverRows, err := tx.Query(ctx, `
		SELECT id, enabled, is_global, jsonb_array_length(tools)
		FROM assistant_mcp_servers`)
	if err != nil {
		return fmt.Errorf("load mcp servers: %w", err)
	}
	var servers []serverInfo
	for serverRows.Next() {
		var server serverInfo
		if err := serverRows.Scan(&server.id, &server.enabled, &server.isGlobal, &server.toolCount); err != nil {
			serverRows.Close()
			return fmt.Errorf("scan mcp server: %w", err)
		}
		servers = append(servers, server)
	}
	if err := serverRows.Err(); err != nil {
		serverRows.Close()
		return err
	}
	serverRows.Close()

	overrideRows, err := tx.Query(ctx, `
		SELECT server_id, cluster_id, included FROM assistant_mcp_server_clusters`)
	if err != nil {
		return fmt.Errorf("load mcp server overrides: %w", err)
	}
	overrides := map[uuid.UUID]map[uuid.UUID]bool{}
	for overrideRows.Next() {
		var serverID, clusterID uuid.UUID
		var included bool
		if err := overrideRows.Scan(&serverID, &clusterID, &included); err != nil {
			overrideRows.Close()
			return fmt.Errorf("scan mcp server override: %w", err)
		}
		if overrides[clusterID] == nil {
			overrides[clusterID] = map[uuid.UUID]bool{}
		}
		overrides[clusterID][serverID] = included
	}
	if err := overrideRows.Err(); err != nil {
		overrideRows.Close()
		return err
	}
	overrideRows.Close()

	for _, cluster := range clusters {
		count := 0
		for _, server := range servers {
			if !server.enabled {
				continue
			}
			effective := server.isGlobal
			if included, ok := overrides[cluster.id][server.id]; ok {
				effective = included
			}
			if effective {
				count += server.toolCount
			}
		}
		if count > MaxEffectiveMCPToolsPerCluster {
			return &MCPToolLimitError{ClusterName: cluster.name, Count: count}
		}
	}
	return nil
}
