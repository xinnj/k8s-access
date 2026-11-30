package portal

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/store"
)

type kubeconfigResult struct {
	Kubeconfig kubeconfigMetadata `json:"kubeconfig"`
	YAML       string             `json:"yaml"`
	Token      string             `json:"token"`
}

func (s *Server) handleCreateKubeconfig(w http.ResponseWriter, r *http.Request) {
	if s.cipher == nil || s.cfg.PublicURL == "" {
		writeError(w, http.StatusServiceUnavailable, "kubeconfig creation is not configured")
		return
	}
	var request struct {
		ClusterID string     `json:"cluster_id"`
		Label     string     `json:"label"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	clusterID, err := uuid.Parse(strings.TrimSpace(request.ClusterID))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cluster_id")
		return
	}
	if request.ExpiresAt != nil && !request.ExpiresAt.After(s.now()) {
		writeError(w, http.StatusBadRequest, "expires_at must be in the future")
		return
	}
	cluster, err := s.db.GetCluster(r.Context(), clusterID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return
	}
	user := userFrom(r.Context())
	hasAccess, err := s.db.UserHasClusterAccess(r.Context(), user.ID, cluster.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check cluster access")
		return
	}
	if !hasAccess {
		writeError(w, http.StatusForbidden, "no access to this cluster")
		return
	}
	if cluster.Disabled || cluster.ValidationState != store.ValidationReady {
		writeError(w, http.StatusServiceUnavailable, "cluster is not ready")
		return
	}

	plaintext, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create kubeconfig")
		return
	}
	encrypted, err := s.cipher.Encrypt([]byte(plaintext))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create kubeconfig")
		return
	}
	config, err := s.db.CreateKubeconfig(r.Context(), store.CreateKubeconfigParams{
		UserID:    user.ID,
		ClusterID: cluster.ID,
		TokenHash: auth.HashToken(plaintext),
		TokenEnc:  encrypted,
		Label:     strings.TrimSpace(request.Label),
		ExpiresAt: request.ExpiresAt,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create kubeconfig")
		return
	}
	config.ClusterName = cluster.Name
	config.AccessMode = cluster.AccessMode
	config.ValidationState = cluster.ValidationState
	config.ClusterDisabled = cluster.Disabled

	yaml, err := s.buildKubeconfig(cluster, user, plaintext)
	if err != nil {
		_ = s.db.DeleteKubeconfigForUser(r.Context(), config.ID, user.ID)
		writeError(w, http.StatusInternalServerError, "could not build kubeconfig")
		return
	}
	s.audit(r.Context(), "kubeconfig.create", "kubeconfig", config.ID.String(), map[string]any{
		"cluster": cluster.Name, "label": config.Label,
	})
	writeJSON(w, http.StatusCreated, kubeconfigResult{
		Kubeconfig: kubeconfigToMetadata(config, s.now()),
		YAML:       string(yaml),
		Token:      plaintext,
	})
}

func (s *Server) handleDownloadKubeconfig(w http.ResponseWriter, r *http.Request) {
	if s.cipher == nil || s.cfg.PublicURL == "" {
		writeError(w, http.StatusServiceUnavailable, "kubeconfig download is not configured")
		return
	}
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	config, err := s.db.GetKubeconfigForUser(r.Context(), id, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "kubeconfig not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load kubeconfig")
		return
	}
	if config.ExpiresAt != nil && !config.ExpiresAt.After(s.now()) {
		writeError(w, http.StatusConflict, "kubeconfig has expired")
		return
	}
	hasAccess, err := s.db.UserHasClusterAccess(r.Context(), user.ID, config.ClusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check cluster access")
		return
	}
	if !hasAccess {
		writeError(w, http.StatusForbidden, "no access to this cluster")
		return
	}
	plaintext, err := s.cipher.Decrypt(config.TokenEnc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not decrypt kubeconfig")
		return
	}
	cluster, err := s.db.GetCluster(r.Context(), config.ClusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return
	}
	yaml, err := s.buildKubeconfig(cluster, user, string(plaintext))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not build kubeconfig")
		return
	}
	s.audit(r.Context(), "kubeconfig.download", "kubeconfig", config.ID.String(), map[string]any{
		"cluster": config.ClusterName, "label": config.Label,
	})
	writeJSON(w, http.StatusOK, kubeconfigResult{
		Kubeconfig: kubeconfigToMetadata(config, s.now()),
		YAML:       string(yaml),
		Token:      string(plaintext),
	})
}

func (s *Server) handleDeleteKubeconfig(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	config, err := s.db.GetKubeconfigForUser(r.Context(), id, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "kubeconfig not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load kubeconfig")
		return
	}
	if err := s.db.DeleteKubeconfigForUser(r.Context(), id, user.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "kubeconfig not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not delete kubeconfig")
		return
	}
	s.audit(r.Context(), "kubeconfig.delete", "kubeconfig", id.String(), map[string]any{
		"cluster": config.ClusterName, "label": config.Label,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) buildKubeconfig(cluster *store.Cluster, user *store.User, token string) ([]byte, error) {
	serverURL := strings.TrimRight(s.cfg.PublicURL, "/") + s.cfg.BasePath + "/c/" + cluster.Name
	return BuildKubeconfig(cluster.Name, serverURL, user.Email, token, s.cfg.KubeconfigCA)
}
