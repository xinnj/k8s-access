package portal

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

const chineseClusterDescription = "生产环境 EU 集群 — 由平台团队维护"

func TestClusterDescriptionAPI(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)

	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name":        "described",
		"access_mode": "direct",
		"direct_url":  "https://api.described.example:6443",
		"description": "  " + chineseClusterDescription + "  ",
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", create.StatusCode)
	}
	var created clusterResponse
	decodeJSON(t, create, &created)
	if created.Description != chineseClusterDescription {
		t.Fatalf("created description = %q, want %q", created.Description, chineseClusterDescription)
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters", nil, "")
	var clusters clustersResponse
	decodeJSON(t, list, &clusters)
	if len(clusters.Clusters) != 1 || clusters.Clusters[0].Description != chineseClusterDescription {
		t.Fatalf("listed clusters = %+v", clusters.Clusters)
	}

	update := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/clusters/"+created.ID, map[string]any{
		"description": "新的描述",
	}, login.CSRFToken)
	if update.StatusCode != http.StatusNoContent {
		t.Fatalf("update status = %d", update.StatusCode)
	}
	_ = update.Body.Close()

	get := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+created.ID, nil, "")
	var fetched clusterResponse
	decodeJSON(t, get, &fetched)
	if fetched.Description != "新的描述" {
		t.Fatalf("description after update = %q, want 新的描述", fetched.Description)
	}

	events, err := ts.db.ListAudit(context.Background(), 20)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	found := false
	for _, event := range events {
		if event.Action == "cluster.description_update" && event.TargetID == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("audit events = %+v, want cluster.description_update", events)
	}
}

func TestClusterDescriptionRuneLimit(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)

	atLimit := strings.Repeat("集", 200)
	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name":        "at-limit",
		"access_mode": "direct",
		"direct_url":  "https://api.limit.example:6443",
		"description": atLimit,
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create with 200 runes status = %d", create.StatusCode)
	}
	var created clusterResponse
	decodeJSON(t, create, &created)
	if created.Description != atLimit {
		t.Fatalf("created description length = %d runes, want 200", len([]rune(created.Description)))
	}

	tooLong := strings.Repeat("集", 201)
	rejected := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name":        "too-long",
		"access_mode": "direct",
		"direct_url":  "https://api.long.example:6443",
		"description": tooLong,
	}, login.CSRFToken)
	if rejected.StatusCode != http.StatusBadRequest {
		t.Fatalf("create with 201 runes status = %d, want 400", rejected.StatusCode)
	}
	_ = rejected.Body.Close()

	patch := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/clusters/"+created.ID, map[string]any{
		"description": tooLong,
	}, login.CSRFToken)
	if patch.StatusCode != http.StatusBadRequest {
		t.Fatalf("update with 201 runes status = %d, want 400", patch.StatusCode)
	}
	_ = patch.Body.Close()
}

func TestAccessResponseIncludesClusterDescription(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()

	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	group, err := ts.db.CreateGroup(ctx, "description-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, admin.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	granted, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name:        "granted-cluster",
		AccessMode:  store.AccessModeDirect,
		Description: chineseClusterDescription,
	})
	if err != nil {
		t.Fatalf("CreateCluster granted: %v", err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: granted.ID, Profile: store.ProfileWrite,
		Namespaces: []string{"*"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}

	orphaned, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name:        "orphaned-cluster",
		AccessMode:  store.AccessModeDirect,
		Description: "孤立集群描述",
	})
	if err != nil {
		t.Fatalf("CreateCluster orphaned: %v", err)
	}
	if _, err := ts.db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: admin.ID, ClusterID: orphaned.ID,
		TokenHash: "description-orphan-hash", TokenEnc: "encrypted", Label: "orphan",
	}); err != nil {
		t.Fatalf("CreateKubeconfig: %v", err)
	}

	resp := ts.doJSON(t, http.MethodGet, "/api/v1/me/access", nil, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("access status = %d", resp.StatusCode)
	}
	var access meAccessResponse
	decodeJSON(t, resp, &access)
	if len(access.Clusters) != 1 || access.Clusters[0].Description != chineseClusterDescription {
		t.Fatalf("access clusters = %+v", access.Clusters)
	}
	if len(access.OrphanedClusters) != 1 || access.OrphanedClusters[0].Description != "孤立集群描述" {
		t.Fatalf("orphaned clusters = %+v", access.OrphanedClusters)
	}
}
