package portal

import (
	"context"
	"errors"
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
	Configured      bool      `json:"configured"`
	UpdatedAt       time.Time `json:"updated_at"`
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
	writeJSON(w, http.StatusOK, assistantSettingsResponse{
		Provider:        settings.Provider,
		BaseURL:         settings.BaseURL,
		Model:           settings.Model,
		MaxOutputTokens: settings.MaxOutputTokens,
		TimeoutSeconds:  settings.TimeoutSeconds,
		Enabled:         settings.Enabled,
		HasAPIKey:       settings.APIKeyEnc != "",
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

func (s *Server) handleTestAssistantSettings(w http.ResponseWriter, r *http.Request) {
	if _, err := s.db.GetLLMSettings(r.Context()); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "assistant is not configured"})
		return
	}
	providerImpl, err := s.assistantProvider(r.Context())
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
