package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// waitForLines waits until path contains at least want non-empty lines and
// returns them.
func waitForLines(t *testing.T, path string, want int) []string {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(path)
		lines := strings.Fields(string(data))
		if err == nil && len(lines) >= want {
			return lines
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d lines in %s (got %d: %q)", want, path, len(lines), string(data))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()

	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write fake server: %v", err)
	}
}

func testConfig(dir string) config {
	return config{
		serverBin:    filepath.Join(dir, "fake-server.sh"),
		kubeconfig:   filepath.Join(dir, "kubeconfig"),
		listenHost:   "127.0.0.1",
		listenPort:   "4466",
		staticDir:    filepath.Join(dir, "static"),
		pluginsDir:   filepath.Join(dir, "plugins"),
		baseURL:      "/k8s-access/headlamp",
		pollInterval: 50 * time.Millisecond,
	}
}

func TestSupervisorRestartsWhenKubeconfigChanges(t *testing.T) {
	dir := t.TempDir()
	pids := filepath.Join(dir, "pids")
	writeScript(t, filepath.Join(dir, "fake-server.sh"), "echo $$ >> "+pids+"\nexec sleep 60\n")

	kubeconfig := filepath.Join(dir, "kubeconfig")
	if err := os.WriteFile(kubeconfig, []byte("kubeconfig-v1\n"), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- runSupervisor(ctx, testConfig(dir))
	}()

	first := waitForLines(t, pids, 1)

	if err := os.WriteFile(kubeconfig, []byte("kubeconfig-v2\n"), 0o600); err != nil {
		t.Fatalf("rewrite kubeconfig: %v", err)
	}

	restarted := waitForLines(t, pids, 2)
	if first[0] == restarted[1] {
		t.Fatalf("child was not restarted, pids: %v", restarted)
	}

	if err := <-done; err != nil {
		t.Fatalf("runSupervisor returned %v, want orderly shutdown on context expiry", err)
	}
}

func TestSupervisorStopsBeforeKubeconfigAppears(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- runSupervisor(ctx, testConfig(dir))
	}()
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runSupervisor returned %v, want nil while waiting for the kubeconfig", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runSupervisor did not stop when the context was cancelled")
	}
}

func TestSupervisorExitsWhenChildExits(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, filepath.Join(dir, "fake-server.sh"), "exit 7\n")
	if err := os.WriteFile(filepath.Join(dir, "kubeconfig"), []byte("kubeconfig\n"), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := runSupervisor(ctx, testConfig(dir))
	if err == nil {
		t.Fatal("runSupervisor returned nil, want an error when the child exits on its own")
	}
	if !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("runSupervisor error = %v, want it to mention the child exit status", err)
	}
}

func TestSupervisorForwardsSIGTERM(t *testing.T) {
	dir := t.TempDir()
	pids := filepath.Join(dir, "pids")
	marker := filepath.Join(dir, "term")
	writeScript(t, filepath.Join(dir, "fake-server.sh"),
		"trap 'echo term > "+marker+"; exit 0' TERM\necho $$ >> "+pids+"\nwhile :; do sleep 0.1; done\n")
	if err := os.WriteFile(filepath.Join(dir, "kubeconfig"), []byte("kubeconfig\n"), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- runSupervisor(ctx, testConfig(dir))
	}()

	waitForLines(t, pids, 1)

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runSupervisor returned %v, want nil after a forwarded signal", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runSupervisor did not stop after SIGTERM")
	}

	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("child did not receive SIGTERM: %v", err)
	}
}

