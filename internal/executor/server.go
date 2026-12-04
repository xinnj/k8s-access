// Package executor runs kubectl and helm as child processes on behalf of the portal.
// It is a separate command in the same image and has no database, encryption key or
// provider key.
package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Config is the executor runtime configuration.
type Config struct {
	SocketPath     string
	KubectlPath    string
	HelmPath       string
	MaxOutputBytes int64
}

// Server is the executor HTTP application.
type Server struct {
	cfg    Config
	logger *slog.Logger
}

// NewServer constructs the executor.
func NewServer(cfg Config) *Server {
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = 1 << 20
	}
	if cfg.KubectlPath == "" {
		cfg.KubectlPath = "kubectl"
	}
	if cfg.HelmPath == "" {
		cfg.HelmPath = "helm"
	}
	return &Server{cfg: cfg, logger: slog.Default()}
}

type executeRequest struct {
	Argv               []string `json:"argv"`
	Kubeconfig         string   `json:"kubeconfig"`
	TimeoutSeconds     int      `json:"timeout_seconds"`
	IdleTimeoutSeconds int      `json:"idle_timeout_seconds"`
	Follow             bool     `json:"follow"`
}

type executeEvent struct {
	Type     string `json:"type"`
	Data     string `json:"data,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// Handler returns the executor handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /execute", s.handleExecute)
	return mux
}

func (s *Server) handleExecute(w http.ResponseWriter, r *http.Request) {
	var request executeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&request); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	tool, args, err := s.validate(request)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// An empty kubeconfig file makes kubectl fall back to the in-cluster configuration,
	// which authenticates as a service account the executor does not have. That turns a
	// missing credential into an opaque "you must be logged in" 401 on the first API call.
	if strings.TrimSpace(request.Kubeconfig) == "" {
		http.Error(w, "kubeconfig is required", http.StatusBadRequest)
		return
	}
	// The kubeconfig also carries the token; only the server line is ever logged.
	s.logger.Info("executor running command", "tool", tool, "server", kubeconfigServer(request.Kubeconfig))

	dir, err := os.MkdirTemp("", "k8s-executor-")
	if err != nil {
		http.Error(w, "could not prepare execution", http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(dir)
	kubeconfigPath := filepath.Join(dir, "kubeconfig")
	if err := os.WriteFile(kubeconfigPath, []byte(request.Kubeconfig), 0o600); err != nil {
		http.Error(w, "could not prepare execution", http.StatusInternalServerError)
		return
	}

	timeout := time.Duration(request.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	idle := time.Duration(request.IdleTimeoutSeconds) * time.Second
	if idle <= 0 {
		idle = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	// The cancel cause distinguishes an idle stop from the wall-clock limit. A SIGKILLed
	// child surfaces as *exec.ExitError too, so the error type alone cannot tell them
	// apart. The cause is read with context.Cause after Wait.
	var (
		causeMu     sync.Mutex
		cancelCause error
	)
	setCause := func(cause error) {
		causeMu.Lock()
		if cancelCause == nil {
			cancelCause = cause
		}
		causeMu.Unlock()
	}
	cancelWithCause := func(cause error) {
		setCause(cause)
		cancel()
	}
	observedCause := func() error {
		causeMu.Lock()
		defer causeMu.Unlock()
		return cancelCause
	}

	command := exec.CommandContext(ctx, tool, args...)
	command.Env = cleanEnv(kubeconfigPath)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		if command.Process == nil {
			return nil
		}
		return syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	command.WaitDelay = 5 * time.Second

	stdout, err := command.StdoutPipe()
	if err != nil {
		http.Error(w, "could not prepare execution", http.StatusInternalServerError)
		return
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		http.Error(w, "could not prepare execution", http.StatusInternalServerError)
		return
	}
	if err := command.Start(); err != nil {
		http.Error(w, "could not start command", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	var (
		writeMu  sync.Mutex
		written  int64
		idleMu   sync.Mutex
		lastSeen = time.Now()
		stop     = make(chan struct{})
	)
	emit := func(event executeEvent) bool {
		writeMu.Lock()
		defer writeMu.Unlock()
		if event.Type == "stdout" || event.Type == "stderr" {
			if written >= s.cfg.MaxOutputBytes {
				return false
			}
			if int64(len(event.Data)) > s.cfg.MaxOutputBytes-written {
				event.Data = event.Data[:s.cfg.MaxOutputBytes-written]
			}
			written += int64(len(event.Data))
		}
		payload, err := json.Marshal(event)
		if err != nil {
			return false
		}
		_, _ = w.Write(append(payload, '\n'))
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	// idleCause marks the stop as an idle timeout; the wall timeout is the context's own
	// DeadlineExceeded, and a client disconnect is the request context ending.
	var errIdle = errors.New("idle")
	go watchIdle(idle, &idleMu, &lastSeen, stop, func() { cancelWithCause(errIdle) })

	var readers sync.WaitGroup
	readers.Add(2)
	touch := func() { idleMu.Lock(); lastSeen = time.Now(); idleMu.Unlock() }
	// Only bytes that were actually forwarded count as activity; dropped output must not
	// keep a silent command alive.
	go streamPipe(stdout, "stdout", emit, touch, &readers)
	go streamPipe(stderr, "stderr", emit, touch, &readers)
	readers.Wait()
	close(stop)

	waitErr := command.Wait()
	exitCode := 0
	reason := ""
	if waitErr != nil {
		var exitErr *exec.ExitError
		cause := observedCause()
		switch {
		case cause == errIdle:
			exitCode = -1
			reason = "idle"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			exitCode = -1
			reason = "timeout"
		case r.Context().Err() != nil:
			exitCode = -1
			reason = "cancelled"
		case errors.As(waitErr, &exitErr):
			exitCode = exitErr.ExitCode()
		default:
			exitCode = -1
			reason = "failed"
		}
	}
	emit(executeEvent{Type: "exit", ExitCode: exitCode, Reason: reason})
}

func (s *Server) validate(request executeRequest) (string, []string, error) {
	if len(request.Argv) == 0 {
		return "", nil, errors.New("argv is required")
	}
	var tool string
	switch request.Argv[0] {
	case "kubectl":
		tool = s.cfg.KubectlPath
	case "helm":
		tool = s.cfg.HelmPath
	default:
		return "", nil, errors.New("unsupported tool")
	}
	for _, arg := range request.Argv[1:] {
		if strings.ContainsAny(arg, "|&;><`$()\n\r") {
			return "", nil, errors.New("unsafe argument")
		}
	}
	return tool, request.Argv[1:], nil
}

