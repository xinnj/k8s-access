package portal

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeLLM is a stand-in provider API. The portal's real adapter talks to it, so a test can
// assert exactly which base URL, key and model "Test connection" used — the stored row or
// the unsaved form values.
type fakeLLM struct {
	mu       sync.Mutex
	requests []fakeLLMRequest
	status   int
	body     string
}

type fakeLLMRequest struct {
	Path       string
	APIKey     string
	AuthHeader string
	Body       string
}

func newFakeLLM(t *testing.T) (*fakeLLM, *httptest.Server) {
	t.Helper()
	fake := &fakeLLM{status: http.StatusOK, body: `{"content":[]}`}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _ := io.ReadAll(r.Body)
		fake.mu.Lock()
		fake.requests = append(fake.requests, fakeLLMRequest{
			Path:       r.URL.Path,
			APIKey:     r.Header.Get("x-api-key"),
			AuthHeader: r.Header.Get("authorization"),
			Body:       string(payload),
		})
		status, body := fake.status, fake.body
		fake.mu.Unlock()
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return fake, server
}

func (f *fakeLLM) last(t *testing.T) fakeLLMRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		t.Fatal("the provider API was never called")
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakeLLM) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func newTestConnectionServer(t *testing.T) (*apiTestServer, loginResponse) {
	t.Helper()
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	login := loginAdmin(t, ts.testServer)
	return ts, login
}

func testConnectionBody(baseURL, model, key string) map[string]any {
	return map[string]any{
		"provider": "anthropic", "base_url": baseURL, "model": model,
		"api_key": key, "max_output_tokens": 4096, "timeout_seconds": 10,
	}
}

func decodeTestResult(t *testing.T, resp *http.Response) (bool, string) {
	t.Helper()
	var result struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	decodeJSON(t, resp, &result)
	return result.OK, result.Error
}

// TestTestConnectionUsesUnsavedSettings is the regression test for the reported bug: before
// a save the endpoint refused ("assistant is not configured"), and after an edit it tested
// the old stored row instead of the values on the form.
func TestTestConnectionUsesUnsavedSettings(t *testing.T) {
	ts, login := newTestConnectionServer(t)
	fake, fakeServer := newFakeLLM(t)

	// Nothing is stored yet. The body alone must be enough to test.
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody(fakeServer.URL, "claude-opus-5-5", "sk-ant-unsaved"), login.CSRFToken)
	ok, text := decodeTestResult(t, resp)
	if !ok {
		t.Fatalf("test before first save = ok:false (%s), want ok:true", text)
	}
	request := fake.last(t)
	if request.Path != "/v1/messages" {
		t.Fatalf("provider path = %q, want /v1/messages", request.Path)
	}
	if request.APIKey != "sk-ant-unsaved" {
		t.Fatalf("provider key = %q, want the unsaved key", request.APIKey)
	}
	if !strings.Contains(request.Body, "claude-opus-5-5") {
		t.Fatalf("provider body = %s, want the unsaved model", request.Body)
	}
	if _, err := ts.db.GetLLMSettings(t.Context()); err == nil {
		t.Fatal("test connection stored settings; it must not save")
	}

	// Save a different configuration, then test an edit that was not saved. The unsaved
	// values must be the ones tested, not the stored row.
	save := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/settings", map[string]any{
		"provider": "openai", "base_url": "http://127.0.0.1:1", "model": "gpt-4o",
		"api_key": "sk-stored", "max_output_tokens": 4096, "timeout_seconds": 10, "enabled": true,
	}, login.CSRFToken)
	if save.StatusCode != http.StatusOK {
		t.Fatalf("save status = %d", save.StatusCode)
	}
	_ = readBody(t, save)
	fake.mu.Lock()
	fake.requests = nil
	fake.mu.Unlock()

	resp = ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody(fakeServer.URL, "claude-opus-5-5", "sk-ant-unsaved"), login.CSRFToken)
	ok, text = decodeTestResult(t, resp)
	if !ok {
		t.Fatalf("test after edit = ok:false (%s), want ok:true", text)
	}
	if fake.count() != 1 {
		t.Fatalf("provider calls = %d, want 1: the stored base URL must not be used", fake.count())
	}
}

