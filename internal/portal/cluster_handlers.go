package portal

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/store"
)

const maxClusterDescriptionRunes = 200

type clusterResponse struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	Description       string     `json:"description"`
	AccessMode        string     `json:"access_mode"`
	Disabled          bool       `json:"disabled"`
	ValidationState   string     `json:"validation_state"`
	RBACState         string     `json:"rbac_state"`
	RBACMessage       string     `json:"rbac_message"`
	RBACSyncedAt      *time.Time `json:"rbac_synced_at,omitempty"`
	TunnelHost        *string    `json:"tunnel_host,omitempty"`
	TunnelUser        *string    `json:"tunnel_user,omitempty"`
	HasTunnelPrefix   bool       `json:"has_tunnel_prefix"`
	HasTunnelPassword bool       `json:"has_tunnel_password"`
	HasTunnelCA       bool       `json:"has_tunnel_ca"`
	DirectURL         *string    `json:"direct_url,omitempty"`
	TLSServerName     *string    `json:"tls_server_name,omitempty"`
	HasDirectCA       bool       `json:"has_direct_ca"`
}

type clustersResponse struct {
	Clusters []clusterResponse `json:"clusters"`
}

type clusterRequest struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	AccessMode     string `json:"access_mode"`
	TunnelHost     string `json:"tunnel_host"`
	TunnelPrefix   string `json:"tunnel_prefix"`
	TunnelUser     string `json:"tunnel_user"`
	TunnelPassword string `json:"tunnel_password"`
	TunnelCAPEM    string `json:"tunnel_ca_pem"`
	DirectURL      string `json:"direct_url"`
	DirectCAPEM    string `json:"direct_ca_pem"`
	TLSServerName  string `json:"tls_server_name"`
}

func clusterToResponse(cluster *store.Cluster) clusterResponse {
	return clusterResponse{
		ID:                cluster.ID.String(),
		Name:              cluster.Name,
		Description:       cluster.Description,
		AccessMode:        string(cluster.AccessMode),
		Disabled:          cluster.Disabled,
		ValidationState:   string(cluster.ValidationState),
		RBACState:         string(cluster.RBACState),
		RBACMessage:       cluster.RBACMessage,
		RBACSyncedAt:      cluster.RBACSyncedAt,
		TunnelHost:        cluster.TunnelHost,
		TunnelUser:        cluster.TunnelUser,
		HasTunnelPrefix:   cluster.TunnelPrefixEnc != nil && *cluster.TunnelPrefixEnc != "",
		HasTunnelPassword: cluster.TunnelPasswordEnc != nil && *cluster.TunnelPasswordEnc != "",
		HasTunnelCA:       cluster.TunnelCAEnc != nil && *cluster.TunnelCAEnc != "",
		DirectURL:         cluster.DirectURL,
		TLSServerName:     cluster.TLSServerName,
		HasDirectCA:       cluster.DirectCAEnc != nil && *cluster.DirectCAEnc != "",
	}
}

func (s *Server) handleListClusters(w http.ResponseWriter, r *http.Request) {
	clusters, err := s.db.ListClusters(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list clusters")
		return
	}
	result := make([]clusterResponse, 0, len(clusters))
	for i := range clusters {
		result = append(result, clusterToResponse(&clusters[i]))
	}
	writeJSON(w, http.StatusOK, clustersResponse{Clusters: result})
}

func (s *Server) handleCreateCluster(w http.ResponseWriter, r *http.Request) {
	if s.cipher == nil {
		writeError(w, http.StatusServiceUnavailable, "encryption key is not configured")
		return
	}
	var request clusterRequest
	if !readJSON(w, r, &request) {
		return
	}
	if err := bootstrap.ValidateClusterName(strings.ToLower(strings.TrimSpace(request.Name))); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.ToLower(strings.TrimSpace(request.Name)) == store.LocalClusterName {
		writeError(w, http.StatusBadRequest, "the name local is reserved for the cluster where the platform is installed")
		return
	}

	params, err := s.clusterParams(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cluster, err := s.db.CreateCluster(r.Context(), params)
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "a cluster with that name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not create cluster")
		return
	}
	s.audit(r.Context(), "cluster.create", "cluster", cluster.ID.String(), map[string]any{
		"name": cluster.Name, "access_mode": string(cluster.AccessMode),
	})
	writeJSON(w, http.StatusCreated, clusterToResponse(cluster))
}

