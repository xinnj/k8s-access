package portal

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

func localEnabledConfig(cfg *Config) {
	cfg.LocalClusterEnabled = true
	cfg.LocalClusterRolePrefix = "k8s-access-local:"
	cfg.LocalClusterOwner = "k8s-access"
	cfg.LocalClusterProvisionerSA = "k8s-access-portal"
	cfg.LocalClusterSANamespace = "k8s-access"
	cfg.LocalClusterLogReaderRole = "k8s-access-local:log-reader"
}

func TestBootstrapLocalClusterCreatesLocalRow(t *testing.T) {
	db := testdb.New(t)
	cfg := testConfig()
	localEnabledConfig(&cfg)
	server := New(db, cfg)
	ctx := context.Background()

	if err := server.BootstrapLocalCluster(ctx); err != nil {
		t.Fatalf("BootstrapLocalCluster: %v", err)
	}
	cluster, err := db.GetClusterByName(ctx, store.LocalClusterName)
	if err != nil {
		t.Fatalf("GetClusterByName: %v", err)
	}
	if cluster.AccessMode != store.AccessModeLocal || cluster.ValidationState != store.ValidationReady {
		t.Fatalf("cluster = %+v", cluster)
	}
	if cluster.Description == "" {
		t.Fatal("local cluster has no description")
	}

	// A restart must not overwrite the administrator's description or disabled state.
	if err := db.UpdateClusterDescription(ctx, cluster.ID, "Renamed"); err != nil {
		t.Fatalf("UpdateClusterDescription: %v", err)
	}
	if err := db.SetClusterDisabled(ctx, cluster.ID, true); err != nil {
		t.Fatalf("SetClusterDisabled: %v", err)
	}
	if err := server.BootstrapLocalCluster(ctx); err != nil {
		t.Fatalf("second BootstrapLocalCluster: %v", err)
	}
	again, err := db.GetClusterByName(ctx, store.LocalClusterName)
	if err != nil {
		t.Fatalf("GetClusterByName: %v", err)
	}
	if again.ID != cluster.ID || again.Description != "Renamed" || !again.Disabled {
		t.Fatalf("restart changed the row: %+v", again)
	}
}

func TestBootstrapLocalClusterDisabledDoesNothing(t *testing.T) {
	db := testdb.New(t)
	cfg := testConfig()
	server := New(db, cfg)
	if err := server.BootstrapLocalCluster(context.Background()); err != nil {
		t.Fatalf("BootstrapLocalCluster: %v", err)
	}
	if _, err := db.GetClusterByName(context.Background(), store.LocalClusterName); err == nil {
		t.Fatal("local cluster was created while disabled")
	}
}

func TestLocalClusterCannotUseBootstrapScriptsOrBeDeleted(t *testing.T) {
	ts := newAPITestServer(t, localEnabledConfig)
	ctx := context.Background()
	if err := ts.server.BootstrapLocalCluster(ctx); err != nil {
		t.Fatalf("BootstrapLocalCluster: %v", err)
	}
	local, err := ts.db.GetClusterByName(ctx, store.LocalClusterName)
	if err != nil {
		t.Fatalf("GetClusterByName: %v", err)
	}
	_, login := ts.login(t, "admin@example.com", ts.cfg.DefaultAdminPassword)
	ts.clearMustChange(t, "admin@example.com")

	for _, endpoint := range []string{"bootstrap-script", "rotate-script", "cleanup-script"} {
		resp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+local.ID.String()+"/"+endpoint, nil, "")
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", endpoint, resp.StatusCode)
		}
	}
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters/"+local.ID.String()+"/bootstrap-result",
		map[string]string{"result": "K8S_ACCESS_RESULT_BEGIN:abc:K8S_ACCESS_RESULT_END"}, login.CSRFToken)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bootstrap-result status = %d, want 400", resp.StatusCode)
	}
	resp = ts.doJSON(t, http.MethodDelete, "/api/v1/admin/clusters/"+local.ID.String(), nil, login.CSRFToken)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete status = %d, want 400", resp.StatusCode)
	}
	if _, err := ts.db.GetCluster(ctx, local.ID); err != nil {
		t.Fatalf("local cluster was deleted: %v", err)
	}
	// Description and disable remain available.
	resp = ts.doJSON(t, http.MethodPatch, "/api/v1/admin/clusters/"+local.ID.String(),
		map[string]string{"description": "My host cluster"}, login.CSRFToken)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("description update status = %d, want 204", resp.StatusCode)
	}
}

func TestCreateClusterReservesLocalName(t *testing.T) {
	ts := newAPITestServer(t, nil)
	_, login := ts.login(t, "admin@example.com", ts.cfg.DefaultAdminPassword)
	ts.clearMustChange(t, "admin@example.com")
	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name": "local", "access_mode": "direct", "direct_url": "https://api.example.com",
	}, login.CSRFToken)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create local status = %d, want 400", resp.StatusCode)
	}
}

