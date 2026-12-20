package portal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/mcp"
	"github.com/xinnj/k8s-access/internal/store"
)

const (
	maxMCPServerNameLen    = 32
	maxMCPDescriptionRunes = 200
	maxMCPHeaders          = 20
	maxMCPHeaderNameLen    = 64
	maxMCPHeaderValueBytes = 4 * 1024
)

var (
	mcpDiscoveryTimeout  = 10 * time.Second
	mcpServerNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	mcpHeaderNamePattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

	errEncryptionNotConfigured = errors.New("encryption is not configured")
)

// mcpHeader is one static header stored encrypted with the server and sent on
// every request. Values are write-only in the admin API.
type mcpHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type adminMCPHeaderResponse struct {
	Name string `json:"name"`
	Hint string `json:"hint"`
}

type adminMCPToolResponse struct {
	Name         string `json:"name"`
	ProviderName string `json:"provider_name"`
	Description  string `json:"description"`
	ReadOnly     bool   `json:"read_only"`
}

type adminMCPOverrideResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Included bool   `json:"included"`
}

type adminMCPServerResponse struct {
	ID          string                     `json:"id"`
	Name        string                     `json:"name"`
	Description string                     `json:"description"`
	URL         string                     `json:"url"`
	Enabled     bool                       `json:"enabled"`
	Global      bool                       `json:"global"`
	AutoRun     bool                       `json:"auto_run"`
	Headers     []adminMCPHeaderResponse   `json:"headers"`
	Tools       []adminMCPToolResponse     `json:"tools"`
	Overrides   []adminMCPOverrideResponse `json:"overrides"`
	CreatedAt   time.Time                  `json:"created_at"`
	UpdatedAt   time.Time                  `json:"updated_at"`
}

type adminClusterMCPServerResponse struct {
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

func (s *Server) adminMCPServerToResponse(server *store.MCPServer) adminMCPServerResponse {
	response := adminMCPServerResponse{
		ID:          server.ID.String(),
		Name:        server.Name,
		Description: server.Description,
		URL:         server.URL,
		Enabled:     server.Enabled,
		Global:      server.IsGlobal,
		AutoRun:     server.AutoRun,
		Headers:     make([]adminMCPHeaderResponse, 0),
		Tools:       make([]adminMCPToolResponse, 0, len(server.Tools)),
		Overrides:   make([]adminMCPOverrideResponse, 0, len(server.Overrides)),
		CreatedAt:   server.CreatedAt,
		UpdatedAt:   server.UpdatedAt,
	}
	headers, err := s.decryptMCPHeaders(server.HeadersEnc)
	if err != nil && server.HeadersEnc != "" {
		s.logger.Warn("could not decrypt MCP server headers", "server", server.ID.String(), "error", err)
	}
	for _, header := range headers {
		response.Headers = append(response.Headers, adminMCPHeaderResponse{
			Name: header.Name,
			Hint: apiKeyHint(header.Value),
		})
	}
	for _, tool := range server.Tools {
		response.Tools = append(response.Tools, adminMCPToolResponse{
			Name:         tool.Name,
			ProviderName: tool.ProviderName,
			Description:  tool.Description,
			ReadOnly:     tool.ReadOnly,
		})
	}
	for _, override := range server.Overrides {
		response.Overrides = append(response.Overrides, adminMCPOverrideResponse{
			ID:       override.ClusterID.String(),
			Name:     override.ClusterName,
			Included: override.Included,
		})
	}
	return response
}

func clusterMCPStatesToResponse(states []store.ClusterMCPServerState) []adminClusterMCPServerResponse {
	list := make([]adminClusterMCPServerResponse, 0, len(states))
	for _, state := range states {
		list = append(list, adminClusterMCPServerResponse{
			ID:          state.ID.String(),
			Name:        state.Name,
			Description: state.Description,
			Enabled:     state.Enabled,
			Global:      state.IsGlobal,
			AutoRun:     state.AutoRun,
			ToolCount:   state.ToolCount,
			Effective:   state.Effective,
			Overridden:  state.Overridden,
		})
	}
	return list
}

func (s *Server) mcpServerAuditDetail(server *store.MCPServer) map[string]any {
	headerNames := make([]string, 0)
	if headers, err := s.decryptMCPHeaders(server.HeadersEnc); err == nil {
		for _, header := range headers {
			headerNames = append(headerNames, header.Name)
		}
	}
	return map[string]any{
		"name":         server.Name,
		"url":          server.URL,
		"enabled":      server.Enabled,
		"global":       server.IsGlobal,
		"auto_run":     server.AutoRun,
		"tools":        len(server.Tools),
		"header_names": headerNames,
		"overrides":    len(server.Overrides),
	}
}

func validateMCPServerName(name string) error {
	if name == "" || len(name) > maxMCPServerNameLen || !mcpServerNamePattern.MatchString(name) {
		return errors.New("mcp server name is invalid")
	}
	return nil
}

func validateMCPDescription(description string) error {
	if utf8.RuneCountInString(description) > maxMCPDescriptionRunes {
		return errors.New("description is too long (max 200 characters)")
	}
	return nil
}

func validateMCPURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return errors.New("url must be an https URL")
	}
	switch parsed.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopback(parsed.Hostname()) {
			return nil
		}
	}
	return errors.New("url must be an https URL")
}