func (s *Server) clusterParams(request clusterRequest) (store.CreateClusterParams, error) {
	params := store.CreateClusterParams{Name: request.Name}
	description, err := normalizeClusterDescription(request.Description)
	if err != nil {
		return params, err
	}
	params.Description = description
	switch store.AccessMode(strings.ToLower(strings.TrimSpace(request.AccessMode))) {
	case store.AccessModeTunnel:
		params.AccessMode = store.AccessModeTunnel
		if strings.TrimSpace(request.TunnelHost) == "" || strings.TrimSpace(request.TunnelPrefix) == "" ||
			strings.TrimSpace(request.TunnelUser) == "" || request.TunnelPassword == "" {
			return params, errors.New("tunnel host, prefix, user and password are required")
		}
		prefix, err := s.cipher.Encrypt([]byte(request.TunnelPrefix))
		if err != nil {
			return params, err
		}
		password, err := s.cipher.Encrypt([]byte(request.TunnelPassword))
		if err != nil {
			return params, err
		}
		params.TunnelHost = strPtr(strings.TrimSpace(request.TunnelHost))
		params.TunnelPrefixEnc = &prefix
		params.TunnelUser = strPtr(strings.TrimSpace(request.TunnelUser))
		params.TunnelPasswordEnc = &password
		if request.TunnelCAPEM != "" {
			ca, err := s.cipher.Encrypt([]byte(request.TunnelCAPEM))
			if err != nil {
				return params, err
			}
			params.TunnelCAEnc = &ca
		}
	case store.AccessModeDirect:
		params.AccessMode = store.AccessModeDirect
		directURL, err := bootstrap.NormalizeServerURL(request.DirectURL)
		if err != nil {
			return params, err
		}
		params.DirectURL = strPtr(directURL)
		tlsServerName, err := bootstrap.NormalizeTLSServerName(request.TLSServerName)
		if err != nil {
			return params, err
		}
		if tlsServerName != "" {
			params.TLSServerName = strPtr(tlsServerName)
		}
		// Deprecated: accepted for compatibility; a successful bootstrap
		// replaces this CA with the validated result CA.
		if request.DirectCAPEM != "" {
			ca, err := s.cipher.Encrypt([]byte(request.DirectCAPEM))
			if err != nil {
				return params, err
			}
			params.DirectCAEnc = &ca
		}
	default:
		return params, errors.New("access_mode must be tunnel or direct")
	}
	return params, nil
}

func (s *Server) handleGetCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	cluster, err := s.db.GetCluster(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return
	}
	writeJSON(w, http.StatusOK, clusterToResponse(cluster))
}