func TestLoadConfigRequiresEnv(t *testing.T) {
	all := map[string]string{
		"HEADLAMP_SERVER_BIN":  "/headlamp/headlamp-server",
		"HEADLAMP_KUBECONFIG":  "/var/run/k8s-access-headlamp/kubeconfig",
		"HEADLAMP_STATIC_DIR":  "/headlamp/frontend",
		"HEADLAMP_PLUGINS_DIR": "/headlamp/plugins",
		"HEADLAMP_BASE_URL":    "/k8s-access/headlamp",
	}

	for _, name := range []string{
		"HEADLAMP_SERVER_BIN",
		"HEADLAMP_KUBECONFIG",
		"HEADLAMP_STATIC_DIR",
		"HEADLAMP_PLUGINS_DIR",
		"HEADLAMP_BASE_URL",
	} {
		t.Run(name, func(t *testing.T) {
			getenv := func(key string) string {
				if key == name {
					return ""
				}
				return all[key]
			}

			_, err := loadConfig(getenv)
			if err == nil {
				t.Fatalf("loadConfig succeeded without %s, want an error", name)
			}
			if !strings.Contains(err.Error(), name) {
				t.Fatalf("loadConfig error = %v, want it to name %s", err, name)
			}
		})
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	env := map[string]string{
		"HEADLAMP_SERVER_BIN":  "/headlamp/headlamp-server",
		"HEADLAMP_KUBECONFIG":  "/var/run/k8s-access-headlamp/kubeconfig",
		"HEADLAMP_STATIC_DIR":  "/headlamp/frontend",
		"HEADLAMP_PLUGINS_DIR": "/headlamp/plugins",
		"HEADLAMP_BASE_URL":    "/k8s-access/headlamp/",
	}

	cfg, err := loadConfig(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.listenHost != "127.0.0.1" || cfg.listenPort != "4466" {
		t.Fatalf("listen = %s:%s, want 127.0.0.1:4466", cfg.listenHost, cfg.listenPort)
	}
	if cfg.pollInterval != 2*time.Second {
		t.Fatalf("pollInterval = %v, want 2s", cfg.pollInterval)
	}
	if cfg.baseURL != "/k8s-access/headlamp" {
		t.Fatalf("baseURL = %q, want /k8s-access/headlamp with the trailing slash trimmed", cfg.baseURL)
	}
}

func TestLoadConfigRejectsBaseURLWithoutLeadingSlash(t *testing.T) {
	env := map[string]string{
		"HEADLAMP_SERVER_BIN":  "/headlamp/headlamp-server",
		"HEADLAMP_KUBECONFIG":  "/var/run/k8s-access-headlamp/kubeconfig",
		"HEADLAMP_STATIC_DIR":  "/headlamp/frontend",
		"HEADLAMP_PLUGINS_DIR": "/headlamp/plugins",
		"HEADLAMP_BASE_URL":    "k8s-access/headlamp",
	}

	_, err := loadConfig(func(key string) string { return env[key] })
	if err == nil {
		t.Fatal("loadConfig accepted a base URL without a leading slash")
	}
	if !strings.Contains(err.Error(), "HEADLAMP_BASE_URL") {
		t.Fatalf("loadConfig error = %v, want it to name HEADLAMP_BASE_URL", err)
	}
}

func TestIsHealthcheck(t *testing.T) {
	if !isHealthcheck([]string{"-healthcheck"}) {
		t.Fatal("isHealthcheck(-healthcheck) = false, want true")
	}
	if isHealthcheck(nil) || isHealthcheck([]string{"serve"}) {
		t.Fatal("isHealthcheck without -healthcheck = true, want false")
	}
}

func TestHealthcheckURLDefaultsToLoopback(t *testing.T) {
	got, err := healthcheckURL("", "")
	if err != nil {
		t.Fatalf("healthcheckURL: %v", err)
	}
	if got != "http://127.0.0.1:4466/healthz" {
		t.Fatalf("healthcheckURL(\"\", \"\") = %q, want http://127.0.0.1:4466/healthz", got)
	}
}

func TestHealthcheckURLUsesBasePath(t *testing.T) {
	got, err := healthcheckURL("127.0.0.1:4466", "/k8s-access/headlamp/")
	if err != nil {
		t.Fatalf("healthcheckURL: %v", err)
	}
	if got != "http://127.0.0.1:4466/k8s-access/headlamp/healthz" {
		t.Fatalf("healthcheckURL = %q, want the prefixed health URL", got)
	}

	if _, err := healthcheckURL("127.0.0.1:4466", "k8s-access/headlamp"); err == nil {
		t.Fatal("healthcheckURL accepted a base path without a leading slash")
	}
}

func TestHealthcheckPassesOnHTTP200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("path = %q, want /healthz", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	listen := strings.TrimPrefix(server.URL, "http://")
	err := runHealthcheck(func(key string) string {
		if key == "HEADLAMP_LISTEN" {
			return listen
		}
		return ""
	})
	if err != nil {
		t.Fatalf("runHealthcheck: %v", err)
	}
}

func TestHealthcheckUsesBasePathFromEnv(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/k8s-access/headlamp/healthz" {
			t.Errorf("path = %q, want /k8s-access/headlamp/healthz", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	listen := strings.TrimPrefix(server.URL, "http://")
	err := runHealthcheck(func(key string) string {
		switch key {
		case "HEADLAMP_LISTEN":
			return listen
		case "HEADLAMP_BASE_URL":
			return "/k8s-access/headlamp"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatalf("runHealthcheck: %v", err)
	}
}

func TestHealthcheckFailsOnNon200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	listen := strings.TrimPrefix(server.URL, "http://")
	err := runHealthcheck(func(key string) string {
		if key == "HEADLAMP_LISTEN" {
			return listen
		}
		return ""
	})
	if err == nil {
		t.Fatal("runHealthcheck succeeded on HTTP 503, want an error")
	}
}

func TestHealthcheckFailsWhenUnreachable(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	listen := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}

	err = runHealthcheck(func(key string) string {
		if key == "HEADLAMP_LISTEN" {
			return listen
		}
		return ""
	})
	if err == nil {
		t.Fatal("runHealthcheck succeeded with no listener, want an error")
	}
}

func TestConfigServerArgs(t *testing.T) {
	cfg := config{
		serverBin:  "/headlamp/headlamp-server",
		kubeconfig: "/config/kubeconfig",
		listenHost: "127.0.0.1",
		listenPort: "4466",
		staticDir:  "/headlamp/frontend",
		pluginsDir: "/headlamp/plugins",
		baseURL:    "/k8s-access/headlamp",
	}

	got := strings.Join(cfg.serverArgs(), " ")
	want := "-html-static-dir /headlamp/frontend -plugins-dir /headlamp/plugins -kubeconfig /config/kubeconfig -base-url /k8s-access/headlamp -listen-addr 127.0.0.1 -port 4466"
	if got != want {
		t.Fatalf("serverArgs() = %q, want %q", got, want)
	}
}
