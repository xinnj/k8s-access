// Command k8s-headlamp supervises the vendored Headlamp server in the portal
// pod's manage sidecar. It restarts the server when the portal rewrites the
// kubeconfig and exits non-zero when the server dies on its own so the
// container restart policy applies.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const (
	defaultListen       = "127.0.0.1:4466"
	defaultPollInterval = 2 * time.Second
	childGracePeriod    = 5 * time.Second
	healthcheckTimeout  = 2 * time.Second
)

type config struct {
	serverBin    string
	kubeconfig   string
	listenHost   string
	listenPort   string
	staticDir    string
	pluginsDir   string
	baseURL      string
	pollInterval time.Duration
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	// The chart probes the sidecar with an exec probe, because Headlamp binds
	// loopback only and kubelet network probes cannot reach a pod's loopback.
	// This mode needs nothing but HEADLAMP_LISTEN.
	if isHealthcheck(os.Args[1:]) {
		if err := runHealthcheck(os.Getenv); err != nil {
			fmt.Fprintln(os.Stderr, "k8s-headlamp:", err)
			os.Exit(1)
		}
		return
	}

	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "k8s-headlamp:", err)
		os.Exit(1)
	}

	if err := runSupervisor(context.Background(), cfg); err != nil {
		fmt.Fprintln(os.Stderr, "k8s-headlamp:", err)
		os.Exit(1)
	}
}

// isHealthcheck reports whether the process was started in probe mode.
func isHealthcheck(args []string) bool {
	for _, arg := range args {
		if arg == "-healthcheck" {
			return true
		}
	}
	return false
}

// runHealthcheck performs one GET against the Headlamp health endpoint and
// returns nil only for HTTP 200. It deliberately reads nothing but
// HEADLAMP_LISTEN and HEADLAMP_BASE_URL so it works while the supervisor is
// still waiting for the kubeconfig.
func runHealthcheck(getenv func(string) string) error {
	target, err := healthcheckURL(getenv("HEADLAMP_LISTEN"), getenv("HEADLAMP_BASE_URL"))
	if err != nil {
		return err
	}

	client := &http.Client{Timeout: healthcheckTimeout}
	resp, err := client.Get(target)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Drain a bounded amount so the one-shot request can reuse the connection.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", target, resp.Status)
	}
	return nil
}

// healthcheckURL builds the loopback health URL for HEADLAMP_LISTEN. Headlamp
// serves /healthz under its base URL, so the probe must carry the same prefix
// the portal proxies.
func healthcheckURL(listen, baseURL string) (string, error) {
	if listen == "" {
		listen = defaultListen
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("HEADLAMP_LISTEN %q: %w", listen, err)
	}
	if port == "" {
		return "", fmt.Errorf("HEADLAMP_LISTEN %q: port is required", listen)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if strings.ContainsAny(baseURL, "?#") {
		return "", fmt.Errorf("HEADLAMP_BASE_URL %q: must not carry a query or fragment", baseURL)
	}
	if baseURL != "" && !strings.HasPrefix(baseURL, "/") {
		return "", fmt.Errorf("HEADLAMP_BASE_URL %q: must start with /", baseURL)
	}
	return "http://" + net.JoinHostPort(host, port) + baseURL + "/healthz", nil
}

// loadConfig reads the sidecar environment. Every path and the base URL are
// required; the listen address and poll interval have defaults.
func loadConfig(getenv func(string) string) (config, error) {
	values := make(map[string]string, 5)
	for _, name := range []string{
		"HEADLAMP_SERVER_BIN",
		"HEADLAMP_KUBECONFIG",
		"HEADLAMP_STATIC_DIR",
		"HEADLAMP_PLUGINS_DIR",
		"HEADLAMP_BASE_URL",
	} {
		value := getenv(name)
		if value == "" {
			return config{}, fmt.Errorf("%s is required", name)
		}
		values[name] = value
	}

	listen := getenv("HEADLAMP_LISTEN")
	if listen == "" {
		listen = defaultListen
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return config{}, fmt.Errorf("HEADLAMP_LISTEN %q: %w", listen, err)
	}
	if port == "" {
		return config{}, fmt.Errorf("HEADLAMP_LISTEN %q: port is required", listen)
	}

	pollInterval := defaultPollInterval
	if raw := getenv("HEADLAMP_POLL_INTERVAL"); raw != "" {
		pollInterval, err = time.ParseDuration(raw)
		if err != nil {
			return config{}, fmt.Errorf("HEADLAMP_POLL_INTERVAL %q: %w", raw, err)
		}
		if pollInterval <= 0 {
			return config{}, fmt.Errorf("HEADLAMP_POLL_INTERVAL %q: must be positive", raw)
		}
	}

	// Headlamp is only reachable through the portal proxy, which strips its own
	// path prefix before forwarding. Headlamp still needs that prefix to build
	// browser-absolute asset URLs and to scope its router, so the same value is
	// passed to it as -base-url.
	baseURL := strings.TrimRight(values["HEADLAMP_BASE_URL"], "/")
	if strings.ContainsAny(baseURL, "?#") {
		return config{}, fmt.Errorf("HEADLAMP_BASE_URL %q: must not carry a query or fragment", baseURL)
	}
	if baseURL != "" && !strings.HasPrefix(baseURL, "/") {
		return config{}, fmt.Errorf("HEADLAMP_BASE_URL %q: must start with /", baseURL)
	}

	return config{
		serverBin:    values["HEADLAMP_SERVER_BIN"],
		kubeconfig:   values["HEADLAMP_KUBECONFIG"],
		listenHost:   host,
		listenPort:   port,
		staticDir:    values["HEADLAMP_STATIC_DIR"],
		pluginsDir:   values["HEADLAMP_PLUGINS_DIR"],
		baseURL:      baseURL,
		pollInterval: pollInterval,
	}, nil
}

// serverArgs is the headlamp-server command line. It deliberately leaves the
// response cache and the shared service account token disabled.
func (c config) serverArgs() []string {
	args := []string{
		"-html-static-dir", c.staticDir,
		"-plugins-dir", c.pluginsDir,
		"-kubeconfig", c.kubeconfig,
		"-base-url", c.baseURL,
	}
	if c.listenHost != "" {
		args = append(args, "-listen-addr", c.listenHost)
	}
	return append(args, "-port", c.listenPort)
}

// runSupervisor starts headlamp-server and keeps it in step with the
// kubeconfig file. It returns an error when the server exits on its own; a
// context cancellation or a forwarded SIGINT/SIGTERM is an orderly shutdown.
func runSupervisor(ctx context.Context, cfg config) error {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	hash, ok, err := waitForKubeconfig(ctx, cfg, signals)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}

	for {
		cmd, exited, err := startServer(cfg)
		if err != nil {
			return err
		}

		next, restart, err := superviseChild(ctx, cfg, cmd, exited, signals, hash)
		if err != nil {
			return err
		}
		if !restart {
			return nil
		}
		hash = next
	}
}