func validateMCPHeaderList(headers []mcpHeader) error {
	if len(headers) > maxMCPHeaders {
		return errors.New("too many headers (max 20)")
	}
	seen := make(map[string]bool, len(headers))
	for _, header := range headers {
		if header.Name == "" || len(header.Name) > maxMCPHeaderNameLen ||
			!mcpHeaderNamePattern.MatchString(header.Name) {
			return errors.New("header name is invalid")
		}
		key := strings.ToLower(header.Name)
		if seen[key] {
			return fmt.Errorf("duplicate header name: %s", header.Name)
		}
		seen[key] = true
		if len(header.Value) > maxMCPHeaderValueBytes {
			return errors.New("header value is too long (max 4 KiB)")
		}
	}
	return nil
}

// resolveMCPHeaders applies the update rule: an entry with an empty value keeps the
// stored value for the same header name (case-insensitive) and a new name requires a
// value. Headers omitted from incoming are removed.
func resolveMCPHeaders(incoming, stored []mcpHeader) ([]mcpHeader, error) {
	storedByName := make(map[string]mcpHeader, len(stored))
	for _, header := range stored {
		storedByName[strings.ToLower(header.Name)] = header
	}
	resolved := make([]mcpHeader, 0, len(incoming))
	for _, header := range incoming {
		if header.Value == "" {
			existing, ok := storedByName[strings.ToLower(header.Name)]
			if !ok {
				return nil, fmt.Errorf("header value is required for %s", header.Name)
			}
			resolved = append(resolved, mcpHeader{Name: existing.Name, Value: existing.Value})
			continue
		}
		resolved = append(resolved, mcpHeader{Name: header.Name, Value: header.Value})
	}
	return resolved, nil
}

func anyMCPHeaderValueEmpty(headers []mcpHeader) bool {
	for _, header := range headers {
		if header.Value == "" {
			return true
		}
	}
	return false
}

func validateMCPConnection(name, description, rawURL string, headers []mcpHeader) error {
	if err := validateMCPServerName(name); err != nil {
		return err
	}
	if err := validateMCPDescription(description); err != nil {
		return err
	}
	if err := validateMCPURL(rawURL); err != nil {
		return err
	}
	return validateMCPHeaderList(headers)
}

func (s *Server) encryptMCPHeaders(headers []mcpHeader) (string, error) {
	if s.cipher == nil {
		return "", errEncryptionNotConfigured
	}
	if headers == nil {
		headers = []mcpHeader{}
	}
	encoded, err := json.Marshal(headers)
	if err != nil {
		return "", fmt.Errorf("encode mcp headers: %w", err)
	}
	encrypted, err := s.cipher.Encrypt(encoded)
	if err != nil {
		return "", fmt.Errorf("encrypt mcp headers: %w", err)
	}
	return encrypted, nil
}

