package portal

import (
	"errors"
	"sync"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
)

var (
	errRunActive = errors.New("a run is already active")
	errUserLimit = errors.New("too many concurrent runs")
	maxUserRuns  = 5
)

// confirmationDecision is the user's answer to one pending confirmation: deny it,
// approve it once, or approve it and allow similar actions in this conversation.
type confirmationDecision int

const (
	decisionDeny confirmationDecision = iota
	decisionApprove
	decisionApproveSimilar
)

// parseConfirmationDecision maps the decision API's string to the three-way value.
func parseConfirmationDecision(value string) (confirmationDecision, bool) {
	switch value {
	case "approve":
		return decisionApprove, true
	case "deny":
		return decisionDeny, true
	case "approve_similar":
		return decisionApproveSimilar, true
	default:
		return decisionDeny, false
	}
}

// runHandle is one active conversation run.
type runHandle struct {
	conversationID uuid.UUID
	userID         uuid.UUID
	Stream         *assistant.Stream
	stop           func()
	stopMu         sync.Mutex
	// stopFollow cancels the display follow that is in flight, if any. While it is set,
	// Stop ends that follow and leaves the turn alive so the model can answer.
	stopFollow func()
	pendingMu  sync.Mutex
	pending    map[string]chan confirmationDecision
	// questions holds the answer channel of each pending ask_user call, keyed by tool
	// call id. Only one tool call runs at a time, so a question and a confirmation are
	// never pending together, but the two use separate maps so their answer types stay
	// clear.
	questions map[string]chan string
}

// setFollowStop registers the cancel for the running display follow, or clears it.
func (h *runHandle) setFollowStop(cancel func()) {
	h.stopMu.Lock()
	h.stopFollow = cancel
	h.stopMu.Unlock()
}

// requestStop ends the running work: a display follow when one is in flight, else the
// whole run.
func (h *runHandle) requestStop() {
	h.stopMu.Lock()
	cancel := h.stopFollow
	h.stopMu.Unlock()
	if cancel != nil {
		cancel()
		return
	}
	h.stop()
}

// runRegistry tracks the one active run per conversation and the per-user cap.
type runRegistry struct {
	mu   sync.Mutex
	runs map[uuid.UUID]*runHandle
}

func newRunRegistry() *runRegistry {
	return &runRegistry{runs: make(map[uuid.UUID]*runHandle)}
}

// start claims the conversation's run slot.
func (r *runRegistry) start(conversationID, userID uuid.UUID, handle *runHandle) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.runs[conversationID]; ok {
		return errRunActive
	}
	userRuns := 0
	for _, existing := range r.runs {
		if existing.userID == userID {
			userRuns++
		}
	}
	if userRuns >= maxUserRuns {
		return errUserLimit
	}
	handle.conversationID = conversationID
	handle.userID = userID
	if handle.pending == nil {
		handle.pending = make(map[string]chan confirmationDecision)
	}
	if handle.questions == nil {
		handle.questions = make(map[string]chan string)
	}
	r.runs[conversationID] = handle
	return nil
}

// reserve claims the conversation's slot for a short non-streaming operation such as a
// rewind, so a send cannot start while it runs. A stop request during it is a no-op.
func (r *runRegistry) reserve(conversationID, userID uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.runs[conversationID]; ok {
		return errRunActive
	}
	r.runs[conversationID] = &runHandle{
		conversationID: conversationID,
		userID:         userID,
		stop:           func() {},
		pending:        map[string]chan confirmationDecision{},
		questions:      map[string]chan string{},
	}
	return nil
}

// finish releases the conversation's slot.
func (r *runRegistry) finish(conversationID uuid.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, conversationID)
}

// handle returns the active run for a conversation.
func (r *runRegistry) handle(conversationID uuid.UUID) (*runHandle, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	handle, ok := r.runs[conversationID]
	return handle, ok
}

// decide delivers a confirmation decision to a pending tool call.
func (h *runHandle) decide(toolCallID string, decision confirmationDecision) bool {
	h.pendingMu.Lock()
	channel, ok := h.pending[toolCallID]
	h.pendingMu.Unlock()
	if !ok {
		return false
	}
	select {
	case channel <- decision:
		return true
	default:
		return false
	}
}

// registerPending creates the decision channel for a tool call.
func (h *runHandle) registerPending(toolCallID string) chan confirmationDecision {
	channel := make(chan confirmationDecision, 1)
	h.pendingMu.Lock()
	h.pending[toolCallID] = channel
	h.pendingMu.Unlock()
	return channel
}

// unregisterPending removes a decision channel.
func (h *runHandle) unregisterPending(toolCallID string) {
	h.pendingMu.Lock()
	delete(h.pending, toolCallID)
	h.pendingMu.Unlock()
}

// registerQuestion creates the answer channel for one ask_user tool call.
func (h *runHandle) registerQuestion(toolCallID string) chan string {
	channel := make(chan string, 1)
	h.pendingMu.Lock()
	if h.questions == nil {
		h.questions = make(map[string]chan string)
	}
	h.questions[toolCallID] = channel
	h.pendingMu.Unlock()
	return channel
}

// answerQuestion delivers the user's answer to a pending ask_user call. It returns
// false when no question with that tool call id is waiting, or it was already answered.
func (h *runHandle) answerQuestion(toolCallID, answer string) bool {
	h.pendingMu.Lock()
	channel, ok := h.questions[toolCallID]
	h.pendingMu.Unlock()
	if !ok {
		return false
	}
	select {
	case channel <- answer:
		return true
	default:
		return false
	}
}

// unregisterQuestion removes an answer channel.
func (h *runHandle) unregisterQuestion(toolCallID string) {
	h.pendingMu.Lock()
	delete(h.questions, toolCallID)
	h.pendingMu.Unlock()
}
