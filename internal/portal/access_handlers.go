package portal

import (
	"net/http"
	"sort"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
)

type accessGrantResponse struct {
	Group      string   `json:"group"`
	Profile    string   `json:"profile"`
	Namespaces []string `json:"namespaces"`
}

type kubeconfigMetadata struct {
	ID          string     `json:"id"`
	Label       string     `json:"label"`
	ClusterID   string     `json:"cluster_id"`
	ClusterName string     `json:"cluster_name"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	Status      string     `json:"status"`
}

type clusterAccessResponse struct {
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	Description     string                `json:"description"`
	AccessMode      string                `json:"access_mode"`
	ValidationState string                `json:"validation_state"`
	Disabled        bool                  `json:"disabled"`
	HasAccess       bool                  `json:"has_access"`
	CanCreate       bool                  `json:"can_create"`
	Grants          []accessGrantResponse `json:"grants"`
	Kubeconfigs     []kubeconfigMetadata  `json:"kubeconfigs"`
}

type meAccessResponse struct {
	Clusters         []clusterAccessResponse `json:"clusters"`
	OrphanedClusters []clusterAccessResponse `json:"orphaned_clusters"`
}

// clusterAccessBefore orders the local cluster first, then by name.
func clusterAccessBefore(left, right clusterAccessResponse) bool {
	leftLocal := left.AccessMode == string(store.AccessModeLocal)
	rightLocal := right.AccessMode == string(store.AccessModeLocal)
	if leftLocal != rightLocal {
		return leftLocal
	}
	return left.Name < right.Name
}

func kubeconfigStatus(config *store.Kubeconfig, now time.Time) string {
	if config.ExpiresAt != nil && !config.ExpiresAt.After(now) {
		return "Expired"
	}
	return "Active"
}

func kubeconfigToMetadata(config *store.Kubeconfig, now time.Time) kubeconfigMetadata {
	return kubeconfigMetadata{
		ID:          config.ID.String(),
		Label:       config.Label,
		ClusterID:   config.ClusterID.String(),
		ClusterName: config.ClusterName,
		CreatedAt:   config.CreatedAt,
		ExpiresAt:   config.ExpiresAt,
		LastUsedAt:  config.LastUsedAt,
		Status:      kubeconfigStatus(config, now),
	}
}

func (s *Server) handleAccess(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	grants, err := s.db.ListUserClusterGrants(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load cluster access")
		return
	}
	kubeconfigs, err := s.db.ListKubeconfigsForUser(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load kubeconfigs")
		return
	}

	now := s.now()
	byCluster := make(map[string]*clusterAccessResponse)
	for _, grant := range grants {
		id := grant.ClusterID.String()
		cluster, ok := byCluster[id]
		if !ok {
			cluster = &clusterAccessResponse{
				ID:              id,
				Name:            grant.ClusterName,
				Description:     grant.Description,
				AccessMode:      string(grant.AccessMode),
				ValidationState: string(grant.ValidationState),
				Disabled:        grant.ClusterDisabled,
				HasAccess:       true,
				CanCreate:       !grant.ClusterDisabled && grant.ValidationState == store.ValidationReady,
				Grants:          []accessGrantResponse{},
				Kubeconfigs:     []kubeconfigMetadata{},
			}
			byCluster[id] = cluster
		}
		cluster.Grants = append(cluster.Grants, accessGrantResponse{
			Group:      grant.GroupName,
			Profile:    string(grant.Profile),
			Namespaces: grant.Namespaces,
		})
	}
	for i := range kubeconfigs {
		config := &kubeconfigs[i]
		id := config.ClusterID.String()
		cluster, ok := byCluster[id]
		if !ok {
			cluster = &clusterAccessResponse{
				ID:              id,
				Name:            config.ClusterName,
				Description:     config.ClusterDescription,
				AccessMode:      string(config.AccessMode),
				ValidationState: string(config.ValidationState),
				Disabled:        config.ClusterDisabled,
				HasAccess:       false,
				CanCreate:       false,
				Grants:          []accessGrantResponse{},
				Kubeconfigs:     []kubeconfigMetadata{},
			}
			byCluster[id] = cluster
		}
		cluster.Kubeconfigs = append(cluster.Kubeconfigs, kubeconfigToMetadata(config, now))
	}

	result := meAccessResponse{
		Clusters:         []clusterAccessResponse{},
		OrphanedClusters: []clusterAccessResponse{},
	}
	for _, cluster := range byCluster {
		if cluster.HasAccess {
			result.Clusters = append(result.Clusters, *cluster)
		} else {
			result.OrphanedClusters = append(result.OrphanedClusters, *cluster)
		}
	}
	sort.Slice(result.Clusters, func(i, j int) bool {
		return clusterAccessBefore(result.Clusters[i], result.Clusters[j])
	})
	sort.Slice(result.OrphanedClusters, func(i, j int) bool {
		return clusterAccessBefore(result.OrphanedClusters[i], result.OrphanedClusters[j])
	})

	writeJSON(w, http.StatusOK, result)
}
