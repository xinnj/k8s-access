package portal

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/store"
)

var (
	errConsoleForbidden      = errors.New("no access to this cluster")
	errConsoleClusterMissing = errors.New("cluster not found")
	errConsoleClusterReady   = errors.New("cluster is not ready")
)

// isTypedCommand reports whether the input is a kubectl or helm command line rather than
// a question for the model. Only the first token is inspected; ParseCommand does the real
// validation and reports the error to the user.
func isTypedCommand(content string) bool {
	fields := strings.Fields(strings.TrimSpace(content))
	if len(fields) == 0 {
		return false
	}
	return fields[0] == "kubectl" || fields[0] == "helm"
}

// handleConsoleMessage runs one typed command. It never calls the LLM, so it needs only
// the console to be available, not the provider.
func (s *Server) handleConsoleMessage(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ConversationID string `json:"conversation_id"`
		ClusterID      string `json:"cluster_id"`
		Content        string `json:"content"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	content := strings.TrimSpace(request.Content)
	if content == "" {
		writeError(w, http.StatusBadRequest, "content is required")
		return
	}
	if !isTypedCommand(content) {
		writeError(w, http.StatusBadRequest,
			"only kubectl or helm commands are accepted here; use the chat endpoint for questions")
		return
	}
	available, err := s.consoleAvailable(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check console availability")
		return
	}
	if !available {
		writeError(w, http.StatusConflict, "the cluster console is not configured")
		return
	}
	user := userFrom(r.Context())
	if !s.commandLimiter.Allow(user.ID.String()) {
		writeError(w, http.StatusTooManyRequests, "too many commands; try again in a minute")
		return
	}
	// Parse before opening the SSE stream: once the stream is open the only way to report
	// a bad command is an error event, and the composer cannot turn that into a form error.
	parsed, err := assistant.ParseCommand(content)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	conversation, err := s.resolveConsoleConversation(r.Context(), user,
		request.ConversationID, request.ClusterID, content)
	if err != nil {
		switch {
		case errors.Is(err, errConsoleForbidden):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, errConsoleClusterMissing), errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errConsoleClusterReady):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "could not open a conversation")
		}
		return
	}

	handle := &runHandle{Stream: assistant.NewStream(1 << 20), pending: map[string]chan confirmationDecision{}}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	handle.stop = cancel
	// A display follow is a watch: a sleeping tab or a network blip must not kill it.
	// The run outlives the viewer's request, and Stop becomes the only early end; the
	// follow and idle limits still bound it, and the stored row keeps its output.
	if parsed.Follow && parsed.Verdict.Kind != assistant.KindMutation {
		runCtx, runCancel := context.WithCancel(context.WithoutCancel(r.Context()))
		defer runCancel()
		ctx = runCtx
		handle.stop = runCancel
	}
	if err := s.runs.start(conversation.ID, user.ID, handle); err != nil {
		if errors.Is(err, errRunActive) {
			writeError(w, http.StatusConflict, "the console is still working")
			return
		}
		writeError(w, http.StatusTooManyRequests, "too many concurrent console runs")
		return
	}
	defer s.runs.finish(conversation.ID)

	// Name an untitled conversation from its first command. The auto-create path already
	// titled it; this covers a conversation the user created empty and then used.
	if title := conversationTitle(content); title != "" {
		if err := s.db.SetConversationTitleIfEmpty(context.WithoutCancel(r.Context()),
			conversation.ID, user.ID, title); err != nil {
			s.logger.Warn("set conversation title failed", "error", err)
		}
	}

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

	heartbeatStop := make(chan struct{})
	heartbeatDone := make(chan struct{})
	go s.heartbeat(w, flusher, &writeMu, heartbeatStop, heartbeatDone)
	defer func() {
		close(heartbeatStop)
		<-heartbeatDone
	}()

	s.runTypedCommand(ctx, conversation, user, parsed, content, handle, emit)
	_ = s.db.TouchConversation(context.WithoutCancel(ctx), conversation.ID, s.now())
}

// resolveConsoleConversation returns the conversation named in the request, or the user's
// most recent active conversation on the cluster, creating one when none exists. Creation
// repeats the checks of handleAssistantCreateConversation so the console cannot open a
// conversation on a cluster the user cannot reach.
func (s *Server) resolveConsoleConversation(ctx context.Context, user *store.User, conversationID, clusterID, content string) (*store.Conversation, error) {
	if strings.TrimSpace(conversationID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(conversationID))
		if err != nil {
			return nil, errConsoleClusterMissing
		}
		conversation, err := s.db.GetConversationForUser(ctx, id, user.ID)
		if err != nil {
			return nil, err
		}
		return conversation, nil
	}

	clusterUUID, err := uuid.Parse(strings.TrimSpace(clusterID))
	if err != nil {
		return nil, errConsoleClusterMissing
	}
	if err := s.checkConsoleClusterAccess(ctx, user.ID, clusterUUID); err != nil {
		return nil, err
	}
	existing, err := s.db.ListConversationsForUser(ctx, user.ID, &clusterUUID)
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		return &existing[0], nil
	}
	conversation, err := s.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: user.ID, ClusterID: clusterUUID, Title: conversationTitle(content),
	})
	if err != nil {
		return nil, err
	}
	s.pruneConversationsAfterCreate(ctx, user.ID, clusterUUID, conversation.ID)
	return conversation, nil
}

// checkConsoleClusterAccess mirrors the create-conversation checks: the cluster exists, is
// not disabled, is ready, and the user has a grant on this specific cluster.
func (s *Server) checkConsoleClusterAccess(ctx context.Context, userID, clusterID uuid.UUID) error {
	hasAccess, err := s.db.UserHasClusterAccess(ctx, userID, clusterID)
	if err != nil {
		return err
	}
	if !hasAccess {
		return errConsoleForbidden
	}
	cluster, err := s.db.GetCluster(ctx, clusterID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return errConsoleClusterMissing
		}
		return err
	}
	if cluster.Disabled || cluster.ValidationState != store.ValidationReady {
		return errConsoleClusterReady
	}
	grants, err := s.db.ListUserClusterGrants(ctx, userID)
	if err != nil {
		return err
	}
	for _, grant := range grants {
		if grant.ClusterID == clusterID {
			return nil
		}
	}
	return errConsoleForbidden
}

// runTypedCommand executes one parsed command and streams it, mirroring the execution
// half of assistant.runOneCommand without the model.
func (s *Server) runTypedCommand(ctx context.Context, conversation *store.Conversation, user *store.User,
	parsed *assistant.ParsedCommand, content string, handle *runHandle, emit func(assistant.Event)) {
	const mode = "display"
	argv := append([]string{parsed.Tool}, parsed.Args...)
	sink := &runToolSink{
		s: s, conversationID: conversation.ID, userID: user.ID,
		clusterName: conversation.ClusterName, emit: emit,
		initiator: "user", mode: mode, command: content,
		classification: classificationName(parsed.Verdict.Kind),
	}

	// Record the typed command so the transcript shows it.
	message, err := s.db.AppendMessage(ctx, store.NewMessage{
		ConversationID: conversation.ID, Role: "user",
		Content: mustJSON([]map[string]string{{"type": "text", "text": content}}),
	})
	if err != nil {
		emit(assistant.Event{Type: "error", Reason: "could not save the command"})
		return
	}

	toolRunID := ""
	if parsed.Verdict.Kind == assistant.KindMutation {
		confirmer := &runConfirmer{
			s: s, handle: handle, conversationID: conversation.ID,
			clusterName: conversation.ClusterName, emit: emit, initiator: "user",
		}
		var approved bool
		var err error
		toolRunID, approved, err = confirmer.Confirm(ctx, assistant.ConfirmRequest{
			Command: content, Argv: argv, Kind: "mutation",
			Reason: parsed.Verdict.Reason, Mode: mode, SimilarityKey: parsed.SimilarityKey,
		})
		if err != nil {
			emit(assistant.Event{Type: "error", Reason: err.Error()})
			return
		}
		if !approved {
			emit(assistant.Event{Type: "command_denied", ToolRunID: toolRunID, Command: content})
			// The command never ran, so its transcript line goes too: the user is
			// refining it in the composer, not replaying a sent message.
			if err := s.db.DeleteMessage(context.WithoutCancel(ctx), message.ID); err != nil {
				s.logger.Warn("delete canceled command message failed", "error", err)
			}
			return
		}
	} else {
		var err error
		toolRunID, err = sink.Record(ctx, providerBlockFor(content), parsed, mode)
		if err != nil {
			emit(assistant.Event{Type: "error", Reason: "could not record command"})
			return
		}
	}

	// A mutation was already announced by Confirm: emitting command_started again here
	// renders the card twice and overwrites the "approved" reason with the verdict text.
	if parsed.Verdict.Kind != assistant.KindMutation {
		emit(assistant.Event{Type: "command_started", ToolRunID: toolRunID, Command: content,
			Kind: parsed.Verdict.Reason, Classification: classificationName(parsed.Verdict.Kind),
			Initiator: "user"})
	}
	// The confirmer and the sink are separate objects; Finish records duration from
	// started, so seed it here for the mutation path where Record was not called.
	if sink.started.IsZero() {
		sink.started = s.now()
		sink.toolCallID = ""
	}
	capture := assistant.NewCapture(1 << 20)
	timeout := runLimits.Timeout
	if parsed.Follow {
		timeout = runLimits.FollowTimeout
	}
	executor, err := s.newChatExecutor(ctx, user, conversation)
	if err != nil {
		emit(assistant.Event{Type: "error", Reason: "could not prepare the chat token"})
		_ = sink.Finish(ctx, toolRunID, assistant.ExecResult{ExitCode: -1}, "", ctx.Err() != nil, "")
		return
	}
	result, err := executor.Execute(ctx, assistant.ExecRequest{
		Argv: argv, Timeout: timeout, IdleTimeout: runLimits.IdleTimeout, Follow: parsed.Follow,
	}, func(event assistant.ExecEvent) {
		if event.Type == "reset" {
			// A retried attempt starts clean: drop the failed attempt's bytes and tell
			// the card to do the same.
			capture.Reset()
			emit(assistant.Event{Type: "output_reset"})
			return
		}
		if event.Type == "stdout" || event.Type == "stderr" {
			_, _ = capture.Write(event.Data)
			emit(assistant.Event{Type: "output_chunk", Stream: event.Type, Data: string(event.Data)})
		}
	})
	if err != nil {
		interrupted := ctx.Err() != nil
		// Store first, then announce: the console reloads the transcript on this event and
		// must not see the row still running.
		_ = sink.Finish(ctx, toolRunID, assistant.ExecResult{ExitCode: -1}, capture.Output(), interrupted, "")
		emit(assistant.Event{Type: "command_finished", ToolRunID: toolRunID, Command: content, Reason: err.Error(), ExitCode: -1})
		return
	}
	finishReason := ""
	if result.ExitCode != 0 && result.Reason == "idle" {
		finishReason = "idle"
	}
	_ = sink.Finish(ctx, toolRunID, result, capture.Output(), ctx.Err() != nil, finishReason)
	emit(assistant.Event{Type: "command_finished", ToolRunID: toolRunID, Command: content, ExitCode: result.ExitCode, Reason: finishReason})
}

// providerBlockFor builds the tool-call block a typed command records. The ID is stable so
// the row can be matched back to the message if the UI ever needs it.
func providerBlockFor(command string) provider.Block {
	return provider.Block{Type: "tool_call", ToolCallID: "typed", ToolName: "run_command", Text: command}
}
