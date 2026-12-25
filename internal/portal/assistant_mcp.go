package portal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/mcp"
	"github.com/xinnj/k8s-access/internal/store"
)

// mcpCallTimeout bounds one MCP tools/call, including the lazy session open.
// Tests override it.
var mcpCallTimeout = 60 * time.Second

// mcpRunServer is one effective server the per-run caller may contact: its URL
// and the decrypted static headers sent on every request.
type mcpRunServer struct {
	url     string
	headers []mcp.Header
}

// runMCPCaller calls MCP tools over Streamable HTTP. A session is opened lazily
// on the first call to a server and reused for the rest of the run.
type runMCPCaller struct {
	servers  map[string]mcpRunServer
	mu       sync.Mutex
	sessions map[string]*mcp.Session
}

func (c *runMCPCaller) session(ctx context.Context, name string, server mcpRunServer) (*mcp.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if session := c.sessions[name]; session != nil {
		return session, nil
	}
	if c.sessions == nil {
		c.sessions = make(map[string]*mcp.Session)
	}
	session, err := mcp.NewClient(server.url, server.headers).Open(ctx)
	if err != nil {
		return nil, err
	}
	c.sessions[name] = session
	return session, nil
}

// Call invokes one original MCP tool on one server with the per-call timeout.
func (c *runMCPCaller) Call(ctx context.Context, server, tool string, input json.RawMessage) (assistant.MCPResult, error) {
	config, ok := c.servers[server]
	if !ok {
		return assistant.MCPResult{}, errors.New("unknown MCP server")
	}
	callCtx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
	defer cancel()
	session, err := c.session(callCtx, server, config)
	if err != nil {
		return assistant.MCPResult{}, err
	}
	result, err := session.Call(callCtx, tool, input)
	if err != nil {
		c.evictSession(server, session)
		return assistant.MCPResult{}, err
	}
	return assistant.MCPResult{Text: result.Text, IsError: result.IsError}, nil
}

// evictSession drops a failed server's cached session so the next call opens a
// fresh one (for example after a failed re-initialization).
func (c *runMCPCaller) evictSession(name string, session *mcp.Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions[name] == session {
		session.Close()
		delete(c.sessions, name)
	}
}

// Close closes every session opened during the run.
func (c *runMCPCaller) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, session := range c.sessions {
		if session != nil {
			session.Close()
		}
		delete(c.sessions, name)
	}
}

// mcpToolFor prepares the MCP tools and prompt catalog for one run. It mirrors
// skillToolFor: no grant or no effective server with tools yields nil.
func (s *Server) mcpToolFor(ctx context.Context, user *store.User, conversation *store.Conversation) (*assistant.MCPTool, []assistant.MCPContext, error) {
	allowed, err := s.capabilityAccessFor(ctx, user, conversation.ClusterID)
	if err != nil || !allowed {
		return nil, nil, err
	}
	effective, err := s.db.ListEffectiveMCPServers(ctx, conversation.ClusterID)
	if err != nil {
		return nil, nil, err
	}
	servers := make([]assistant.MCPServer, 0, len(effective))
	catalog := make([]assistant.MCPContext, 0, len(effective))
	configs := make(map[string]mcpRunServer, len(effective))
	for _, server := range effective {
		if len(server.Tools) == 0 {
			continue
		}
		full, err := s.db.GetMCPServer(ctx, server.ID)
		if err != nil {
			return nil, nil, err
		}
		headers, err := s.decryptMCPHeaders(full.HeadersEnc)
		if err != nil {
			return nil, nil, err
		}
		tools := make([]assistant.MCPServerTool, 0, len(server.Tools))
		names := make([]string, 0, len(server.Tools))
		for _, tool := range server.Tools {
			tools = append(tools, assistant.MCPServerTool{
				ProviderName: tool.ProviderName,
				Name:         tool.Name,
				Description:  tool.Description,
				InputSchema:  tool.InputSchema,
				ReadOnly:     tool.ReadOnly,
			})
			names = append(names, tool.Name)
		}
		servers = append(servers, assistant.MCPServer{
			Name:        server.Name,
			Description: server.Description,
			AutoRun:     server.AutoRun,
			Tools:       tools,
		})
		catalog = append(catalog, assistant.MCPContext{
			Name:        server.Name,
			Description: server.Description,
			Tools:       names,
			AutoRun:     server.AutoRun,
		})
		configs[server.Name] = mcpRunServer{url: full.URL, headers: toMCPHeaders(headers)}
	}
	if len(servers) == 0 {
		return nil, nil, nil
	}
	return &assistant.MCPTool{
		ConversationID: conversation.ID.String(),
		Servers:        servers,
		Caller: &runMCPCaller{
			servers:  configs,
			sessions: make(map[string]*mcp.Session),
		},
	}, catalog, nil
}

// mcpCallMeta keeps the row metadata the audit needs until Finish.
type mcpCallMeta struct {
	server  string
	tool    string
	autoRun bool
	started time.Time
}

// runMCPSink records assistant_mcp_calls rows and audits each finished call
// with metadata only: arguments and output never reach the audit log.
type runMCPSink struct {
	s              *Server
	conversationID uuid.UUID
	clusterName    string

	mu   sync.Mutex
	meta map[string]mcpCallMeta
}

