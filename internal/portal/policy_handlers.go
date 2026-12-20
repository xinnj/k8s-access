package portal

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
)

type policyResponse struct {
	ID          string    `json:"id"`
	GroupID     string    `json:"group_id"`
	GroupName   string    `json:"group_name"`
	ClusterID   string    `json:"cluster_id"`
	ClusterName string    `json:"cluster_name"`
	Profile     string    `json:"profile"`
	Namespaces  []string  `json:"namespaces"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type policiesResponse struct {
	Policies []policyResponse `json:"policies"`
}

func (s *Server) handleListPolicies(w http.ResponseWriter, r *http.Request) {
	policies, err := s.db.ListPolicies(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list policies")
		return
	}
	groups, err := s.db.ListGroups(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list groups")
		return
	}
	clusters, err := s.db.ListClusters(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list clusters")
		return
	}
	groupNames := make(map[uuid.UUID]string, len(groups))
	for _, group := range groups {
		groupNames[group.ID] = group.Name
	}
	clusterNames := make(map[uuid.UUID]string, len(clusters))
	for _, cluster := range clusters {
		clusterNames[cluster.ID] = cluster.Name
	}
	result := make([]policyResponse, 0, len(policies))
	for _, policy := range policies {
		result = append(result, policyResponse{
			ID:          policy.ID.String(),
			GroupID:     policy.GroupID.String(),
			GroupName:   groupNames[policy.GroupID],
			ClusterID:   policy.ClusterID.String(),
			ClusterName: clusterNames[policy.ClusterID],
			Profile:     string(policy.Profile),
			Namespaces:  policy.Namespaces,
			CreatedAt:   policy.CreatedAt,
			UpdatedAt:   policy.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, policiesResponse{Policies: result})
}

func (s *Server) handlePutPolicy(w http.ResponseWriter, r *http.Request) {
	var request struct {
		GroupID    string   `json:"group_id"`
		ClusterID  string   `json:"cluster_id"`
		Profile    string   `json:"profile"`
		Namespaces []string `json:"namespaces"`
	}
	if !readJSON(w, r, &request) {
		return
	}
	groupID, err := uuid.Parse(request.GroupID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	clusterID, err := uuid.Parse(request.ClusterID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cluster_id")
		return
	}
	profile := store.Profile(strings.ToLower(strings.TrimSpace(request.Profile)))
	switch profile {
	case store.ProfileRead, store.ProfileWrite, store.ProfileExecute, store.ProfileLogSearch, store.ProfileSkills, store.ProfileMCP, store.ProfileClusterAdmin:
	default:
		writeError(w, http.StatusBadRequest, "invalid profile")
		return
	}
	namespaces := cleanNamespaces(request.Namespaces)
	if profile == store.ProfileClusterAdmin || profile == store.ProfileSkills || profile == store.ProfileMCP {
		namespaces = []string{"*"}
	}
	for _, namespace := range namespaces {
		if err := validateNamespace(namespace); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if len(namespaces) == 0 {
		writeError(w, http.StatusBadRequest, "at least one namespace is required")
		return
	}
	policy, err := s.db.PutPolicy(r.Context(), store.PutPolicyParams{
		GroupID: groupID, ClusterID: clusterID, Profile: profile, Namespaces: namespaces,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save policy")
		return
	}
	s.audit(r.Context(), "policy.upsert", "policy", policy.ID.String(), map[string]any{
		"group_id": groupID.String(), "cluster_id": clusterID.String(),
		"profile": string(profile), "namespaces": namespaces,
	})
	writeJSON(w, http.StatusOK, policyResponse{
		ID:         policy.ID.String(),
		GroupID:    policy.GroupID.String(),
		ClusterID:  policy.ClusterID.String(),
		Profile:    string(policy.Profile),
		Namespaces: policy.Namespaces,
		CreatedAt:  policy.CreatedAt,
		UpdatedAt:  policy.UpdatedAt,
	})
}

func (s *Server) handleDeletePolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUID(w, r, "id")
	if !ok {
		return
	}
	if err := s.db.DeletePolicy(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "policy not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not delete policy")
		return
	}
	s.audit(r.Context(), "policy.delete", "policy", id.String(), nil)
	w.WriteHeader(http.StatusNoContent)
}

var namespaceNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func validateNamespace(value string) error {
	value = strings.TrimSpace(value)
	if value == "*" {
		return nil
	}
	if len(value) > 63 || !namespaceNamePattern.MatchString(value) {
		return fmt.Errorf("invalid namespace %q: use lowercase letters, digits and \"-\" (max 63 characters)", value)
	}
	return nil
}

func cleanNamespaces(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
