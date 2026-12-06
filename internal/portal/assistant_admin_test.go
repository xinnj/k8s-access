package portal

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestAssistantSettingsAPI(t *testing.T) {
	ts := newAPITestServer(t, func(cfg *Config) {
		cfg.AssistantGatewayURL = "http://gateway.test/k8s-access/c"
		cfg.AssistantExecutorSocket = "/tmp/exec.sock"
	})
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()

	get := ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/settings", nil, "")
	var before struct {
		Configured bool `json:"configured"`
		HasAPIKey  bool `json:"has_api_key"`
	}
	decodeJSON(t, get, &before)
	if before.Configured || before.HasAPIKey {
		t.Fatalf("settings before configure = %+v", before)
	}

	const fullKey = "sk-ant-api03-abcdefghijklmnop-9876"
	put := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/settings", map[string]any{
		"provider": "anthropic", "base_url": "https://api.anthropic.com",
		"model": "claude-opus-5-5", "api_key": fullKey,
		"max_output_tokens": 8192, "timeout_seconds": 90, "enabled": true,
	}, login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		body := readBody(t, put)
		t.Fatalf("put status = %d, body = %s", put.StatusCode, body)
	}
	_ = readBody(t, put)

	get = ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/settings", nil, "")
	raw := readBody(t, get)
	if containsAny(raw, fullKey, "api_key_enc") {
		t.Fatalf("settings leaked key material: %s", raw)
	}
	if !containsAny(raw, `"has_api_key":true`) {
		t.Fatalf("has_api_key missing: %s", raw)
	}
	// The masked hint identifies the key; the full value never leaves the server.
	if !containsAny(raw, `"api_key_hint":"sk-ant***9876"`) {
		t.Fatalf("api_key_hint missing: %s", raw)
	}
	stored, err := ts.db.GetLLMSettings(ctx)
	if err != nil {
		t.Fatalf("GetLLMSettings: %v", err)
	}
	previous := stored.APIKeyEnc

	// An update without api_key keeps the stored key.
	put = ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/settings", map[string]any{
		"provider": "openai", "base_url": "https://api.openai.com",
		"model": "gpt-4o", "max_output_tokens": 4096, "timeout_seconds": 60, "enabled": true,
	}, login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put without key status = %d", put.StatusCode)
	}
	_ = readBody(t, put)
	updated, _ := ts.db.GetLLMSettings(ctx)
	if updated.APIKeyEnc != previous || updated.Provider != "openai" {
		t.Fatalf("key changed: %s -> %s", previous[:8], updated.APIKeyEnc[:8])
	}

	bad := ts.doJSON(t, http.MethodPut, "/api/v1/admin/assistant/settings", map[string]any{
		"provider": "grok", "base_url": "https://x", "model": "m",
	}, login.CSRFToken)
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid provider status = %d, want 400", bad.StatusCode)
	}
	_ = readBody(t, bad)
}

func TestAPIKeyHint(t *testing.T) {
	cases := []struct {
		key  string
		want string
	}{
		{"sk-ant-api03-abcdefghijklmnop-9876", "sk-ant***9876"},
		{"  sk-ant-api03-abcdefghijklmnop-9876  ", "sk-ant***9876"},
		{"sk-ant-secret", "***cret"},
		{"12345678", "***5678"},
		{"1234567", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := apiKeyHint(tc.key); got != tc.want {
			t.Errorf("apiKeyHint(%q) = %q, want %q", tc.key, got, tc.want)
		}
	}
}

func TestAssistantSettingsRequireAdmin(t *testing.T) {
	ts := newAPITestServer(t, nil)
	resp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/assistant/settings", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous settings status = %d, want 401", resp.StatusCode)
	}
	_ = readBody(t, resp)
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}