func (s *Server) decryptMCPHeaders(enc string) ([]mcpHeader, error) {
	if enc == "" {
		return []mcpHeader{}, nil
	}
	if s.cipher == nil {
		return nil, errEncryptionNotConfigured
	}
	plaintext, err := s.cipher.Decrypt(enc)
	if err != nil {
		return nil, fmt.Errorf("decrypt mcp headers: %w", err)
	}
	var headers []mcpHeader
	if err := json.Unmarshal(plaintext, &headers); err != nil {
		return nil, fmt.Errorf("decode mcp headers: %w", err)
	}
	if headers == nil {
		headers = []mcpHeader{}
	}
	return headers, nil
}

func toMCPHeaders(headers []mcpHeader) []mcp.Header {
	converted := make([]mcp.Header, 0, len(headers))
	for _, header := range headers {
		converted = append(converted, mcp.Header{Name: header.Name, Value: header.Value})
	}
	return converted
}

func (s *Server) discoverMCPTools(ctx context.Context, serverName, rawURL string, headers []mcpHeader) ([]store.MCPServerTool, error) {
	discoverCtx, cancel := context.WithTimeout(ctx, mcpDiscoveryTimeout)
	defer cancel()
	tools, err := mcp.NewClient(rawURL, toMCPHeaders(headers)).Discover(discoverCtx, serverName)
	if err != nil {
		return nil, err
	}
	result := make([]store.MCPServerTool, 0, len(tools))
	for _, tool := range tools {
		result = append(result, store.MCPServerTool{
			Name:         tool.Name,
			ProviderName: tool.ProviderName,
			Description:  tool.Description,
			InputSchema:  tool.InputSchema,
			ReadOnly:     tool.ReadOnly,
		})
	}
	return result, nil
}

type mcpConnectionRequest struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	URL         string      `json:"url"`
	Headers     []mcpHeader `json:"headers"`
}

type mcpCreateRequest struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	URL         string      `json:"url"`
	Headers     []mcpHeader `json:"headers"`
	Enabled     *bool       `json:"enabled"`
	Global      *bool       `json:"global"`
	AutoRun     *bool       `json:"auto_run"`
}

func normalizeMCPConnection(name, description, rawURL string) (string, string, string) {
	return strings.TrimSpace(name), strings.TrimSpace(description), strings.TrimSpace(rawURL)
}

func (s *Server) handleListMCPServers(w http.ResponseWriter, r *http.Request) {
	servers, err := s.db.ListMCPServers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load MCP servers")
		return
	}
	list := make([]adminMCPServerResponse, 0, len(servers))
	for i := range servers {
		list = append(list, s.adminMCPServerToResponse(&servers[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": list})
}

func (s *Server) handleGetMCPServer(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	server, err := s.db.GetMCPServer(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the MCP server")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": s.adminMCPServerToResponse(server)})
}

func (s *Server) handleCreateMCPServer(w http.ResponseWriter, r *http.Request) {
	var request mcpCreateRequest
	if !readJSON(w, r, &request) {
		return
	}
	name, description, rawURL := normalizeMCPConnection(request.Name, request.Description, request.URL)
	if err := validateMCPConnection(name, description, rawURL, request.Headers); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.cipher == nil {
		writeError(w, http.StatusServiceUnavailable, "encryption is not configured")
		return
	}
	headers, err := resolveMCPHeaders(request.Headers, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	headersEnc, err := s.encryptMCPHeaders(headers)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not encrypt the MCP headers")
		return
	}
	tools, err := s.discoverMCPTools(r.Context(), name, rawURL, headers)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not connect to the MCP server: "+err.Error())
		return
	}
	enabled, global, autoRun := true, false, false
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	if request.Global != nil {
		global = *request.Global
	}
	if request.AutoRun != nil {
		autoRun = *request.AutoRun
	}
	user := userFrom(r.Context())
	created, err := s.db.CreateMCPServer(r.Context(), store.CreateMCPServerParams{
		Name: name, Description: description, URL: rawURL, HeadersEnc: headersEnc,
		Enabled: enabled, Global: global, AutoRun: autoRun, Tools: tools, CreatedBy: user.ID,
	})
	if err != nil {
		var limitErr *store.MCPToolLimitError
		switch {
		case errors.Is(err, store.ErrMCPNameExists):
			writeError(w, http.StatusConflict, "MCP server name already exists")
		case errors.As(err, &limitErr):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "could not save the MCP server")
		}
		return
	}
	s.audit(r.Context(), "assistant.mcp_server.create", "assistant_mcp_server",
		created.ID.String(), s.mcpServerAuditDetail(created))
	writeJSON(w, http.StatusCreated, map[string]any{"server": s.adminMCPServerToResponse(created)})
}