// TestTestConnectionFallsBackToStoredKey pins the write-only key rule: a blank key tests the
// stored key, and with no stored key there is nothing to send.
func TestTestConnectionFallsBackToStoredKey(t *testing.T) {
	ts, login := newTestConnectionServer(t)
	fake, fakeServer := newFakeLLM(t)

	// No stored key and a blank body key: reported in place, not a crash. The message must
	// name the missing key, or this passes for the wrong reason (an unconfigured portal
	// also answers ok:false).
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody(fakeServer.URL, "m", ""), login.CSRFToken)
	ok, text := decodeTestResult(t, resp)
	if ok || !strings.Contains(text, "key") {
		t.Fatalf("test with no key = ok:%v error:%q, want ok:false naming the missing key", ok, text)
	}

	save := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/settings", map[string]any{
		"provider": "anthropic", "base_url": fakeServer.URL, "model": "m",
		"api_key": "sk-stored", "max_output_tokens": 4096, "timeout_seconds": 10, "enabled": true,
	}, login.CSRFToken)
	_ = readBody(t, save)

	resp = ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody(fakeServer.URL, "m-unsaved", ""), login.CSRFToken)
	ok, text = decodeTestResult(t, resp)
	if !ok {
		t.Fatalf("test with a stored key = ok:false (%s), want ok:true", text)
	}
	if fake.last(t).APIKey != "sk-stored" {
		t.Fatalf("provider key = %q, want the stored key", fake.last(t).APIKey)
	}
}

// TestTestConnectionTestsADisabledProvider: the on/off switch gates chat, not connectivity.
// An admin configures first and enables second, so a test while off must still run.
func TestTestConnectionTestsADisabledProvider(t *testing.T) {
	ts, login := newTestConnectionServer(t)
	_, fakeServer := newFakeLLM(t)

	save := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/settings", map[string]any{
		"provider": "anthropic", "base_url": fakeServer.URL, "model": "m",
		"api_key": "sk-1", "max_output_tokens": 4096, "timeout_seconds": 10, "enabled": false,
	}, login.CSRFToken)
	_ = readBody(t, save)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody(fakeServer.URL, "m", ""), login.CSRFToken)
	ok, text := decodeTestResult(t, resp)
	if !ok {
		t.Fatalf("test while AI is disabled = ok:false (%s), want ok:true", text)
	}
}

// TestTestConnectionReportsProviderFailure keeps a real provider rejection readable.
func TestTestConnectionReportsProviderFailure(t *testing.T) {
	ts, login := newTestConnectionServer(t)
	fake, fakeServer := newFakeLLM(t)
	fake.status = http.StatusUnauthorized
	fake.body = `{"error":{"message":"invalid x-api-key"}}`

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody(fakeServer.URL, "m", "sk-bad"), login.CSRFToken)
	ok, text := decodeTestResult(t, resp)
	if ok || !strings.Contains(text, "401") {
		t.Fatalf("provider 401 = ok:%v error:%q, want ok:false naming the status", ok, text)
	}
}

// TestTestConnectionRejectsInvalidSettings uses the same checks as save, so a test cannot
// pass for a configuration the PUT would refuse.
func TestTestConnectionRejectsInvalidSettings(t *testing.T) {
	ts, login := newTestConnectionServer(t)
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody("http://example.com", "m", "sk-1"), login.CSRFToken)
	ok, text := decodeTestResult(t, resp)
	// Name the reason: "assistant is not configured" would satisfy a bare ok:false while
	// the validation never ran.
	if ok || !strings.Contains(text, "https") {
		t.Fatalf("insecure base url = ok:%v error:%q, want the https validation error", ok, text)
	}
}

// TestTestConnectionWithoutBodyUsesStoredSettings keeps the old behavior for scripts: a
// body-less POST tests what is saved, and says so when nothing is.
func TestTestConnectionWithoutBodyUsesStoredSettings(t *testing.T) {
	ts, login := newTestConnectionServer(t)
	_, fakeServer := newFakeLLM(t)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test", nil, login.CSRFToken)
	ok, text := decodeTestResult(t, resp)
	if ok || text == "" {
		t.Fatalf("body-less test with nothing stored = ok:%v error:%q, want ok:false", ok, text)
	}

	save := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/settings", map[string]any{
		"provider": "anthropic", "base_url": fakeServer.URL, "model": "m",
		"api_key": "sk-1", "max_output_tokens": 4096, "timeout_seconds": 10, "enabled": true,
	}, login.CSRFToken)
	_ = readBody(t, save)

	resp = ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test", nil, login.CSRFToken)
	ok, text = decodeTestResult(t, resp)
	if !ok {
		t.Fatalf("body-less test = ok:false (%s), want ok:true", text)
	}
}

// TestTestConnectionRequiresAdmin keeps the endpoint behind the admin gate.
func TestTestConnectionRequiresAdmin(t *testing.T) {
	ts := newAPITestServer(t, nil)
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody("https://api.anthropic.com", "m", "k"), "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous test connection status = %d, want 401", resp.StatusCode)
	}
	_ = readBody(t, resp)
}

// TestTestConnectionDoesNotLeakTheKey ensures the response never echoes key material.
func TestTestConnectionDoesNotLeakTheKey(t *testing.T) {
	ts, login := newTestConnectionServer(t)
	_, fakeServer := newFakeLLM(t)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/assistant/test",
		testConnectionBody(fakeServer.URL, "m", "sk-ant-very-secret"), login.CSRFToken)
	raw := readBody(t, resp)
	if strings.Contains(raw, "sk-ant-very-secret") {
		t.Fatalf("response leaked the api key: %s", raw)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
}