func (s *Server) handleUpdateClusterDescription(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		Description string `json:"description"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	description, err := normalizeClusterDescription(request.Description)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.UpdateClusterDescription(r.Context(), id, description); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not update cluster description")
		return
	}
	s.audit(r.Context(), "cluster.description_update", "cluster", id.String(), map[string]any{
		"description": description,
	})
	w.WriteHeader(http.StatusNoContent)
}

// normalizeClusterDescription trims the description and enforces the rune
// limit, so CJK text counts by character rather than by byte.
func normalizeClusterDescription(description string) (string, error) {
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > maxClusterDescriptionRunes {
		return "", fmt.Errorf("description must be at most %d characters", maxClusterDescriptionRunes)
	}
	return description, nil
}

func (s *Server) handleDeleteCluster(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	cluster, err := s.db.GetCluster(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return
	}
	if cluster.AccessMode == store.AccessModeLocal {
		writeError(w, http.StatusBadRequest, "the local cluster is managed by the platform chart and cannot be deleted")
		return
	}
	if cluster.ValidationState == store.ValidationReady {
		if s.cleaner == nil {
			writeError(w, http.StatusServiceUnavailable, "cluster cleanup is not configured")
			return
		}
		if err := s.cleaner.CleanupCluster(r.Context(), id); err != nil {
			writeError(w, http.StatusBadGateway, "could not remove managed backend RBAC")
			return
		}
	}
	if err := s.db.DeleteCluster(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "could not delete cluster")
		return
	}
	s.audit(r.Context(), "cluster.delete", "cluster", id.String(), map[string]any{"name": cluster.Name})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDisableCluster(w http.ResponseWriter, r *http.Request) {
	s.setClusterDisabled(w, r, true)
}

func (s *Server) handleEnableCluster(w http.ResponseWriter, r *http.Request) {
	s.setClusterDisabled(w, r, false)
}

func (s *Server) setClusterDisabled(w http.ResponseWriter, r *http.Request, disabled bool) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	if err := s.db.SetClusterDisabled(r.Context(), id, disabled); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not update cluster")
		return
	}
	action := "cluster.enable"
	if disabled {
		action = "cluster.disable"
	}
	s.audit(r.Context(), action, "cluster", id.String(), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUpdateClusterConnection(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	cluster, err := s.db.GetCluster(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return
	}
	if cluster.AccessMode != store.AccessModeDirect {
		writeError(w, http.StatusBadRequest, "connection edit is only available for direct clusters")
		return
	}
	if cluster.ValidationState == store.ValidationReady {
		writeError(w, http.StatusConflict, "cluster is Ready; re-bootstrap is required before editing the connection")
		return
	}
	var request struct {
		DirectURL     string `json:"direct_url"`
		TLSServerName string `json:"tls_server_name"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	directURL, err := bootstrap.NormalizeServerURL(request.DirectURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tlsServerName, err := bootstrap.NormalizeTLSServerName(request.TLSServerName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.UpdateClusterConnection(r.Context(), id, directURL, tlsServerName); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusConflict, "cluster changed; reload and try again")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not update cluster connection")
		return
	}
	s.audit(r.Context(), "cluster.connection_update", "cluster", id.String(), map[string]any{
		"direct_url":      directURL,
		"tls_server_name": tlsServerName,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleBootstrapScript(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.clusterForScript(w, r)
	if !ok {
		return
	}
	script, err := bootstrap.GenerateScript(cluster.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"script":      script.Content,
		"script_hash": script.Hash,
	})
}

func (s *Server) handleRotateScript(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.clusterForScript(w, r)
	if !ok {
		return
	}
	script, err := bootstrap.GenerateRotateScript(cluster.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"script":      script.Content,
		"script_hash": script.Hash,
	})
}

func (s *Server) handleCleanupScript(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.clusterForScript(w, r)
	if !ok {
		return
	}
	script, err := bootstrap.GenerateCleanupScript(cluster.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"script": script})
}

func (s *Server) clusterForScript(w http.ResponseWriter, r *http.Request) (*store.Cluster, bool) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return nil, false
	}
	cluster, err := s.db.GetCluster(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return nil, false
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return nil, false
	}
	if cluster.AccessMode == store.AccessModeLocal {
		writeError(w, http.StatusBadRequest, "the local cluster is managed by the platform chart; bootstrap, rotate and cleanup scripts are not available for it")
		return nil, false
	}
	return cluster, true
}

func (s *Server) handleBootstrapResult(w http.ResponseWriter, r *http.Request) {
	if s.bootstrap == nil || s.cipher == nil {
		writeError(w, http.StatusServiceUnavailable, "bootstrap validation is not configured")
		return
	}
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	var request struct {
		Result string `json:"result"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	result, err := bootstrap.ParseResult(request.Result)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cluster, err := s.db.GetCluster(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not load cluster")
		return
	}
	if cluster.AccessMode == store.AccessModeLocal {
		writeError(w, http.StatusBadRequest, "the local cluster is managed by the platform chart; bootstrap results are not accepted for it")
		return
	}
	creds, err := s.bootstrap.Validate(r.Context(), cluster, result)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bootstrap validation failed: "+err.Error())
		return
	}
	if err := bootstrap.Persist(r.Context(), s.db, s.cipher, cluster.ID, creds); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not store bootstrap result")
		return
	}
	s.audit(r.Context(), "cluster.bootstrap", "cluster", cluster.ID.String(), map[string]any{
		"name": cluster.Name,
	})
	writeJSON(w, http.StatusOK, map[string]string{"validation_state": string(store.ValidationReady)})
}

func strPtr(value string) *string {
	return &value
}