func (s *Server) handleUpdateMCPServerConnection(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request mcpConnectionRequest
	if !readJSON(w, r, &request) {
		return
	}
	name, description, rawURL := normalizeMCPConnection(request.Name, request.Description, request.URL)
	if err := validateMCPConnection(name, description, rawURL, request.Headers); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.cipher == nil {
		writeError(w, http.StatusServiceUnavailable, "encryption is not configured")
		return
	}
	existing, err := s.db.GetMCPServer(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the MCP server")
		return
	}
	storedHeaders, err := s.decryptMCPHeaders(existing.HeadersEnc)
	if err != nil {
		if errors.Is(err, errEncryptionNotConfigured) {
			writeError(w, http.StatusServiceUnavailable, "encryption is not configured")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the MCP server")
		return
	}
	headers, err := resolveMCPHeaders(request.Headers, storedHeaders)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	headersEnc, err := s.encryptMCPHeaders(headers)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not encrypt the MCP headers")
		return
	}
	tools, err := s.discoverMCPTools(r.Context(), name, rawURL, headers)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not connect to the MCP server: "+err.Error())
		return
	}
	user := userFrom(r.Context())
	updated, err := s.db.UpdateMCPServerConnection(r.Context(), id, store.UpdateMCPServerConnectionParams{
		Name: name, Description: description, URL: rawURL, HeadersEnc: headersEnc,
		Tools: tools, UpdatedBy: user.ID,
	})
	if err != nil {
		var limitErr *store.MCPToolLimitError
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "MCP server not found")
		case errors.Is(err, store.ErrMCPNameExists):
			writeError(w, http.StatusConflict, "MCP server name already exists")
		case errors.As(err, &limitErr):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "could not save the MCP server")
		}
		return
	}
	s.audit(r.Context(), "assistant.mcp_server.update", "assistant_mcp_server",
		updated.ID.String(), s.mcpServerAuditDetail(updated))
	writeJSON(w, http.StatusOK, map[string]any{"server": s.adminMCPServerToResponse(updated)})
}

