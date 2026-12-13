package portal

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

// TestManageConfigForcesTheme is the regression test for the Manage theme: the
// proxied /config must pin Headlamp to the built-in k8s-access theme even when
// the sidecar reports a different theme upstream.
func TestManageConfigForcesTheme(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, `{
		"clusters": [{"name": "c1"}],
		"forceTheme": "stock",
		"defaultLightTheme": "stock"
	}`)
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/config", http.MethodGet, map[string]string{
		"Accept": "application/json",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var config manageConfigResponse
	if err := json.Unmarshal([]byte(body), &config); err != nil {
		t.Fatalf("decode config %q: %v", body, err)
	}
	if config.ForceTheme != "k8s-access" {
		t.Fatalf("forceTheme = %q, want k8s-access", config.ForceTheme)
	}
	if config.DefaultLightTheme != "k8s-access" {
		t.Fatalf("defaultLightTheme = %q, want k8s-access", config.DefaultLightTheme)
	}
	// Forcing the theme must not disturb the cluster filtering this endpoint owns.
	if len(config.Clusters) != 1 || config.Clusters[0].Name != "c1" {
		t.Fatalf("clusters = %+v, want only c1", config.Clusters)
	}
}

// TestManageConfigOmitsClustersWithoutRead keeps a log-search-only grant out of the
// Headlamp cluster list, matching the hidden Manage tab and the proxy's 403.
func TestManageConfigOmitsClustersWithoutRead(t *testing.T) {
	upstream := newManageUpstream(t, http.StatusOK, `{
		"clusters": [{"name": "c1"}, {"name": "c2"}]
	}`)
	ts := newManageTestServer(t, upstream)
	loginManageTestUser(t, ts)
	_, group := manageAdminAndGroup(t, ts)
	grantManageCluster(t, ts, group.ID, "c1", store.ValidationReady, false)
	grantManageClusterWithProfile(t, ts, group.ID, "c2", store.ValidationReady, false, store.ProfileLogSearch)

	resp, body := doManageRequest(t, ts.client, ts.baseURL+"/headlamp/config", http.MethodGet, map[string]string{
		"Accept": "application/json",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	var config manageConfigResponse
	if err := json.Unmarshal([]byte(body), &config); err != nil {
		t.Fatalf("decode config %q: %v", body, err)
	}
	if len(config.Clusters) != 1 || config.Clusters[0].Name != "c1" {
		t.Fatalf("clusters = %+v, want only c1", config.Clusters)
	}
}
