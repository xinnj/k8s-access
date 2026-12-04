package executor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeTool(t *testing.T) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "fake-kubectl")
	body := "#!/bin/sh\nprintf 'NAME READY\\n'\nprintf 'warn' >&2\nexit 3\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return script
}

func TestServerRunsArgvWithoutShell(t *testing.T) {
	script := writeFakeTool(t)
	server := NewServer(Config{KubectlPath: script, HelmPath: script, MaxOutputBytes: 1024})
	recorder := httptest.NewRecorder()
	body := `{"argv":["kubectl","get","pods"],"kubeconfig":"apiVersion: v1","timeout_seconds":60,"idle_timeout_seconds":300}`
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(body)))
	lines := strings.Split(strings.TrimSpace(recorder.Body.String()), "\n")
	if len(lines) < 3 {
		t.Fatalf("events = %v", lines)
	}
	// stdout and stderr are read by two goroutines, so their relative order is
	// not defined. Assert the set of events, not the order between the pipes.
	var streams []string
	for _, line := range lines[:len(lines)-1] {
		var event struct {
			Type string `json:"type"`
			Data string `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode %q: %v", line, err)
		}
		if event.Type == "stdout" && event.Data == "NAME READY\n" {
			streams = append(streams, "stdout")
		}
		if event.Type == "stderr" && event.Data == "warn" {
			streams = append(streams, "stderr")
		}
	}
	if len(streams) != 2 {
		t.Fatalf("want one stdout and one stderr event, got %v in %v", streams, lines)
	}
	if !strings.Contains(lines[len(lines)-1], `"type":"exit"`) || !strings.Contains(lines[len(lines)-1], `"exit_code":3`) {
		t.Fatalf("last event = %q, want exit 3; events = %v", lines[len(lines)-1], lines)
	}
}

func TestServerRejectsShellMetacharactersInArgv(t *testing.T) {
	server := NewServer(Config{KubectlPath: "kubectl", HelmPath: "helm", MaxOutputBytes: 1024})
	recorder := httptest.NewRecorder()
	body := `{"argv":["kubectl","get","pods;id"],"kubeconfig":"x","timeout_seconds":60,"idle_timeout_seconds":300}`
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(body)))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
}

func TestServerRejectsUnknownToolAndMethods(t *testing.T) {
	server := NewServer(Config{KubectlPath: "kubectl", HelmPath: "helm", MaxOutputBytes: 1024})
	for _, body := range []string{
		`{"argv":["bash","-c","id"],"kubeconfig":"x"}`,
		`{"argv":[],"kubeconfig":"x"}`,
	} {
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(body)))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body %s status = %d, want 400", body, recorder.Code)
		}
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/execute", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", recorder.Code)
	}
}

func TestServerRejectsMissingKubeconfig(t *testing.T) {
	// kubectl falls back to the in-cluster configuration when the kubeconfig file is
	// empty, which authenticates as the pod's (absent) service account and turns a missing
	// credential into an opaque "you must be logged in" 401. Refuse the request instead.
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-kubectl")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho SHOULD-NOT-RUN\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	server := NewServer(Config{KubectlPath: script, HelmPath: script, MaxOutputBytes: 1024})
	recorder := httptest.NewRecorder()
	payload := `{"argv":["kubectl","version"],"kubeconfig":"   ","timeout_seconds":60,"idle_timeout_seconds":300}`
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(payload)))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %q, want 400", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "SHOULD-NOT-RUN") {
		t.Fatal("the command ran without credentials")
	}
}

func TestServerPassesKubeconfigAndCleanEnvironment(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-kubectl")
	body := "#!/bin/sh\nprintf '%s' \"$(cat \"$KUBECONFIG\")\"\nprintf ' proxy=%s' \"$HTTPS_PROXY\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	t.Setenv("HTTPS_PROXY", "http://evil.example")
	server := NewServer(Config{KubectlPath: script, HelmPath: script, MaxOutputBytes: 1024})
	recorder := httptest.NewRecorder()
	payload := `{"argv":["kubectl","get","pods"],"kubeconfig":"apiVersion: v1\nkind: Config","timeout_seconds":60,"idle_timeout_seconds":300}`
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(payload)))
	output := recorder.Body.String()
	if !strings.Contains(output, "apiVersion: v1") {
		t.Fatalf("kubeconfig not passed: %s", output)
	}
	if strings.Contains(output, "evil.example") {
		t.Fatalf("proxy inherited: %s", output)
	}
}

func TestServerReportsIdleTimeoutReason(t *testing.T) {
	// A command that produces no output is stopped by the idle timer, and the client must
	// be told which limit stopped it. A SIGKILLed child also yields *exec.ExitError, so
	// the reason must be derived from the context, not from the error type alone.
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-kubectl")
	body := "#!/bin/sh\nsleep 30\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	server := NewServer(Config{KubectlPath: script, HelmPath: script, MaxOutputBytes: 1024})
	recorder := httptest.NewRecorder()
	payload := `{"argv":["kubectl","get","pods"],"kubeconfig":"x","timeout_seconds":60,"idle_timeout_seconds":1}`
	start := time.Now()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(payload)))
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("idle stop took %v", elapsed)
	}
	lines := strings.Split(strings.TrimSpace(recorder.Body.String()), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, `"reason":"idle"`) {
		t.Fatalf("last event = %q, want reason idle", last)
	}
}

func TestServerReportsWallTimeoutReason(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-kubectl")
	body := "#!/bin/sh\nwhile true; do printf 'tick\\n'; sleep 0.2; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	server := NewServer(Config{KubectlPath: script, HelmPath: script, MaxOutputBytes: 4096})
	recorder := httptest.NewRecorder()
	payload := `{"argv":["kubectl","get","pods"],"kubeconfig":"x","timeout_seconds":1,"idle_timeout_seconds":300}`
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(payload)))
	lines := strings.Split(strings.TrimSpace(recorder.Body.String()), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, `"reason":"timeout"`) {
		t.Fatalf("last event = %q, want reason timeout", last)
	}
}

func TestServerIdleTimerIgnoresDroppedOutput(t *testing.T) {
	// Output beyond the byte cap is never sent to the client, so it must not keep the
	// idle timer alive: a process that only produces dropped bytes is idle.
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-kubectl")
	body := "#!/bin/sh\nhead -c 4096 /dev/zero | tr '\\000' 'x'\nwhile true; do printf 'xxxxxxxxxxxxxxxx'; sleep 0.2; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	server := NewServer(Config{KubectlPath: script, HelmPath: script, MaxOutputBytes: 1024})
	recorder := httptest.NewRecorder()
	payload := `{"argv":["kubectl","get","pods"],"kubeconfig":"x","timeout_seconds":30,"idle_timeout_seconds":1}`
	start := time.Now()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/execute", strings.NewReader(payload)))
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("dropped output kept the command alive for %v", elapsed)
	}
	lines := strings.Split(strings.TrimSpace(recorder.Body.String()), "\n")
	if !strings.Contains(lines[len(lines)-1], `"reason":"idle"`) {
		t.Fatalf("last event = %q, want reason idle", lines[len(lines)-1])
	}
}

func decodeFirstEvent(t *testing.T, body string) map[string]any {
	t.Helper()
	var event map[string]any
	if err := json.Unmarshal([]byte(strings.Split(body, "\n")[0]), &event); err != nil {
		t.Fatalf("decode event %q: %v", body, err)
	}
	return event
}