func startServer(cfg config) (*exec.Cmd, <-chan error, error) {
	cmd := exec.Command(cfg.serverBin, cfg.serverArgs()...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("start %s: %w", cfg.serverBin, err)
	}

	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
	}()
	return cmd, exited, nil
}

// superviseChild waits for a reason to act and reports whether the server must
// be restarted with the returned kubeconfig hash.
func superviseChild(
	ctx context.Context,
	cfg config,
	cmd *exec.Cmd,
	exited <-chan error,
	signals <-chan os.Signal,
	hash string,
) (string, bool, error) {
	ticker := time.NewTicker(cfg.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			stopChild(cmd, exited, syscall.SIGTERM)
			return "", false, nil
		case sig := <-signals:
			stopChild(cmd, exited, sig)
			return "", false, nil
		case err := <-exited:
			return "", false, fmt.Errorf("headlamp-server exited unexpectedly: %w", err)
		case <-ticker.C:
			next, err := fileHash(cfg.kubeconfig)
			if err != nil {
				slog.Warn("cannot read kubeconfig", "path", cfg.kubeconfig, "error", err)
				continue
			}
			if next != hash {
				slog.Info("kubeconfig changed; restarting headlamp-server", "path", cfg.kubeconfig)
				stopChild(cmd, exited, syscall.SIGTERM)
				return next, true, nil
			}
		}
	}
}

// stopChild asks the server to exit with sig and escalates to SIGKILL after the
// grace period.
func stopChild(cmd *exec.Cmd, exited <-chan error, sig os.Signal) {
	if cmd.Process == nil {
		return
	}
	if err := cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		slog.Warn("signal headlamp-server", "signal", sig, "error", err)
	}

	select {
	case <-exited:
		return
	case <-time.After(childGracePeriod):
		slog.Warn("headlamp-server did not stop in time; killing it", "grace", childGracePeriod)
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			slog.Warn("kill headlamp-server", "error", err)
		}
		<-exited
	}
}

// waitForKubeconfig waits for the portal to write the kubeconfig and returns
// its initial hash. The portal may start slightly after the sidecar. The bool
// result is false when a shutdown arrives before the file exists.
func waitForKubeconfig(
	ctx context.Context,
	cfg config,
	signals <-chan os.Signal,
) (string, bool, error) {
	ticker := time.NewTicker(cfg.pollInterval)
	defer ticker.Stop()

	logged := false
	for {
		hash, err := fileHash(cfg.kubeconfig)
		if err == nil {
			return hash, true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", false, fmt.Errorf("read kubeconfig: %w", err)
		}
		if !logged {
			slog.Info("waiting for kubeconfig", "path", cfg.kubeconfig)
			logged = true
		}

		select {
		case <-ctx.Done():
			return "", false, nil
		case <-signals:
			return "", false, nil
		case <-ticker.C:
		}
	}
}

func fileHash(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum), nil
}
