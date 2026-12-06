package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

type assistantSettingsResponse struct {
	Provider        string    `json:"provider"`
	BaseURL         string    `json:"base_url"`
	Model           string    `json:"model"`
	MaxOutputTokens int       `json:"max_output_tokens"`
	TimeoutSeconds  int       `json:"timeout_seconds"`
	Enabled         bool      `json:"enabled"`
	HasAPIKey       bool      `json:"has_api_key"`
	// APIKeyHint masks the stored key so an administrator can tell which key is in use
	// without the API returning the key itself.
	APIKeyHint string    `json:"api_key_hint,omitempty"`
	Configured bool      `json:"configured"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// apiKeyHint masks a stored key. A long key keeps its provider prefix and its last four
// characters; a shorter key shows only the suffix; a very short key shows nothing.
func apiKeyHint(key string) string {
	key = strings.TrimSpace(key)
	switch {
	case len(key) >= 20:
		return key[:6] + "***" + key[len(key)-4:]
	case len(key) >= 8:
		return "***" + key[len(key)-4:]
	default:
		return ""
	}
}

func (s *Server) handleGetAssistantSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.db.GetLLMSettings(r.Context())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusOK, assistantSettingsResponse{})
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load assistant settings")
		return
	}
	hint := ""
	if settings.APIKeyEnc != "" {
		if key, err := s.decryptAPIKey(settings.APIKeyEnc); err == nil {
			hint = apiKeyHint(key)
		}
	}
	writeJSON(w, http.StatusOK, assistantSettingsResponse{
		Provider:        settings.Provider,
		BaseURL:         settings.BaseURL,
		Model:           settings.Model,
		MaxOutputTokens: settings.MaxOutputTokens,
		TimeoutSeconds:  settings.TimeoutSeconds,
		Enabled:         settings.Enabled,
		HasAPIKey:       settings.APIKeyEnc != "",
		APIKeyHint:      hint,
		Configured:      true,
		UpdatedAt:       settings.UpdatedAt,
	})
}

type assistantSettingsRequest struct {
	Provider        string `json:"provider"`
	BaseURL         string `json:"base_url"`
	Model           string `json:"model"`
	APIKey          string `json:"api_key"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
	Enabled         bool   `json:"enabled"`
}

func validateAssistantSettings(request assistantSettingsRequest) error {
	if request.Provider != "anthropic" && request.Provider != "openai" {
		return errors.New("provider must be anthropic or openai")
	}
	parsed, err := url.Parse(strings.TrimSpace(request.BaseURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return errors.New("base_url must be an http(s) URL")
	}
	if parsed.Scheme == "http" && !isLoopback(parsed.Hostname()) {
		return errors.New("base_url must use https unless it is loopback")
	}
	if strings.TrimSpace(request.Model) == "" {
		return errors.New("model is required")
	}
	if request.MaxOutputTokens <= 0 || request.TimeoutSeconds <= 0 {
		return errors.New("max_output_tokens and timeout_seconds must be positive")
	}
	return nil
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func (s *Server) handlePutAssistantSettings(w http.ResponseWriter, r *http.Request) {
	var request assistantSettingsRequest
	if !readJSON(w, r, &request) {
		return
	}
	if err := validateAssistantSettings(request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.cipher == nil {
		writeError(w, http.StatusServiceUnavailable, "encryption is not configured")
		return
	}
	existing, err := s.db.GetLLMSettings(r.Context())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "could not load assistant settings")
		return
	}
	encrypted := ""
	if existing != nil {
		encrypted = existing.APIKeyEnc
	}
	if strings.TrimSpace(request.APIKey) != "" {
		encrypted, err = s.cipher.Encrypt([]byte(strings.TrimSpace(request.APIKey)))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not encrypt the api key")
			return
		}
	}
	if encrypted == "" {
		writeError(w, http.StatusBadRequest, "api_key is required on first save")
		return
	}
	settings := store.LLMSettings{
		Provider:        request.Provider,
		BaseURL:         strings.TrimRight(strings.TrimSpace(request.BaseURL), "/"),
		Model:           strings.TrimSpace(request.Model),
		APIKeyEnc:       encrypted,
		MaxOutputTokens: request.MaxOutputTokens,
		TimeoutSeconds:  request.TimeoutSeconds,
		Enabled:         request.Enabled,
	}
	if err := s.db.SaveLLMSettings(r.Context(), settings); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save assistant settings")
		return
	}
	s.audit(r.Context(), "assistant.settings.update", "assistant_settings", "", map[string]any{
		"provider": settings.Provider, "model": settings.Model, "enabled": settings.Enabled,
	})
	s.handleGetAssistantSettings(w, r)
}

// handleTestAssistantSettings checks one provider configuration with a minimal request.
// The body is optional: when present it is the form's current values, saved or not, so an
// administrator can test before the first save and can test an edit without saving it.
// A body-less POST tests the stored settings. The AI on/off switch is ignored: it gates
// chat, and an administrator configures and tests before enabling.
func (s *Server) handleTestAssistantSettings(w http.ResponseWriter, r *http.Request) {
	settings, apiKey, errText := s.testableSettings(w, r)
	if errText != "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": errText})
		return
	}
	providerImpl, err := s.providerFromSettings(settings, apiKey)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "could not build the provider"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := providerImpl.Ping(ctx); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// testableSettings resolves the configuration to test: the request body when one was sent,
// otherwise the stored row. An empty api_key in the body means "keep the stored key", the
// same rule the save endpoint uses. The returned error text is meant for the administrator.
func (s *Server) testableSettings(w http.ResponseWriter, r *http.Request) (store.LLMSettings, string, string) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		return store.LLMSettings{}, "", "could not read the request"
	}
	if len(bytes.TrimSpace(body)) == 0 {
		stored, err := s.db.GetLLMSettings(r.Context())
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return store.LLMSettings{}, "", "assistant is not configured"
			}
			return store.LLMSettings{}, "", "could not load assistant settings"
		}
		apiKey, err := s.decryptAPIKey(stored.APIKeyEnc)
		if err != nil {
			return store.LLMSettings{}, "", "could not decrypt the stored api key"
		}
		return *stored, apiKey, ""
	}

	var request assistantSettingsRequest
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return store.LLMSettings{}, "", "invalid request body"
	}
	// The form always sends these; supply defaults so a script can test with only the
	// fields that affect connectivity.
	if request.MaxOutputTokens <= 0 {
		request.MaxOutputTokens = 4096
	}
	if request.TimeoutSeconds <= 0 {
		request.TimeoutSeconds = 120
	}
	if err := validateAssistantSettings(request); err != nil {
		return store.LLMSettings{}, "", err.Error()
	}
	apiKey := strings.TrimSpace(request.APIKey)
	if apiKey == "" {
		// The key is write-only; a blank field keeps whatever is stored.
		existing, err := s.db.GetLLMSettings(r.Context())
		if err == nil {
			apiKey, err = s.decryptAPIKey(existing.APIKeyEnc)
			if err != nil {
				return store.LLMSettings{}, "", "could not decrypt the stored api key"
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return store.LLMSettings{}, "", "could not load assistant settings"
		}
	}
	if apiKey == "" {
		return store.LLMSettings{}, "", "api_key is required to test the connection"
	}
	return store.LLMSettings{
		Provider:        request.Provider,
		BaseURL:         strings.TrimRight(strings.TrimSpace(request.BaseURL), "/"),
		Model:           strings.TrimSpace(request.Model),
		MaxOutputTokens: request.MaxOutputTokens,
		TimeoutSeconds:  request.TimeoutSeconds,
		Enabled:         true,
	}, apiKey, ""
}