func (s *Server) handlePutMCPServerSettings(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		Enabled *bool `json:"enabled"`
		Global  *bool `json:"global"`
		AutoRun *bool `json:"auto_run"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	if request.Enabled == nil || request.Global == nil || request.AutoRun == nil {
		writeError(w, http.StatusBadRequest, "enabled, global and auto_run are required")
		return
	}
	user := userFrom(r.Context())
	updated, err := s.db.UpdateMCPServerSettings(r.Context(), id, store.UpdateMCPServerSettingsParams{
		Enabled: *request.Enabled, Global: *request.Global, AutoRun: *request.AutoRun, UpdatedBy: user.ID,
	})
	if err != nil {
		var limitErr *store.MCPToolLimitError
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "MCP server not found")
		case errors.As(err, &limitErr):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "could not save the MCP server")
		}
		return
	}
	s.audit(r.Context(), "assistant.mcp_server.settings", "assistant_mcp_server",
		updated.ID.String(), s.mcpServerAuditDetail(updated))
	writeJSON(w, http.StatusOK, map[string]any{"server": s.adminMCPServerToResponse(updated)})
}

func (s *Server) handleRefreshMCPServerTools(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	server, err := s.db.GetMCPServer(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the MCP server")
		return
	}
	headers, err := s.decryptMCPHeaders(server.HeadersEnc)
	if err != nil {
		if errors.Is(err, errEncryptionNotConfigured) {
			writeError(w, http.StatusServiceUnavailable, "encryption is not configured")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the MCP server")
		return
	}
	tools, err := s.discoverMCPTools(r.Context(), server.Name, server.URL, headers)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not connect to the MCP server: "+err.Error())
		return
	}
	user := userFrom(r.Context())
	updated, err := s.db.RefreshMCPServerTools(r.Context(), id, tools, user.ID)
	if err != nil {
		var limitErr *store.MCPToolLimitError
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "MCP server not found")
		case errors.As(err, &limitErr):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "could not refresh the MCP server tools")
		}
		return
	}
	s.audit(r.Context(), "assistant.mcp_server.refresh", "assistant_mcp_server",
		updated.ID.String(), s.mcpServerAuditDetail(updated))
	writeJSON(w, http.StatusOK, map[string]any{"server": s.adminMCPServerToResponse(updated)})
}

func (s *Server) handleDeleteMCPServer(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	server, err := s.db.GetMCPServer(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the MCP server")
		return
	}
	if err := s.db.DeleteMCPServer(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not delete the MCP server")
		return
	}
	s.audit(r.Context(), "assistant.mcp_server.delete", "assistant_mcp_server",
		id.String(), s.mcpServerAuditDetail(server))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestMCPServer(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID      string      `json:"id"`
		URL     string      `json:"url"`
		Headers []mcpHeader `json:"headers"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	rawURL := strings.TrimSpace(request.URL)
	if err := validateMCPURL(rawURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	serverName := "test"
	var stored *store.MCPServer
	if rawID := strings.TrimSpace(request.ID); rawID != "" {
		id, err := uuid.Parse(rawID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid mcp_server_id")
			return
		}
		existing, err := s.db.GetMCPServer(r.Context(), id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "MCP server not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "could not load the MCP server")
			return
		}
		stored = existing
		serverName = existing.Name
	}
	if err := validateMCPHeaderList(request.Headers); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var storedHeaders []mcpHeader
	if stored != nil && (len(request.Headers) == 0 || anyMCPHeaderValueEmpty(request.Headers)) {
		headers, err := s.decryptMCPHeaders(stored.HeadersEnc)
		if err != nil {
			if errors.Is(err, errEncryptionNotConfigured) {
				writeError(w, http.StatusServiceUnavailable, "encryption is not configured")
				return
			}
			writeError(w, http.StatusInternalServerError, "could not load the MCP server")
			return
		}
		storedHeaders = headers
	}
	var headers []mcpHeader
	if len(request.Headers) == 0 {
		headers = storedHeaders
	} else {
		resolved, err := resolveMCPHeaders(request.Headers, storedHeaders)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		headers = resolved
	}
	tools, err := s.discoverMCPTools(r.Context(), serverName, rawURL, headers)
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not connect to the MCP server: "+err.Error())
		return
	}
	response := make([]adminMCPToolResponse, 0, len(tools))
	for _, tool := range tools {
		response = append(response, adminMCPToolResponse{
			Name:         tool.Name,
			ProviderName: tool.ProviderName,
			Description:  tool.Description,
			ReadOnly:     tool.ReadOnly,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": response})
}

func (s *Server) handleGetClusterMCPServers(w http.ResponseWriter, r *http.Request) {
	clusterID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	if _, err := s.db.GetCluster(r.Context(), clusterID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the cluster")
		return
	}
	states, err := s.db.ListClusterMCPServers(r.Context(), clusterID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster MCP servers")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": clusterMCPStatesToResponse(states)})
}

func (s *Server) handlePutClusterMCPServers(w http.ResponseWriter, r *http.Request) {
	clusterID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	if _, err := s.db.GetCluster(r.Context(), clusterID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load the cluster")
		return
	}
	var request struct {
		Servers []struct {
			ID       string `json:"id"`
			Included bool   `json:"included"`
		} `json:"servers"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	type clusterMCPChoice struct {
		id       uuid.UUID
		included bool
	}
	entries := make([]clusterMCPChoice, 0, len(request.Servers))
	choices := make(map[uuid.UUID]bool, len(request.Servers))
	for _, entry := range request.Servers {
		serverID, err := uuid.Parse(strings.TrimSpace(entry.ID))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid mcp_server_id")
			return
		}
		if _, duplicate := choices[serverID]; duplicate {
			writeError(w, http.StatusBadRequest, "duplicate server_id")
			return
		}
		choices[serverID] = entry.Included
		entries = append(entries, clusterMCPChoice{id: serverID, included: entry.Included})
	}
	if err := s.db.SetClusterMCPServers(r.Context(), clusterID, choices); err != nil {
		var limitErr *store.MCPToolLimitError
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusBadRequest, "unknown server id")
		case errors.As(err, &limitErr):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "could not save cluster MCP servers")
		}
		return
	}
	states, err := s.db.ListClusterMCPServers(r.Context(), clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load cluster MCP servers")
		return
	}
	stateByID := make(map[uuid.UUID]store.ClusterMCPServerState, len(states))
	for _, state := range states {
		stateByID[state.ID] = state
	}
	onNames := make([]string, 0)
	offNames := make([]string, 0)
	for _, entry := range entries {
		state, ok := stateByID[entry.id]
		if !ok || !state.Enabled {
			continue
		}
		if entry.included {
			onNames = append(onNames, state.Name)
		} else {
			offNames = append(offNames, state.Name)
		}
	}
	s.audit(r.Context(), "assistant.cluster.mcp.update", "cluster", clusterID.String(), map[string]any{
		"servers": onNames, "off": offNames,
	})
	writeJSON(w, http.StatusOK, map[string]any{"servers": clusterMCPStatesToResponse(states)})
}

type userMCPToolResponse struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type userMCPServerResponse struct {
	Name        string                `json:"name"`
	Description string                `json:"description"`
	AutoRun     bool                  `json:"auto_run"`
	Tools       []userMCPToolResponse `json:"tools"`
}

// mcpAccessFor reports whether the user may use MCP servers on this cluster: an mcp
// or cluster-admin grant on an enabled, Ready cluster (mirrors skillsAccessFor).
func (s *Server) mcpAccessFor(ctx context.Context, userID, clusterID uuid.UUID) (bool, error) {
	grants, err := s.db.ListUserClusterGrants(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, grant := range grants {
		if grant.ClusterID != clusterID || grant.ClusterDisabled || grant.ValidationState != store.ValidationReady {
			continue
		}
		if grant.Profile == store.ProfileMCP || grant.Profile == store.ProfileClusterAdmin {
			return true, nil
		}
	}
	return false, nil
}

// handleUserClusterMCP lists the effective MCP servers for the console chip. It
// returns names, descriptions, auto-run and original tool names/descriptions only:
// never URLs, headers, provider names, input schemas or arguments.
func (s *Server) handleUserClusterMCP(w http.ResponseWriter, r *http.Request) {
	clusterID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	allowed, err := s.mcpAccessFor(r.Context(), user.ID, clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load MCP servers")
		return
	}
	if !allowed {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "servers": []any{}})
		return
	}
	servers, err := s.db.ListEffectiveMCPServers(r.Context(), clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load MCP servers")
		return
	}
	list := make([]userMCPServerResponse, 0, len(servers))
	for _, server := range servers {
		if len(server.Tools) == 0 {
			continue
		}
		tools := make([]userMCPToolResponse, 0, len(server.Tools))
		for _, tool := range server.Tools {
			tools = append(tools, userMCPToolResponse{Name: tool.Name, Description: tool.Description})
		}
		list = append(list, userMCPServerResponse{
			Name: server.Name, Description: server.Description, AutoRun: server.AutoRun, Tools: tools,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "servers": list})
}
