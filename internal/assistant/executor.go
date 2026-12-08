package assistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// ExecRequest is one command for the executor sidecar.
type ExecRequest struct {
	Argv        []string
	Kubeconfig  []byte
	Timeout     time.Duration
	IdleTimeout time.Duration
	Follow      bool
}

// ExecEvent is one streamed executor event.
type ExecEvent struct {
	Type     string // "stdout", "stderr", "exit"
	Data     []byte
	ExitCode int
}

// ExecResult is the outcome of one execution.
type ExecResult struct {
	ExitCode   int
	StderrTail string
	// Reason is why the sidecar stopped the command: "idle", "timeout", "cancelled",
	// "failed", or empty when the command exited on its own.
	Reason string
}

// Executor runs commands for the assistant.
type Executor interface {
	Execute(ctx context.Context, req ExecRequest, onEvent func(ExecEvent)) (ExecResult, error)
}

// ErrUserStopped marks a display follow the user ended with Stop. It is not a failure:
// the output so far stays in their card, and the model is told so instead of being handed
// a raw cancellation.
var ErrUserStopped = errors.New("stopped by the user")

// SidecarExecutor talks to the executor sidecar over its unix socket.
type SidecarExecutor struct {
	socket string
	client *http.Client
}

// NewSidecarExecutor returns an executor that dials the given unix socket.
func NewSidecarExecutor(socket string) *SidecarExecutor {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socket)
		},
	}
	return &SidecarExecutor{
		socket: socket,
		client: &http.Client{Transport: transport},
	}
}

type execWireRequest struct {
	Argv               []string `json:"argv"`
	Kubeconfig         string   `json:"kubeconfig"`
	TimeoutSeconds     int      `json:"timeout_seconds"`
	IdleTimeoutSeconds int      `json:"idle_timeout_seconds"`
	Follow             bool     `json:"follow"`
}

type execWireEvent struct {
	Type     string `json:"type"`
	Data     string `json:"data,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Execute implements Executor by streaming NDJSON events from the sidecar.
func (e *SidecarExecutor) Execute(ctx context.Context, req ExecRequest, onEvent func(ExecEvent)) (ExecResult, error) {
	body, err := json.Marshal(execWireRequest{
		Argv:               req.Argv,
		Kubeconfig:         string(req.Kubeconfig),
		TimeoutSeconds:     int(req.Timeout / time.Second),
		IdleTimeoutSeconds: int(req.IdleTimeout / time.Second),
		Follow:             req.Follow,
	})
	if err != nil {
		return ExecResult{}, fmt.Errorf("encode exec request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://executor/execute", bytes.NewReader(body))
	if err != nil {
		return ExecResult{}, fmt.Errorf("build exec request: %w", err)
	}
	httpReq.Header.Set("content-type", "application/json")

	resp, err := e.client.Do(httpReq)
	if err != nil {
		return ExecResult{}, fmt.Errorf("call executor: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return ExecResult{}, fmt.Errorf("executor returned %d: %s", resp.StatusCode, strings.TrimSpace(string(payload)))
	}

	var result ExecResult
	var stderr strings.Builder
	sawExit := false
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var event execWireEvent
		if err := json.Unmarshal(line, &event); err != nil {
			return ExecResult{}, fmt.Errorf("decode executor event: %w", err)
		}
		switch event.Type {
		case "stdout", "stderr":
			if event.Type == "stderr" {
				stderr.WriteString(event.Data)
				if stderr.Len() > 4096 {
					tail := stderr.String()
					stderr.Reset()
					stderr.WriteString(tail[len(tail)-4096:])
				}
			}
			if onEvent != nil {
				onEvent(ExecEvent{Type: event.Type, Data: []byte(event.Data)})
			}
		case "exit":
			sawExit = true
			result.ExitCode = event.ExitCode
			result.Reason = event.Reason
			if onEvent != nil {
				onEvent(ExecEvent{Type: "exit", ExitCode: event.ExitCode})
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ExecResult{}, fmt.Errorf("read executor stream: %w", err)
	}
	if !sawExit {
		// The sidecar closed the stream without reporting an exit: the command was
		// killed, crashed, or the connection broke. It did not succeed.
		return ExecResult{ExitCode: -1, StderrTail: stderr.String()},
			errors.New("executor stream ended without an exit event")
	}
	result.StderrTail = stderr.String()
	return result, nil
}
