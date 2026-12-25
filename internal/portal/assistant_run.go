package portal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

// runLimits is the per-command budget; tests override it.
var runLimits = assistantLimits{
	Timeout:       60 * time.Second,
	FollowTimeout: 10 * time.Minute,
	IdleTimeout:   5 * time.Minute,
}

// assistantMessagesPerMinute caps cost-bearing provider calls per user.
const assistantMessagesPerMinute = 20

// assistantCommandsPerMinute caps typed commands. These cost no provider tokens, so the
// budget is wider than chat; it still bounds how fast one user can drive the executor.
const assistantCommandsPerMinute = 60

const (
	assistantMaxOutputBytes   = 1 << 20
	assistantHeartbeat        = 15 * time.Second
	assistantDefaultMaxTokens = 4096
	// assistantMaxAnswerRunes caps one ask_user answer, like the analyze question cap.
	assistantMaxAnswerRunes = 2000
)

// assistantLimits is the per-command budget, overridable in tests.
type assistantLimits struct {
	Timeout       time.Duration
	FollowTimeout time.Duration
	IdleTimeout   time.Duration
}

// handleAssistantSendMessage runs one agent turn and streams it as SSE.
func (s *Server) handleAssistantSendMessage(w http.ResponseWriter, r *http.Request) {
	conversationID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		Content  string `json:"content"`
		TimeZone string `json:"timezone"`
		Language string `json:"language"`
		Skill    string `json:"skill"`
		// Force skips the relevance check: the user chose to continue in this conversation.
		Force bool `json:"force"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	content := strings.TrimSpace(request.Content)
	if content == "" {
		writeError(w, http.StatusBadRequest, "content is required")
		return
	}
	// An invalid zone is a malformed request: reject it before any cost-bearing work.
	timeZone := strings.TrimSpace(request.TimeZone)
	if timeZone != "" {
		if _, err := time.LoadLocation(timeZone); err != nil {
			writeError(w, http.StatusBadRequest, "invalid timezone")
			return
		}
	}
	language, err := assistantLanguage(request.Language)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid language")
		return
	}
	user := userFrom(r.Context())
	if !s.messageLimiter.Allow(user.ID.String()) {
		writeError(w, http.StatusTooManyRequests, "too many assistant messages; try again in a minute")
		return
	}
	conversation, err := s.db.GetConversationForUser(r.Context(), conversationID, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load conversation")
		return
	}
	providerImpl, meta, err := s.assistantProvider(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, "assistant is not configured")
		return
	}
	// A question sent into a conversation with history may belong to a different topic.
	// If the small relevance check says so, return a suggestion instead of starting the
	// run: nothing is stored and the user chooses whether to create a new conversation.
	if !request.Force && s.suggestNewConversation(r.Context(), conversationID, content) {
		writeJSON(w, http.StatusOK, map[string]any{"suggest_new_conversation": true})
		return
	}

	s.startChatRun(w, r, conversation, user, content, "", timeZone, language, providerImpl, "chat", meta, strings.TrimSpace(request.Skill))
}

// startChatRun claims the run slot, opens the SSE stream, stores the user turn and runs the
// agent. The caller has already checked ownership and provider availability. It is shared by
// the chat handler and the analyze handler so both obey the same slot and streaming rules.
func (s *Server) startChatRun(w http.ResponseWriter, r *http.Request,
	conversation *store.Conversation, user *store.User, content, displayText, timeZone, language string,
	providerImpl provider.Provider, kind string, meta assistantProviderMeta, pinnedSkill string) {
	var selected *assistant.SelectedSkill
	if pinnedSkill != "" {
		var err error
		selected, err = s.resolveSelectedSkill(r.Context(), user, conversation.ClusterID, pinnedSkill)
		if errors.Is(err, errSkillNotAvailable) {
			writeError(w, http.StatusBadRequest, "skill is not available")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load the skill")
			return
		}
	}
	conversationID := conversation.ID
	providerImpl = s.withDebugCapture(providerImpl, conversationID, kind, meta)

	handle := &runHandle{Stream: assistant.NewStream(1 << 20), pending: map[string]chan confirmationDecision{}}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	handle.stop = cancel
	if err := s.runs.start(conversationID, user.ID, handle); err != nil {
		if errors.Is(err, errRunActive) {
			writeError(w, http.StatusConflict, "the assistant is still working")
			return
		}
		writeError(w, http.StatusTooManyRequests, "too many concurrent assistant runs")
		return
	}
	defer s.runs.finish(conversationID)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	var writeMu sync.Mutex
	emit := func(event assistant.Event) {
		seq := handle.Stream.Publish(event)
		event.Seq = seq
		if flusher != nil {
			writeMu.Lock()
			_ = handle.Stream.WriteSSE(w, handle.Stream.After(seq-1))
			flusher.Flush()
			writeMu.Unlock()
		}
	}

	chatExec, err := s.newChatExecutor(ctx, user, conversation)
	if err != nil {
		emit(assistant.Event{Type: "error", Reason: "could not prepare the chat token"})
		return
	}
	// Stop must end a running display follow without killing the turn, so the model can
	// still answer once the user has seen enough.
	chatExec.followHandle = handle

	// A missing or broken log source must not block chat: warn and run without the
	// search_logs tool.
	logTool, err := s.logToolFor(ctx, user, conversation, timeZone)
	if err != nil {
		s.logger.Warn("log search unavailable", "cluster", conversation.ClusterName, "error", err)
		logTool = nil
	}
	// Skills degrade like log search: a lookup failure warns and runs without them.
	skillTool, skillCatalog, err := s.skillToolFor(ctx, user, conversation)
	if err != nil {
		s.logger.Warn("skills unavailable", "cluster", conversation.ClusterName, "error", err)
		skillTool = nil
		skillCatalog = nil
	}
	// MCP tools degrade the same way: a resolution failure warns and runs without them.
	mcpTool, mcpCatalog, err := s.mcpToolFor(ctx, user, conversation)
	if err != nil {
		s.logger.Warn("MCP tools unavailable", "cluster", conversation.ClusterName, "error", err)
		mcpTool = nil
		mcpCatalog = nil
	}
	if mcpTool != nil {
		mcpTool.Sink = &runMCPSink{s: s, conversationID: conversation.ID, clusterName: conversation.ClusterName}
		mcpTool.Confirmer = &runMCPConfirmer{s: s, handle: handle, conversationID: conversation.ID}
		if closer, ok := mcpTool.Caller.(interface{ Close() }); ok {
			defer closer.Close()
		}
	}
	// The same turn budget bounds the run and is stated in the prompt so the model can
	// plan within it: ASSISTANT_MAX_TURNS when set, otherwise the assistant default.
	mcpOffered := mcpTool != nil && len(mcpTool.Servers) > 0
	turnBudget := assistant.TurnBudget(s.cfg.AssistantMaxTurns, mcpOffered)
	prompt := s.promptContext(ctx, user, conversation, logTool, language, skillCatalog, selected, mcpCatalog)
	prompt.MaxTurns = turnBudget
	systemPrompt := assistant.SystemPrompt(prompt)
	messages, err := s.conversationMessages(ctx, conversation.ID)
	if err != nil {
		emit(assistant.Event{Type: "error", Reason: "could not load the conversation"})
		return
	}
	block := map[string]string{"type": "text", "text": content}
	if displayText != "" {
		// Presentation only: the provider adapters never read this field, so the model
		// still receives the full prompt in `text`.
		block["display_text"] = displayText
	}
	if pinnedSkill != "" {
		// Presentation only, like display_text: the transcript draws a skill chip.
		block["skill"] = pinnedSkill
	}
	if _, err := s.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversation.ID, Role: "user",
		Content: mustJSON([]map[string]string{block}),
	}); err != nil {
		emit(assistant.Event{Type: "error", Reason: "could not save the message"})
		return
	}
	// A plain chat turn names a conversation the user left untitled. Analyze turns carry
	// their question in displayText and arrive only after a command named the conversation.
	if displayText == "" {
		if title := conversationTitle(content); title != "" {
			if err := s.db.SetConversationTitleIfEmpty(context.WithoutCancel(ctx),
				conversation.ID, user.ID, title); err != nil {
				s.logger.Warn("set conversation title failed", "error", err)
			}
		}
	}
	messages = append(messages, provider.Message{
		Role: "user", Content: []provider.Block{{Type: "text", Text: content}},
	})

	sink := &runToolSink{s: s, conversationID: conversation.ID, userID: user.ID, clusterName: conversation.ClusterName, emit: emit}
	confirmer := &runConfirmer{s: s, handle: handle, conversationID: conversation.ID, clusterName: conversation.ClusterName, emit: emit}
	asker := &runAsker{handle: handle}
	heartbeatStop := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go s.heartbeat(w, flusher, &writeMu, heartbeatStop, heartbeatDone)
	defer func() {
		close(heartbeatStop)
		<-heartbeatDone
	}()

	maxTokens := assistantDefaultMaxTokens
	if settings, err := s.db.GetLLMSettings(ctx); err == nil && settings.MaxOutputTokens > 0 {
		maxTokens = settings.MaxOutputTokens
	}
	added, err := assistant.RunAgent(ctx, assistant.AgentConfig{
		Provider:      providerImpl,
		System:        systemPrompt,
		Messages:      messages,
		Executor:      chatExec,
		Confirmer:     confirmer,
		Tools:         sink,
		Logs:          logTool,
		Skills:        skillTool,
		MCP:           mcpTool,
		Ask:           &assistant.AskUserTool{Asker: asker, ConversationID: conversation.ID.String()},
		Policy:        s.commandPolicyFor(ctx, user.ID, conversation.ClusterID),
		Emit:          emit,
		MaxTurns:      turnBudget,
		MaxTokens:     maxTokens,
		Timeout:       runLimits.Timeout,
		FollowTimeout: runLimits.FollowTimeout,
		IdleTimeout:   runLimits.IdleTimeout,
	})
	if err != nil {
		if ctx.Err() != nil {
			sink.interruptRunning(ctx)
			s.persistAssistantMessages(conversation.ID, added)
			emit(assistant.Event{Type: "run_finished", Reason: "stopped"})
			_ = s.db.TouchConversation(context.WithoutCancel(ctx), conversation.ID, s.now())
			return
		}
		emit(assistant.Event{Type: "error", Reason: err.Error()})
		s.persistAssistantMessages(conversation.ID, added)
		return
	}

	s.persistAssistantMessages(conversation.ID, added)
	_ = s.db.TouchConversation(context.WithoutCancel(ctx), conversation.ID, s.now())
}

// persistAssistantMessages stores completed assistant turns. It uses a detached
// context so a disconnect or provider error does not lose text the user already saw.
func (s *Server) persistAssistantMessages(conversationID uuid.UUID, messages []provider.Message) {
	for _, message := range messages {
		content, err := json.Marshal(message.Content)
		if err != nil {
			continue
		}
		if _, err := s.db.AppendMessage(context.Background(), store.NewMessage{
			ConversationID: conversationID, Role: message.Role, Content: content,
		}); err != nil {
			s.logger.Warn("persist assistant message failed", "error", err)
		}
	}
}

// handleAssistantStream resumes an active run from its buffer.
func (s *Server) handleAssistantStream(w http.ResponseWriter, r *http.Request) {
	conversationID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	if _, err := s.db.GetConversationForUser(r.Context(), conversationID, user.ID); err != nil {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	handle, ok := s.runs.handle(conversationID)
	if !ok {
		writeError(w, http.StatusNotFound, "no active run")
		return
	}
	after := int64(0)
	if value := r.URL.Query().Get("after"); value != "" {
		if parsed, err := parseSeq(value); err == nil {
			after = parsed
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	last := after
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			for _, event := range handle.Stream.After(last) {
				_ = handle.Stream.WriteSSE(w, []assistant.Event{event})
				last = event.Seq
			}
			if flusher != nil {
				flusher.Flush()
			}
			if !s.hasActiveRun(conversationID) && handle.Stream.LastSeq() <= last {
				return
			}
		}
	}
}

// handleAssistantDecision approves or denies a pending mutation.
func (s *Server) handleAssistantDecision(w http.ResponseWriter, r *http.Request) {
	conversationID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	runID, ok := parseUUID(w, r, "runID")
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
	run, err := s.db.GetToolRunForUser(r.Context(), runID, user.ID)
	if err != nil || run.ConversationID != conversationID {
		writeError(w, http.StatusNotFound, "tool run not found")
		return
	}
	handle, ok := s.runs.handle(conversationID)
	if !ok {
		writeError(w, http.StatusConflict, "no active run")
		return
	}
	if !handle.decide(run.ToolCallID, decision) {
		writeError(w, http.StatusConflict, "no pending confirmation")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAssistantStop cancels the active run of a conversation.
func (s *Server) handleAssistantStop(w http.ResponseWriter, r *http.Request) {
	conversationID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	if _, err := s.db.GetConversationForUser(r.Context(), conversationID, user.ID); err != nil {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	handle, ok := s.runs.handle(conversationID)
	if !ok {
		writeError(w, http.StatusNotFound, "no active run")
		return
	}
	handle.requestStop()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) hasActiveRun(conversationID uuid.UUID) bool {
	_, ok := s.runs.handle(conversationID)
	return ok
}

func (s *Server) heartbeat(w http.ResponseWriter, flusher http.Flusher, writeMu *sync.Mutex, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(assistantHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			writeMu.Lock()
			_, _ = fmt.Fprint(w, ": heartbeat\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			writeMu.Unlock()
		}
	}
}

// assistantProviderMeta describes the provider that was constructed, for debug capture.
type assistantProviderMeta struct {
	Provider string
	Model    string
}

// assistantProvider builds the provider from the stored settings. It refuses when the
// provider is disabled, because that gate is about chat, not connectivity.
func (s *Server) assistantProvider(ctx context.Context) (provider.Provider, assistantProviderMeta, error) {
	settings, err := s.db.GetLLMSettings(ctx)
	if err != nil {
		return nil, assistantProviderMeta{}, err
	}
	if !settings.Enabled {
		return nil, assistantProviderMeta{}, errors.New("assistant is disabled")
	}
	meta := assistantProviderMeta{Provider: settings.Provider, Model: settings.Model}
	// Check the test hook before decrypting: an injected fake needs no usable key.
	if s.assistantProviderFunc != nil {
		impl, err := s.assistantProviderFunc(*settings)
		return impl, meta, err
	}
	apiKey, err := s.decryptAPIKey(settings.APIKeyEnc)
	if err != nil {
		return nil, assistantProviderMeta{}, err
	}
	impl, err := s.providerFromSettings(*settings, apiKey)
	return impl, meta, err
}

// decryptAPIKey turns the stored ciphertext into the plaintext key.
func (s *Server) decryptAPIKey(encrypted string) (string, error) {
	if s.cipher == nil {
		return "", errors.New("encryption is not configured")
	}
	apiKey, err := s.cipher.Decrypt(encrypted)
	if err != nil {
		return "", err
	}
	return string(apiKey), nil
}

// providerFromSettings builds a provider from explicit values. It does not consult the
// database, so "Test connection" can build one from unsaved form values and from a
// disabled provider — enabling is the last step of configuration, not the first.
func (s *Server) providerFromSettings(settings store.LLMSettings, apiKey string) (provider.Provider, error) {
	if s.assistantProviderFunc != nil {
		return s.assistantProviderFunc(settings)
	}
	cfg := provider.Config{
		BaseURL: settings.BaseURL,
		APIKey:  apiKey,
		Model:   settings.Model,
		Timeout: time.Duration(settings.TimeoutSeconds) * time.Second,
	}
	switch settings.Provider {
	case "anthropic":
		return provider.NewAnthropic(cfg), nil
	case "openai":
		return provider.NewOpenAI(cfg), nil
	default:
		return nil, fmt.Errorf("unsupported provider %q", settings.Provider)
	}
}

// capabilityAccessFor reports whether the user may use admin-configured assistant
// capabilities (skills and MCP servers) on this cluster. It follows the user's AI
// access and needs any grant on an enabled, Ready cluster.
func (s *Server) capabilityAccessFor(ctx context.Context, user *store.User, clusterID uuid.UUID) (bool, error) {
	allowed, err := s.aiAllowedFor(ctx, user)
	if err != nil || !allowed {
		return false, err
	}
	grants, err := s.db.ListUserClusterGrants(ctx, user.ID)
	if err != nil {
		return false, err
	}
	for _, grant := range grants {
		if grant.ClusterID != clusterID || grant.ClusterDisabled || grant.ValidationState != store.ValidationReady {
			continue
		}
		return true, nil
	}
	return false, nil
}

// skillToolFor prepares the load_skill tool and prompt catalog for one run.
func (s *Server) skillToolFor(ctx context.Context, user *store.User, conversation *store.Conversation) (*assistant.SkillTool, []assistant.SkillContext, error) {
	allowed, err := s.capabilityAccessFor(ctx, user, conversation.ClusterID)
	if err != nil || !allowed {
		return nil, nil, err
	}
	skills, err := s.db.ListEffectiveSkills(ctx, conversation.ClusterID)
	if err != nil {
		return nil, nil, err
	}
	if len(skills) == 0 {
		return nil, nil, nil
	}
	docs := make([]assistant.SkillDoc, 0, len(skills))
	catalog := make([]assistant.SkillContext, 0, len(skills))
	for _, skill := range skills {
		docs = append(docs, assistant.SkillDoc{
			Name: skill.Name, Description: skill.Description, Body: skill.Body, Files: skill.Files,
		})
		catalog = append(catalog, assistant.SkillContext{Name: skill.Name, Description: skill.Description})
	}
	clusterID := conversation.ClusterID
	tool := &assistant.SkillTool{
		Skills: docs,
		ReadFile: func(ctx context.Context, skill, file string) (string, error) {
			return s.db.ReadSkillFile(ctx, clusterID, skill, file)
		},
	}
	return tool, catalog, nil
}

// resolveSelectedSkill validates a pinned skill for a cluster.
func (s *Server) resolveSelectedSkill(ctx context.Context, user *store.User, clusterID uuid.UUID, name string) (*assistant.SelectedSkill, error) {
	allowed, err := s.capabilityAccessFor(ctx, user, clusterID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errSkillNotAvailable
	}
	skill, err := s.db.GetEffectiveSkill(ctx, clusterID, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, errSkillNotAvailable
		}
		return nil, err
	}
	return &assistant.SelectedSkill{Name: skill.Name, Body: skill.Body, Files: skill.Files}, nil
}

// promptContext rebuilds the live grant data for the system prompt. logTool is nil
// when the run has no log search, and the prompt's Logs section stays absent.
func (s *Server) promptContext(ctx context.Context, user *store.User, conversation *store.Conversation, logTool *assistant.LogTool, language string, skills []assistant.SkillContext, selected *assistant.SelectedSkill, mcp []assistant.MCPContext) assistant.PromptContext {
	prompt := assistant.PromptContext{
		UserEmail:       user.Email,
		UserDisplayName: user.DisplayName,
		ClusterName:     conversation.ClusterName,
		Language:        language,
		Skills:          skills,
		SelectedSkill:   selected,
		MCP:             mcp,
	}
	if logTool != nil {
		prompt.Logs = &assistant.LogContext{
			Enabled:           true,
			AllNamespaces:     logTool.AllNamespaces,
			AllowedNamespaces: logTool.AllowedNamespaces,
			UserTimeZone:      logTool.UserTimeZone,
			Now:               logTool.Now,
		}
	}
	if cluster, err := s.db.GetCluster(ctx, conversation.ClusterID); err == nil {
		prompt.ClusterDescription = cluster.Description
	}
	if groups, err := s.db.ListUserGroups(ctx, user.ID); err == nil {
		prompt.Groups = groups
	}
	if grants, err := s.db.ListUserClusterGrants(ctx, user.ID); err == nil {
		for _, grant := range grants {
			if grant.ClusterID != conversation.ClusterID {
				continue
			}
			prompt.Grants = append(prompt.Grants, assistant.GrantContext{
				Group: grant.GroupName, Profile: string(grant.Profile), Namespaces: grant.Namespaces,
			})
		}
	}
	return prompt
}

// commandPolicyFor derives what the model may run on a cluster from the user's live
// grants. An execute or cluster-admin grant includes pods/exec and pods/attach, so the
// AI path may run exec/attach (as a mutation that waits for approval). A lookup failure
// falls back to the zero policy, which keeps exec/attach rejected.
func (s *Server) commandPolicyFor(ctx context.Context, userID, clusterID uuid.UUID) assistant.CommandPolicy {
	grants, err := s.db.ListUserClusterGrants(ctx, userID)
	if err != nil {
		s.logger.Warn("command policy grants lookup failed", "error", err)
		return assistant.CommandPolicy{}
	}
	for _, grant := range grants {
		if grant.ClusterID != clusterID {
			continue
		}
		if assistant.CapabilitiesOf(string(grant.Profile)).CanExec {
			return assistant.CommandPolicy{AllowPodExec: true}
		}
	}
	return assistant.CommandPolicy{}
}

// assistantLanguage validates the UI language sent with a chat request. Empty means
// English, so older clients keep working.
func assistantLanguage(value string) (string, error) {
	switch value = strings.TrimSpace(value); value {
	case "":
		return "en", nil
	case "en", "zh-CN":
		return value, nil
	}
	return "", errors.New("invalid language")
}

// maxReplayedToolOutputs bounds how many successful tool results — commands and log
// searches together — enter the provider history in full. Older output is bulky and
// rarely matters once newer results exist; the tool call and its result stay paired, with
// only the text replaced.
const maxReplayedToolOutputs = 12

// clearedOutputMarker replaces an old command result in the provider history.
const clearedOutputMarker = "[older command output cleared from context]"

// clearedLogSearchMarker replaces an old log-search result in the provider history.
const clearedLogSearchMarker = "[older log search results cleared from context]"

// clearedSkillMarker replaces an old load_skill result in the provider history.
const clearedSkillMarker = "[older skill content cleared from context]"

// errSkillNotAvailable marks a pinned skill the user cannot use on this cluster.
var errSkillNotAvailable = errors.New("skill is not available")

// missingLogSearchMarker stands in for a search_logs result whose stored row is missing.
const missingLogSearchMarker = "[log search result is not available]"

// missingMCPCallMarker stands in for an MCP tool result whose stored row is missing.
const missingMCPCallMarker = "[MCP tool result is not available]"

// deniedMCPCallMarker replaces a denied MCP tool call result in the provider history.
const deniedMCPCallMarker = "[the user denied this MCP tool call]"

// clearedMCPCallMarker replaces an old successful MCP tool result in the provider history.
const clearedMCPCallMarker = "[earlier MCP tool result omitted from context; the user can still see it in its card]"

// conversationMessages rebuilds the provider history from stored messages. Display-mode
// and sensitive output never enters it; only the newest analysis outputs, log search
// results and MCP results keep their excerpt, and older ones collapse to a marker.
func (s *Server) conversationMessages(ctx context.Context, conversationID uuid.UUID) ([]provider.Message, error) {
	messages, err := s.db.ListMessages(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	runs, err := s.db.ListToolRuns(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	byToolCall := make(map[string]store.ToolRun, len(runs))
	for _, run := range runs {
		byToolCall[run.ToolCallID] = run
	}
	searches, err := s.db.ListLogSearches(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	logsByToolCall := make(map[string]store.LogSearch, len(searches))
	for _, search := range searches {
		logsByToolCall[search.ToolCallID] = search
	}
	calls, err := s.db.ListMCPCalls(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	mcpByToolCall := make(map[string]store.MCPCall, len(calls))
	for _, call := range calls {
		mcpByToolCall[call.ToolCallID] = call
	}

	result := make([]provider.Message, 0, len(messages))
	for _, message := range messages {
		var blocks []provider.Block
		if err := json.Unmarshal(message.Content, &blocks); err != nil {
			continue
		}
		result = append(result, provider.Message{Role: message.Role, Content: blocks})
	}
	// The tool name lets a result with no stored row still be named: a search_logs
	// result must not read like a command's security block.
	toolNames := make(map[string]string)
	for _, message := range result {
		for _, block := range message.Content {
			if block.Type == "tool_call" {
				toolNames[block.ToolCallID] = block.ToolName
			}
		}
	}
	replayed := recentReplayIDs(result, byToolCall, logsByToolCall, mcpByToolCall, toolNames)

	for i := range result {
		for j := range result[i].Content {
			block := &result[i].Content[j]
			if block.Type == "tool_call" {
				// The purpose is shown from the stored row; replaying it would duplicate the
				// narration the model already wrote.
				block.Input = withoutPurpose(block.Input)
				continue
			}
			if block.Type != "tool_result" {
				continue
			}
			if toolNames[block.ToolCallID] == assistant.SkillToolName {
				if block.IsError {
					// Failed loads are short tool errors; keep them as stored.
					continue
				}
				if !replayed[block.ToolCallID] {
					block.Text = clearedSkillMarker
				} else {
					block.Text = assistant.Excerpt(block.Text, 16*1024, 16*1024)
				}
				continue
			}
			if toolNames[block.ToolCallID] == assistant.WaitToolName {
				// Wait results are tiny and stay as stored, whether they finished or not.
				continue
			}
			if toolNames[block.ToolCallID] == assistant.AskUserToolName {
				// An ask_user result is the user's answer: short, and meaningful to the
				// model exactly as stored ("user answered: …" or "the user did not answer").
				continue
			}
			if call, ok := mcpByToolCall[block.ToolCallID]; ok {
				switch call.Status {
				case "denied":
					block.Text = deniedMCPCallMarker
				case "failed":
					if call.Reason != "" {
						block.Text = "MCP server " + call.ServerName + " failed: " +
							assistant.Excerpt(call.Reason, 16*1024, 16*1024)
					} else {
						block.Text = "[MCP tool call failed]"
					}
				case "finished":
					if call.IsError {
						// An error result is short and actionable; it is always kept and
						// never consumes a replay slot.
						block.Text = assistant.Excerpt(call.Output, 16*1024, 16*1024)
					} else if !replayed[block.ToolCallID] {
						block.Text = clearedMCPCallMarker
					} else {
						block.Text = assistant.Excerpt(call.Output, 16*1024, 16*1024)
					}
				case "awaiting_confirmation", "running", "interrupted":
					block.Text = fmt.Sprintf("[MCP tool call did not finish: %s]", call.Status)
				}
				continue
			}
			if strings.HasPrefix(toolNames[block.ToolCallID], assistant.MCPToolPrefix) {
				block.Text = missingMCPCallMarker
				continue
			}
			if search, ok := logsByToolCall[block.ToolCallID]; ok {
				// A log result is always the evidence the user asked for: there is no
				// display/analysis distinction. An unfinished search, though, must never
				// look like a success.
				switch {
				case search.Status != "finished":
					block.Text = fmt.Sprintf("[log search did not finish: %s]", search.Status)
				case !replayed[block.ToolCallID]:
					block.Text = clearedLogSearchMarker
				default:
					block.Text = assistant.Excerpt(search.Output, 16*1024, 16*1024)
				}
				continue
			}
			if toolNames[block.ToolCallID] == "search_logs" {
				block.Text = missingLogSearchMarker
				continue
			}
			run, ok := byToolCall[block.ToolCallID]
			switch {
			case !ok:
				block.Text = assistant.WithheldMarker
			case run.Sensitive:
				block.Text = assistant.WithheldMarker
			case run.Mode != "analysis":
				// The user saw this output in the card. Name the display so the model does
				// not read "withheld" as a security block and retry the command.
				if run.ExitCode != nil {
					block.Text = assistant.DisplayedResult(*run.ExitCode)
				} else {
					block.Text = assistant.DisplayedMarker
				}
			case run.Status != "finished" || run.ExitCode == nil || *run.ExitCode != 0:
				block.Text = fmt.Sprintf("[command did not succeed: %s]", run.Status)
			case !replayed[block.ToolCallID]:
				block.Text = clearedOutputMarker
			default:
				block.Text = assistant.Excerpt(run.Output, 16*1024, 16*1024)
			}
		}
	}
	return result, nil
}

// recentReplayIDs returns the tool call ids whose stored result should be replayed in
// full: the newest maxReplayedToolOutputs replayable results, commands, log searches and
// MCP calls sharing one budget. A result that would only replay a marker does not consume
// a slot.
func recentReplayIDs(messages []provider.Message, byToolCall map[string]store.ToolRun,
	logsByToolCall map[string]store.LogSearch, mcpByToolCall map[string]store.MCPCall,
	toolNames map[string]string) map[string]bool {
	recent := make(map[string]bool, maxReplayedToolOutputs)
	for i := len(messages) - 1; i >= 0 && len(recent) < maxReplayedToolOutputs; i-- {
		blocks := messages[i].Content
		for j := len(blocks) - 1; j >= 0 && len(recent) < maxReplayedToolOutputs; j-- {
			if blocks[j].Type != "tool_result" {
				continue
			}
			id := blocks[j].ToolCallID
			if toolNames[id] == assistant.SkillToolName {
				if !blocks[j].IsError {
					recent[id] = true
				}
				continue
			}
			if toolNames[id] == assistant.WaitToolName {
				// Wait results stay as stored and never count against the budget.
				continue
			}
			if toolNames[id] == assistant.AskUserToolName {
				// Question answers stay as stored and never count against the budget.
				continue
			}
			if call, ok := mcpByToolCall[id]; ok {
				if call.Status == "finished" && !call.IsError {
					recent[id] = true
				}
				continue
			}
			if search, ok := logsByToolCall[id]; ok {
				if search.Status == "finished" {
					recent[id] = true
				}
				continue
			}
			run, ok := byToolCall[id]
			if !ok || run.Mode != "analysis" || run.Sensitive || run.Status != "finished" ||
				run.ExitCode == nil || *run.ExitCode != 0 {
				continue
			}
			recent[id] = true
		}
	}
	return recent
}

// withoutPurpose drops the user-facing step sentence from a replayed tool call. The
// sentence was already seen when the model wrote it, and the command plus its flags are
// all the model needs to read its own past call.
func withoutPurpose(input json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input, &fields); err != nil {
		return input
	}
	if _, ok := fields["purpose"]; !ok {
		return input
	}
	delete(fields, "purpose")
	cleaned, err := json.Marshal(fields)
	if err != nil {
		return input
	}
	return cleaned
}

// runToolSink persists tool runs for the active run.
type runToolSink struct {
	s              *Server
	conversationID uuid.UUID
	userID         uuid.UUID
	clusterName    string
	emit           func(assistant.Event)
	toolCallID     string
	command        string
	classification string
	mode           string
	initiator      string
	started        time.Time
}

// who returns the initiator, defaulting to the model-driven path.
func (sink *runToolSink) who() string {
	if sink.initiator == "" {
		return "assistant"
	}
	return sink.initiator
}

// toolPurpose reads the step sentence the model wrote before a command. A typed command
// has no model block, so its purpose is empty.
func toolPurpose(call provider.Block) string {
	var input struct {
		Purpose string `json:"purpose"`
	}
	if err := json.Unmarshal(call.Input, &input); err != nil {
		return ""
	}
	return strings.TrimSpace(input.Purpose)
}

func (sink *runToolSink) Record(ctx context.Context, call provider.Block, parsed *assistant.ParsedCommand, mode string) (string, error) {
	sink.toolCallID = call.ToolCallID
	sink.started = time.Now()
	sink.classification = classificationName(parsed.Verdict.Kind)
	sink.mode = mode
	sink.command = parsed.Tool + " " + strings.Join(parsed.Args, " ")
	run, err := sink.s.db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: sink.conversationID,
		ToolCallID:     call.ToolCallID,
		Command:        sink.command,
		Classification: sink.classification,
		Mode:           mode,
		Initiator:      sink.who(),
		Status:         "running",
		Purpose:        toolPurpose(call),
	})
	if err != nil {
		return "", err
	}
	sensitive := parsed.Verdict.Sensitive
	if sensitive {
		if err := sink.s.db.UpdateToolRun(ctx, run.ID, store.ToolRunUpdate{Sensitive: &sensitive}); err != nil {
			return "", err
		}
	}
	return run.ID.String(), nil
}

// RecordExisting reuses the confirmation row for the executed run.
func (sink *runToolSink) RecordExisting(ctx context.Context, toolRunID string, call provider.Block, parsed *assistant.ParsedCommand, mode string) error {
	id, err := uuid.Parse(toolRunID)
	if err != nil {
		return err
	}
	sink.toolCallID = call.ToolCallID
	sink.started = time.Now()
	sink.classification = classificationName(parsed.Verdict.Kind)
	sink.mode = mode
	sink.command = parsed.Tool + " " + strings.Join(parsed.Args, " ")
	status := "running"
	sensitive := parsed.Verdict.Sensitive
	return sink.s.db.UpdateToolRun(ctx, id, store.ToolRunUpdate{
		Status: status, Mode: mode, Sensitive: &sensitive, Command: sink.command,
		Purpose: toolPurpose(call),
	})
}

func (sink *runToolSink) Finish(ctx context.Context, toolRunID string, result assistant.ExecResult, output string, interrupted bool, reason string) error {
	id, err := uuid.Parse(toolRunID)
	if err != nil {
		return err
	}
	status := "finished"
	if interrupted {
		status = "interrupted"
	}
	finished := sink.s.now()
	exit := result.ExitCode
	if interrupted {
		exit = -1
	}
	if output != "" {
		output = output[:min(len(output), assistantMaxOutputBytes)]
	}
	bytes := int64(len(output))
	lines := int64(strings.Count(output, "\n"))
	// The run may have been cancelled; the bookkeeping must still be recorded.
	persistCtx := context.WithoutCancel(ctx)
	if err := sink.s.db.UpdateToolRun(persistCtx, id, store.ToolRunUpdate{
		Status: status, ExitCode: &exit, Output: &output,
		OutputBytes: &bytes, OutputLines: &lines, FinishedAt: &finished,
		FinishReason: reason,
	}); err != nil {
		return err
	}
	sink.s.audit(persistCtx, "assistant.command", "assistant_tool_run", toolRunID, map[string]any{
		"cluster":        sink.clusterName,
		"command":        sink.command,
		"classification": sink.classification,
		"mode":           sink.mode,
		"exit_code":      exit,
		"duration_ms":    time.Since(sink.started).Milliseconds(),
		"output_bytes":   bytes,
		"initiator":      sink.who(),
	})
	return nil
}

// interruptRunning marks any run still marked running as interrupted. The agent's
// Finish call usually does this already; this is the backstop for a cancelled context.
func (sink *runToolSink) interruptRunning(ctx context.Context) {
}

// chatExecutor mints a short-lived gateway token per command and retries once on an
// expired token. A 403 is an authorization decision and is never retried.
type chatExecutor struct {
	s           *Server
	userID      uuid.UUID
	clusterID   uuid.UUID
	clusterName string
	userEmail   string
	base        assistant.Executor
	// followHandle is the chat turn's run handle. When set, a display follow gets its own
	// cancellation scope so Stop ends the follow and the turn continues; the typed path
	// leaves it nil, because a typed Stop ends the whole run.
	followHandle *runHandle
}

func (s *Server) newChatExecutor(ctx context.Context, user *store.User, conversation *store.Conversation) (*chatExecutor, error) {
	if s.assistantExecutor == nil {
		return nil, errors.New("executor is not configured")
	}
	executor := &chatExecutor{
		s: s, userID: user.ID, clusterID: conversation.ClusterID,
		clusterName: conversation.ClusterName, userEmail: user.Email,
		base: s.assistantExecutor,
	}
	if _, err := executor.kubeconfig(ctx); err != nil {
		return nil, err
	}
	return executor, nil
}

func (c *chatExecutor) kubeconfig(ctx context.Context) ([]byte, error) {
	if c.s.cfg.AssistantGatewayURL == "" {
		return nil, errors.New("assistant gateway URL is not configured")
	}
	token, err := c.s.mintChatToken(ctx, c.userID, c.clusterID)
	if err != nil {
		return nil, err
	}
	return c.s.executorKubeconfig(c.clusterName, c.userEmail, token)
}

// Execute runs one command, retrying once after an authentication failure. Output streams
// as it arrives; a retry emits a reset first so the card shows one clean execution. A
// retry happens once: the second result is final, so a persistent 401 cannot loop.
func (c *chatExecutor) Execute(ctx context.Context, req assistant.ExecRequest, onEvent func(assistant.ExecEvent)) (assistant.ExecResult, error) {
	kubeconfig, err := c.kubeconfig(ctx)
	if err != nil {
		return assistant.ExecResult{ExitCode: -1}, err
	}
	emit := onEvent
	if emit == nil {
		emit = func(assistant.ExecEvent) {}
	}
	req.Kubeconfig = kubeconfig
	if req.Follow && c.followHandle != nil {
		// A display follow runs in its own scope: Stop cancels it (with a cause the agent
		// recognizes) and the turn ctx stays alive.
		var stop context.CancelCauseFunc
		ctx, stop = context.WithCancelCause(ctx)
		c.followHandle.setFollowStop(func() { stop(assistant.ErrUserStopped) })
		defer func() {
			c.followHandle.setFollowStop(nil)
			stop(nil)
		}()
	}
	result, err := c.base.Execute(ctx, req, emit)
	if err != nil {
		return result, stoppedError(ctx, err)
	}
	// Only a failed command is eligible. Streamed output is application data (it can be
	// kubectl logs), so it is never inspected for authentication text.
	if result.ExitCode == 0 || !isUnauthorized(result.StderrTail) {
		return result, nil
	}
	retryKubeconfig, err := c.kubeconfig(ctx)
	if err != nil {
		return result, err
	}
	req.Kubeconfig = retryKubeconfig
	// The failed attempt's chunks already reached the card and the capture. Clear both;
	// the handlers map this to a reset of the stored output.
	emit(assistant.ExecEvent{Type: "reset"})
	result, err = c.base.Execute(ctx, req, emit)
	return result, stoppedError(ctx, err)
}

// stoppedError translates the cancellation of a follow the user stopped into the sentinel
// the agent recognizes; every other error is passed through unchanged.
func stoppedError(ctx context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(ctx), assistant.ErrUserStopped) {
		return assistant.ErrUserStopped
	}
	return err
}

// isUnauthorized matches the three places a rejected chat token is reported: the API
// server (an "Error from server (Unauthorized)" line), the gateway, which answers before
// the API server is reached with a bare "invalid or expired token", and kubectl's generic
// rendering of any 401 with a non-JSON body. Application log lines are never matched: only
// a failed command's stderr tail is checked.
func isUnauthorized(stderr string) bool {
	if strings.Contains(stderr, "(Unauthorized)") && strings.Contains(stderr, "Error from server") {
		return true
	}
	return strings.Contains(stderr, "invalid or expired token") ||
		strings.Contains(stderr, "the server has asked for the client to provide credentials")
}

// runConfirmer waits for the user's click on a mutation.
type runConfirmer struct {
	s              *Server
	handle         *runHandle
	conversationID uuid.UUID
	clusterName    string
	emit           func(assistant.Event)
	initiator      string
}

func (c *runConfirmer) who() string {
	if c.initiator == "" {
		return "assistant"
	}
	return c.initiator
}

func (c *runConfirmer) Confirm(ctx context.Context, req assistant.ConfirmRequest) (string, bool, error) {
	// A rule the user set earlier in this conversation skips the card: the action runs
	// directly, recorded as a normal mutation run. A lookup failure asks (fail closed).
	if req.SimilarityKey != "" {
		allowed, err := c.s.db.ConversationAllowRuleExists(ctx, c.conversationID, req.SimilarityKey)
		if err != nil {
			c.s.logger.Warn("allow rule lookup failed", "error", err)
		} else if allowed {
			run, err := c.s.db.CreateToolRun(ctx, store.NewToolRun{
				ConversationID: c.conversationID,
				ToolCallID:     req.ToolCallID,
				Command:        req.Command,
				Classification: "mutation",
				Mode:           req.Mode,
				Initiator:      c.who(),
				Status:         "running",
			})
			if err != nil {
				return "", false, err
			}
			toolRunID := run.ID.String()
			c.emit(assistant.Event{
				Type: "command_started", ToolRunID: toolRunID, Command: req.Command,
				Kind: "mutation", Reason: "approved", Classification: "mutation", Initiator: c.who(),
				ReadOutput: req.Mode == "analysis",
			})
			return toolRunID, true, nil
		}
	}
	run, err := c.s.db.CreateToolRun(ctx, store.NewToolRun{
		ConversationID: c.conversationID,
		ToolCallID:     req.ToolCallID,
		Command:        req.Command,
		Classification: "mutation",
		Mode:           req.Mode,
		Initiator:      c.who(),
		Status:         "awaiting_confirmation",
	})
	if err != nil {
		return "", false, err
	}
	toolRunID := run.ID.String()
	c.emit(assistant.Event{
		Type: "confirmation_required", ToolRunID: toolRunID, Command: req.Command,
		Kind: "mutation", Reason: req.Reason, ConversationID: c.conversationID.String(),
	})
	channel := c.handle.registerPending(req.ToolCallID)
	defer c.handle.unregisterPending(req.ToolCallID)

	// No timer: a pending approval waits until the user approves, denies, clicks Stop,
	// or closes the tab (the run context ends and the row becomes interrupted).
	select {
	case decision := <-channel:
		if decision == decisionDeny {
			// A denial is not a command that started: emit command_denied only, or the
			// UI leaves a card spinning on a command that will never run.
			_ = c.s.db.UpdateToolRun(ctx, run.ID, store.ToolRunUpdate{Status: "denied"})
			c.emit(assistant.Event{
				Type: "command_denied", ToolRunID: toolRunID, Command: req.Command, Reason: "denied",
			})
			return toolRunID, false, nil
		}
		if decision == decisionApproveSimilar && req.SimilarityKey != "" {
			if err := c.s.db.AddConversationAllowRule(ctx, c.conversationID, req.SimilarityKey); err != nil {
				c.s.logger.Warn("record allow rule failed", "error", err)
			}
		}
		_ = c.s.db.UpdateToolRun(ctx, run.ID, store.ToolRunUpdate{Status: "running"})
		c.emit(assistant.Event{
			Type: "command_started", ToolRunID: toolRunID, Command: req.Command,
			Kind: "mutation", Reason: "approved", Classification: "mutation", Initiator: c.who(),
			// The agent repeats this event with the purpose sentence. Both carry the
			// output mode so the console hides an intermediate step's card from the start.
			ReadOutput: req.Mode == "analysis",
		})
		return toolRunID, true, nil
	case <-ctx.Done():
		status := "interrupted"
		_ = c.s.db.UpdateToolRun(context.WithoutCancel(ctx), run.ID, store.ToolRunUpdate{Status: status})
		return toolRunID, false, ctx.Err()
	}
}

// runAsker waits for the user's answer to one ask_user call. The agent emits the
// question_required and question_answered events; this type only parks the run until the
// answer arrives on the POST .../questions/{toolCallID}/answer route. There is no timer:
// Stop or a dropped connection cancels ctx and ends the run instead.
type runAsker struct {
	handle *runHandle
}

func (a *runAsker) Ask(ctx context.Context, req assistant.AskRequest) (string, bool, error) {
	channel := a.handle.registerQuestion(req.ToolCallID)
	defer a.handle.unregisterQuestion(req.ToolCallID)
	select {
	case answer := <-channel:
		return answer, true, nil
	case <-ctx.Done():
		return "", false, ctx.Err()
	}
}

// handleAssistantQuestionAnswer delivers the user's answer to a pending ask_user call.
func (s *Server) handleAssistantQuestionAnswer(w http.ResponseWriter, r *http.Request) {
	conversationID, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	toolCallID := r.PathValue("toolCallID")
	if toolCallID == "" {
		writeError(w, http.StatusBadRequest, "tool call id is required")
		return
	}
	var request struct {
		Answer string `json:"answer"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	answer := strings.TrimSpace(request.Answer)
	if answer == "" {
		writeError(w, http.StatusBadRequest, "answer is required")
		return
	}
	if utf8.RuneCountInString(answer) > assistantMaxAnswerRunes {
		writeError(w, http.StatusBadRequest, "answer is too long")
		return
	}
	user := userFrom(r.Context())
	if _, err := s.db.GetConversationForUser(r.Context(), conversationID, user.ID); err != nil {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	handle, ok := s.runs.handle(conversationID)
	if !ok {
		writeError(w, http.StatusConflict, "no active run")
		return
	}
	if !handle.answerQuestion(toolCallID, answer) {
		writeError(w, http.StatusConflict, "no pending question")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func classificationName(kind assistant.Kind) string {
	if kind == assistant.KindMutation {
		return "mutation"
	}
	return "read_only"
}

func mustJSON(value any) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}

func parseSeq(value string) (int64, error) {
	var seq int64
	_, err := fmt.Sscanf(value, "%d", &seq)
	return seq, err
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