func TestAccessListPutsLocalFirst(t *testing.T) {
	ts := newAPITestServer(t, localEnabledConfig)
	ctx := context.Background()
	if err := ts.server.BootstrapLocalCluster(ctx); err != nil {
		t.Fatalf("BootstrapLocalCluster: %v", err)
	}
	local, err := ts.db.GetClusterByName(ctx, store.LocalClusterName)
	if err != nil {
		t.Fatalf("GetClusterByName: %v", err)
	}
	remote, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "alpha", AccessMode: store.AccessModeDirect, DirectURL: strPtr("https://api.example.com"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := ts.db.SetClusterValidationState(ctx, remote.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	group, err := ts.db.CreateGroup(ctx, "order-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	admin, err := ts.db.GetUserByEmail(ctx, "admin@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, admin.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	for _, clusterID := range []uuid.UUID{remote.ID, local.ID} {
		if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
			GroupID: group.ID, ClusterID: clusterID, Profile: store.ProfileRead, Namespaces: []string{"*"},
		}); err != nil {
			t.Fatalf("PutPolicy: %v", err)
		}
	}
	ts.clearMustChange(t, "admin@example.com")
	_, _ = ts.login(t, "admin@example.com", ts.cfg.DefaultAdminPassword)
	resp := ts.doJSON(t, http.MethodGet, "/api/v1/me/access", nil, "")
	defer resp.Body.Close()
	var body struct {
		Clusters []struct {
			Name       string `json:"name"`
			AccessMode string `json:"access_mode"`
		} `json:"clusters"`
	}
	decodeJSON(t, resp, &body)
	if len(body.Clusters) != 2 {
		t.Fatalf("clusters = %+v", body.Clusters)
	}
	if body.Clusters[0].Name != "local" || body.Clusters[0].AccessMode != "local" {
		t.Fatalf("first cluster = %+v, want local", body.Clusters[0])
	}
}

func TestConfigLocalClusterEnv(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":                  "postgres://example",
		"LOCAL_CLUSTER_ENABLED":         "true",
		"LOCAL_CLUSTER_ROLE_PREFIX":     "k8s-access-local:",
		"LOCAL_CLUSTER_OWNER":           "k8s-access",
		"LOCAL_CLUSTER_PROVISIONER_SA":  "k8s-access-portal",
		"LOCAL_CLUSTER_SA_NAMESPACE":    "k8s-access",
		"LOCAL_CLUSTER_LOG_READER_ROLE": "k8s-access-local:log-reader",
	}))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.LocalClusterEnabled || cfg.LocalClusterRolePrefix != "k8s-access-local:" ||
		cfg.LocalClusterOwner != "k8s-access" || cfg.LocalClusterProvisionerSA != "k8s-access-portal" ||
		cfg.LocalClusterSANamespace != "k8s-access" || cfg.LocalClusterLogReaderRole != "k8s-access-local:log-reader" {
		t.Fatalf("local config = %+v", cfg)
	}
	if _, err := LoadConfig(env(map[string]string{
		"DATABASE_URL":          "postgres://example",
		"LOCAL_CLUSTER_ENABLED": "true",
	})); err == nil {
		t.Fatal("LoadConfig accepted local cluster enabled without names")
	}
}

func TestLogReaderManifestUsesLocalIdentityForLocalCluster(t *testing.T) {
	db := testdb.New(t)
	cfg := testConfig()
	localEnabledConfig(&cfg)
	server := New(db, cfg)

	remote := logReaderIdentityForTest(server, &store.Cluster{AccessMode: store.AccessModeDirect})
	if remote.roleName != "k8s-access:log-reader" || remote.saName != "k8s-access-provisioner" || remote.saNamespace != "kube-system" {
		t.Fatalf("remote identity = %+v", remote)
	}
	local := logReaderIdentityForTest(server, &store.Cluster{AccessMode: store.AccessModeLocal})
	if local.roleName != "k8s-access-local:log-reader" || local.saName != "k8s-access-portal" || local.saNamespace != "k8s-access" {
		t.Fatalf("local identity = %+v", local)
	}
	if local.labels["app.kubernetes.io/managed-by"] != "k8s-access-local" {
		t.Fatalf("local labels = %+v", local.labels)
	}
	manifest, err := logReaderManifestFor("http://elasticsearch.logging.svc:9200", local)
	if err != nil {
		t.Fatalf("logReaderManifestFor: %v", err)
	}
	for _, want := range []string{"name: k8s-access-local:log-reader", "name: k8s-access-portal", "namespace: k8s-access", "managed-by: k8s-access-local"} {
		if !strings.Contains(manifest, want) {
			t.Fatalf("local manifest is missing %q:\n%s", want, manifest)
		}
	}
}

func logReaderIdentityForTest(s *Server, cluster *store.Cluster) logReaderIdentity {
	return s.logReaderIdentity(cluster)
}