func streamPipe(reader io.Reader, kind string, emit func(executeEvent) bool, touch func(), wg *sync.WaitGroup) {
	defer wg.Done()
	buffer := make([]byte, 32*1024)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			if emit(executeEvent{Type: kind, Data: string(buffer[:n])}) {
				touch()
			}
		}
		if err != nil {
			return
		}
	}
}

func watchIdle(idle time.Duration, mu *sync.Mutex, lastSeen *time.Time, stop <-chan struct{}, cancel context.CancelFunc) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			mu.Lock()
			stale := time.Since(*lastSeen) > idle
			mu.Unlock()
			if stale {
				cancel()
				return
			}
		}
	}
}

// kubeconfigServer extracts the first "server:" value for logs. The kubeconfig also holds
// a token, so only this one line is ever read.
func kubeconfigServer(config string) string {
	for _, line := range strings.Split(config, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "server:") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "server:"))
		}
	}
	return ""
}

// cleanEnv returns a minimal environment without proxies or injected credentials.
func cleanEnv(kubeconfigPath string) []string {
	env := []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=/tmp",
		"KUBECONFIG=" + kubeconfigPath,
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "SSL_CERT_FILE", "SSL_CERT_DIR", "TZ":
			env = append(env, entry)
		}
	}
	return env
}

// Serve listens on the unix socket and serves until the context ends.
func (s *Server) Serve(ctx context.Context) error {
	if s.cfg.SocketPath == "" {
		return errors.New("socket path is required")
	}
	if err := os.MkdirAll(filepath.Dir(s.cfg.SocketPath), 0o755); err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	_ = os.Remove(s.cfg.SocketPath)
	listener, err := net.Listen("unix", s.cfg.SocketPath)
	if err != nil {
		return fmt.Errorf("listen on socket: %w", err)
	}
	if err := os.Chmod(s.cfg.SocketPath, 0o600); err != nil {
		_ = listener.Close()
		return fmt.Errorf("secure socket: %w", err)
	}
	server := &http.Server{Handler: s.Handler()}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