func (sink *runMCPSink) Record(ctx context.Context, call provider.Block, server, tool string, args json.RawMessage, autoRun bool) (string, error) {
	status := "awaiting_confirmation"
	if autoRun {
		status = "running"
	}
	created, err := sink.s.db.CreateMCPCall(ctx, store.NewMCPCall{
		ConversationID: sink.conversationID,
		ToolCallID:     call.ToolCallID,
		ServerName:     server,
		ToolName:       tool,
		Arguments:      args,
		AutoRun:        autoRun,
		Status:         status,
	})
	if err != nil {
		return "", err
	}
	id := created.ID.String()
	started := time.Time{}
	if autoRun {
		started = sink.s.now()
		if err := sink.s.db.UpdateMCPCall(ctx, created.ID, store.MCPCallUpdate{StartedAt: &started}); err != nil {
			return "", err
		}
	}
	sink.mu.Lock()
	if sink.meta == nil {
		sink.meta = make(map[string]mcpCallMeta)
	}
	sink.meta[id] = mcpCallMeta{server: server, tool: tool, autoRun: autoRun, started: started}
	sink.mu.Unlock()
	return id, nil
}

func (sink *runMCPSink) MarkRunning(ctx context.Context, id string) error {
	callID, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	started := sink.s.now()
	if err := sink.s.db.UpdateMCPCall(ctx, callID, store.MCPCallUpdate{Status: "running", StartedAt: &started}); err != nil {
		return err
	}
	sink.mu.Lock()
	if meta, ok := sink.meta[id]; ok {
		meta.started = started
		sink.meta[id] = meta
	}
	sink.mu.Unlock()
	return nil
}

func (sink *runMCPSink) Finish(ctx context.Context, id, status string, isError bool, output, reason string) error {
	callID, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	sink.mu.Lock()
	meta, ok := sink.meta[id]
	delete(sink.meta, id)
	sink.mu.Unlock()
	finished := sink.s.now()
	duration := int64(0)
	if ok && !meta.started.IsZero() {
		duration = finished.Sub(meta.started).Milliseconds()
	}
	outputBytes := int64(len(output))
	// The run may have been cancelled; the bookkeeping must still be recorded.
	persistCtx := context.WithoutCancel(ctx)
	if err := sink.s.db.UpdateMCPCall(persistCtx, callID, store.MCPCallUpdate{
		Status:      status,
		IsError:     &isError,
		Output:      &output,
		OutputBytes: &outputBytes,
		Reason:      &reason,
		FinishedAt:  &finished,
	}); err != nil {
		return err
	}
	sink.s.audit(persistCtx, "assistant.mcp_call", "assistant_mcp_call", id, map[string]any{
		"cluster":      sink.clusterName,
		"server":       meta.server,
		"tool":         meta.tool,
		"auto_run":     meta.autoRun,
		"status":       status,
		"is_error":     isError,
		"duration_ms":  duration,
		"output_bytes": outputBytes,
	})
	return nil
}

// runMCPConfirmer waits on the run's pending confirmation channel for one MCP
// call. The agent and sink own the row state and events.
type runMCPConfirmer struct {
	s              *Server
	handle         *runHandle
	conversationID uuid.UUID
}

// Allowed reports whether the conversation already allows this MCP server+tool (the
// assistant.MCPAllowance hook): a lookup failure asks, never auto-approves.
func (c *runMCPConfirmer) Allowed(ctx context.Context, server, tool string) bool {
	if c.s == nil || c.conversationID == uuid.Nil {
		return false
	}
	allowed, err := c.s.db.ConversationAllowRuleExists(ctx, c.conversationID, assistant.MCPSimilarityKey(server, tool))
	if err != nil {
		c.s.logger.Warn("allow rule lookup failed", "error", err)
		return false
	}
	return allowed
}

func (c *runMCPConfirmer) Confirm(ctx context.Context, req assistant.MCPConfirmRequest) (bool, string, error) {
	channel := c.handle.registerPending(req.ToolCallID)
	defer c.handle.unregisterPending(req.ToolCallID)

	// No timer: like a command approval, the call waits until the user decides, clicks
	// Stop, or closes the tab.
	select {
	case decision := <-channel:
		if decision == decisionDeny {
			return false, "denied", nil
		}
		if decision == decisionApproveSimilar && c.s != nil {
			if err := c.s.db.AddConversationAllowRule(ctx, c.conversationID,
				assistant.MCPSimilarityKey(req.Server, req.Tool)); err != nil {
				c.s.logger.Warn("record allow rule failed", "error", err)
			}
		}
		return true, "approved", nil
	case <-ctx.Done():
		return false, "", ctx.Err()
	}
}

// handleAssistantMCPDecision approves or denies a pending MCP tool call.
func (s *Server) handleAssistantMCPDecision(w http.ResponseWriter, r *http.Request) {
	conversationID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	callID, ok := parseUUID(w, r, "callID")
	if !ok {
		return
	}
	var request struct {
		Decision string `json:"decision"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	decision, valid := parseConfirmationDecision(request.Decision)
	if !valid {
		writeError(w, http.StatusBadRequest, "decision must be approve, deny or approve_similar")
		return
	}
	user := userFrom(r.Context())
	call, err := s.db.GetMCPCallForUser(r.Context(), callID, user.ID)
	if err != nil || call.ConversationID != conversationID {
		writeError(w, http.StatusNotFound, "MCP call not found")
		return
	}
	handle, ok := s.runs.handle(conversationID)
	if !ok {
		writeError(w, http.StatusConflict, "no active run")
		return
	}
	if !handle.decide(call.ToolCallID, decision) {
		writeError(w, http.StatusConflict, "no pending confirmation")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
