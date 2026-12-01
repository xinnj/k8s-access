package portal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/store"
)

func TestClusterAPIWriteOnlySecretsAndBootstrap(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	caPEM := testCAPEM(t)

	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name":            "alpha",
		"access_mode":     "direct",
		"direct_url":      "https://api.example:6443",
		"direct_ca_pem":   string(caPEM),
		"tls_server_name": "api.example",
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create cluster status = %d", create.StatusCode)
	}
	var created map[string]any
	decodeJSON(t, create, &created)
	if created["has_direct_ca"] != true {
		t.Fatalf("has_direct_ca = %v", created["has_direct_ca"])
	}
	for _, forbidden := range []string{"direct_ca_pem", "direct_ca_enc", "tunnel_password", "tunnel_prefix"} {
		if _, ok := created[forbidden]; ok {
			t.Fatalf("cluster response leaked %q", forbidden)
		}
	}

	cluster, err := ts.db.GetCluster(context.Background(), mustUUID(t, created["id"].(string)))
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if cluster.DirectCAEnc == nil || *cluster.DirectCAEnc == string(caPEM) {
		t.Fatal("direct CA was not encrypted")
	}
	decrypted, err := ts.cipher.Decrypt(*cluster.DirectCAEnc)
	if err != nil || string(decrypted) != string(caPEM) {
		t.Fatalf("decrypted CA = %q, err=%v", decrypted, err)
	}

	scriptResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+cluster.ID.String()+"/bootstrap-script", nil, "")
	if scriptResp.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap script status = %d", scriptResp.StatusCode)
	}
	var script struct {
		Content string `json:"script"`
		Hash    string `json:"script_hash"`
	}
	decodeJSON(t, scriptResp, &script)
	if !strings.Contains(script.Content, "CLUSTER='alpha'") || len(script.Hash) != 64 {
		t.Fatalf("script/hash = %q/%q", script.Content, script.Hash)
	}

	rotateResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+cluster.ID.String()+"/rotate-script", nil, "")
	if rotateResp.StatusCode != http.StatusOK {
		t.Fatalf("rotate script status = %d", rotateResp.StatusCode)
	}
	var rotate struct {
		Content string `json:"script"`
		Hash    string `json:"script_hash"`
	}
	decodeJSON(t, rotateResp, &rotate)
	if !strings.Contains(rotate.Content, "delete serviceaccount") || rotate.Hash != script.Hash {
		t.Fatalf("rotate script/hash = %q/%q", rotate.Content, rotate.Hash)
	}

	cleanupResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+cluster.ID.String()+"/cleanup-script", nil, "")
	if cleanupResp.StatusCode != http.StatusOK {
		t.Fatalf("cleanup script status = %d", cleanupResp.StatusCode)
	}
	var cleanup struct {
		Content string `json:"script"`
	}
	decodeJSON(t, cleanupResp, &cleanup)
	if !strings.Contains(cleanup.Content, "app.kubernetes.io/managed-by=k8s-access") {
		t.Fatalf("cleanup script = %q", cleanup.Content)
	}

	resultLine, err := bootstrap.FormatResult(bootstrap.Result{
		ClusterName:       "alpha",
		CAPEM:             string(caPEM),
		ProvisionerToken:  "provisioner-token",
		ImpersonatorToken: "impersonator-token",
		ScriptHash:        script.Hash,
	})
	if err != nil {
		t.Fatalf("FormatResult: %v", err)
	}
	bootstrapResp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters/"+cluster.ID.String()+"/bootstrap-result", map[string]string{
		"result": resultLine,
	}, login.CSRFToken)
	if bootstrapResp.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap result status = %d", bootstrapResp.StatusCode)
	}
	_ = bootstrapResp.Body.Close()

	updated, err := ts.db.GetCluster(context.Background(), cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster after bootstrap: %v", err)
	}
	if updated.ValidationState != store.ValidationReady {
		t.Fatalf("validation state = %q", updated.ValidationState)
	}
	provisioner, err := ts.db.GetProvisionerCreds(context.Background(), cluster.ID)
	if err != nil {
		t.Fatalf("GetProvisionerCreds: %v", err)
	}
	token, err := ts.cipher.Decrypt(provisioner.TokenEnc)
	if err != nil || string(token) != "provisioner-token" {
		t.Fatalf("provisioner token = %q err=%v", token, err)
	}

	deleteResp := ts.doJSON(t, http.MethodDelete, "/api/v1/admin/clusters/"+cluster.ID.String(), nil, login.CSRFToken)
	if deleteResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete cluster status = %d", deleteResp.StatusCode)
	}
	_ = deleteResp.Body.Close()
	if len(ts.cleaner.ids) != 1 || ts.cleaner.ids[0] != cluster.ID {
		t.Fatalf("cleaner calls = %v", ts.cleaner.ids)
	}
	if _, err := ts.db.GetCluster(context.Background(), cluster.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cluster after delete = %v, want ErrNotFound", err)
	}
}

func TestClusterAPITunnelSecretsAreEncrypted(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name":            "tunnel-alpha",
		"access_mode":     "tunnel",
		"tunnel_host":     "tunnel.example.com",
		"tunnel_prefix":   "secret-prefix",
		"tunnel_user":     "tunnel",
		"tunnel_password": "secret-password",
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create tunnel status = %d", resp.StatusCode)
	}
	var created map[string]any
	decodeJSON(t, resp, &created)
	for _, forbidden := range []string{"tunnel_prefix", "tunnel_password", "tunnel_prefix_enc", "tunnel_password_enc"} {
		if _, ok := created[forbidden]; ok {
			t.Fatalf("tunnel response leaked %q", forbidden)
		}
	}
	if created["has_tunnel_password"] != true || created["has_tunnel_prefix"] != true {
		t.Fatalf("tunnel secret flags = %+v", created)
	}
	cluster, err := ts.db.GetClusterByName(context.Background(), "tunnel-alpha")
	if err != nil {
		t.Fatalf("GetClusterByName: %v", err)
	}
	password, err := ts.cipher.Decrypt(*cluster.TunnelPasswordEnc)
	if err != nil || string(password) != "secret-password" {
		t.Fatalf("password = %q err=%v", password, err)
	}
}

func TestPolicyAPI(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()

	group, err := ts.db.CreateGroup(ctx, "payment-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "policy-api", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	put := ts.doJSON(t, http.MethodPost, "/api/v1/admin/policies", map[string]any{
		"group_id":   group.ID.String(),
		"cluster_id": cluster.ID.String(),
		"profile":    "write",
		"namespaces": []string{"payment", "staging"},
	}, login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put policy status = %d", put.StatusCode)
	}
	var policy policyResponse
	decodeJSON(t, put, &policy)
	if policy.ID == "" || len(policy.Namespaces) != 2 {
		t.Fatalf("policy = %+v", policy)
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/policies", nil, "")
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list policies status = %d", list.StatusCode)
	}
	var policies policiesResponse
	decodeJSON(t, list, &policies)
	if len(policies.Policies) != 1 || policies.Policies[0].GroupName != "payment-team" {
		t.Fatalf("policies = %+v", policies.Policies)
	}

	deleteResp := ts.doJSON(t, http.MethodDelete, "/api/v1/admin/policies/"+policy.ID, nil, login.CSRFToken)
	if deleteResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete policy status = %d", deleteResp.StatusCode)
	}
	_ = deleteResp.Body.Close()
}

func TestPolicyAPIRejectsInvalidNamespaces(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()

	group, err := ts.db.CreateGroup(ctx, "payment-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "policy-api", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	for _, namespaces := range [][]string{
		{"AI"},
		{"payment", "AI"},
		{"a.b"},
	} {
		response := ts.doJSON(t, http.MethodPost, "/api/v1/admin/policies", map[string]any{
			"group_id":   group.ID.String(),
			"cluster_id": cluster.ID.String(),
			"profile":    "read",
			"namespaces": namespaces,
		}, login.CSRFToken)
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("namespaces %v: status = %d, want 400", namespaces, response.StatusCode)
		}
		var body map[string]string
		decodeJSON(t, response, &body)
		if !strings.Contains(body["error"], "invalid namespace") {
			t.Fatalf("namespaces %v: error = %q", namespaces, body["error"])
		}
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/policies", nil, "")
	var policies policiesResponse
	decodeJSON(t, list, &policies)
	if len(policies.Policies) != 0 {
		t.Fatalf("stored %d policies after invalid saves", len(policies.Policies))
	}

	wildcard := ts.doJSON(t, http.MethodPost, "/api/v1/admin/policies", map[string]any{
		"group_id":   group.ID.String(),
		"cluster_id": cluster.ID.String(),
		"profile":    "read",
		"namespaces": []string{"*"},
	}, login.CSRFToken)
	if wildcard.StatusCode != http.StatusOK {
		t.Fatalf("wildcard status = %d, want 200", wildcard.StatusCode)
	}
	_ = wildcard.Body.Close()
}

func TestKubeconfigAPI(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()

	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	group, err := ts.db.CreateGroup(ctx, "kubeconfig-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, admin.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "kubeconfig-api", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: cluster.ID, Profile: store.ProfileWrite,
		Namespaces: []string{"payment", "checkout"},
	}); err != nil {
		t.Fatalf("PutPolicy: %v", err)
	}
	if err := ts.db.SetClusterValidationState(ctx, cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}

	accessResp := ts.doJSON(t, http.MethodGet, "/api/v1/me/access", nil, "")
	if accessResp.StatusCode != http.StatusOK {
		t.Fatalf("access status = %d", accessResp.StatusCode)
	}
	var access meAccessResponse
	decodeJSON(t, accessResp, &access)
	if len(access.Clusters) != 1 || access.Clusters[0].ID != cluster.ID.String() {
		t.Fatalf("access clusters = %+v", access.Clusters)
	}
	if !access.Clusters[0].HasAccess || !access.Clusters[0].CanCreate || len(access.Clusters[0].Grants) != 1 {
		t.Fatalf("access cluster = %+v", access.Clusters[0])
	}
	if len(access.Clusters[0].Kubeconfigs) != 0 {
		t.Fatalf("initial kubeconfigs = %+v", access.Clusters[0].Kubeconfigs)
	}

	create := ts.doJSON(t, http.MethodPost, "/api/v1/me/kubeconfigs", map[string]any{
		"cluster_id": cluster.ID.String(),
		"label":      "laptop",
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(create.Body)
		t.Fatalf("create kubeconfig status = %d, body = %s", create.StatusCode, body)
	}
	var created kubeconfigResult
	decodeJSON(t, create, &created)
	if created.Token == "" || created.YAML == "" {
		t.Fatalf("created kubeconfig = %+v", created)
	}
	if !strings.Contains(created.YAML, created.Token) {
		t.Fatal("kubeconfig does not contain its token")
	}
	if created.Kubeconfig.ClusterName != cluster.Name || created.Kubeconfig.Label != "laptop" {
		t.Fatalf("created metadata = %+v", created.Kubeconfig)
	}

	stored, err := ts.db.GetKubeconfigForUser(ctx, mustUUID(t, created.Kubeconfig.ID), admin.ID)
	if err != nil {
		t.Fatalf("GetKubeconfigForUser: %v", err)
	}
	if stored.TokenEnc == created.Token {
		t.Fatal("token ciphertext equals the plaintext token")
	}
	decrypted, err := ts.cipher.Decrypt(stored.TokenEnc)
	if err != nil || string(decrypted) != created.Token {
		t.Fatalf("decrypted token = %q, err = %v", decrypted, err)
	}

	list := ts.doJSON(t, http.MethodGet, "/api/v1/me/access", nil, "")
	body, _ := io.ReadAll(list.Body)
	_ = list.Body.Close()
	if strings.Contains(string(body), "token_enc") || strings.Contains(string(body), created.Token) {
		t.Fatalf("access response leaked token material: %s", body)
	}
	var listed meAccessResponse
	if err := json.Unmarshal(body, &listed); err != nil {
		t.Fatalf("decode access: %v", err)
	}
	if len(listed.Clusters) != 1 || len(listed.Clusters[0].Kubeconfigs) != 1 {
		t.Fatalf("listed clusters = %+v", listed.Clusters)
	}
	kubeconfig := listed.Clusters[0].Kubeconfigs[0]
	if kubeconfig.ID != created.Kubeconfig.ID || kubeconfig.Status != "Active" {
		t.Fatalf("listed kubeconfig = %+v", kubeconfig)
	}

	download := ts.doJSON(t, http.MethodGet, "/api/v1/me/kubeconfigs/"+created.Kubeconfig.ID+"/download", nil, "")
	if download.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(download.Body)
		t.Fatalf("download status = %d, body = %s", download.StatusCode, body)
	}
	if download.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("download Cache-Control = %q", download.Header.Get("Cache-Control"))
	}
	var downloaded kubeconfigResult
	decodeJSON(t, download, &downloaded)
	if downloaded.Token != created.Token || downloaded.YAML != created.YAML {
		t.Fatal("download did not return the same kubeconfig")
	}

	deleteResp := ts.doJSON(t, http.MethodDelete, "/api/v1/me/kubeconfigs/"+created.Kubeconfig.ID, nil, login.CSRFToken)
	if deleteResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d", deleteResp.StatusCode)
	}
	_ = deleteResp.Body.Close()

	after := ts.doJSON(t, http.MethodGet, "/api/v1/me/kubeconfigs/"+created.Kubeconfig.ID+"/download", nil, "")
	if after.StatusCode != http.StatusNotFound {
		t.Fatalf("download after delete status = %d, want 404", after.StatusCode)
	}
	_ = after.Body.Close()

	other, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "kubeconfig-no-access", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster other: %v", err)
	}
	denied := ts.doJSON(t, http.MethodPost, "/api/v1/me/kubeconfigs", map[string]any{
		"cluster_id": other.ID.String(),
		"label":      "denied",
	}, login.CSRFToken)
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("no-access create status = %d, want 403", denied.StatusCode)
	}
	_ = denied.Body.Close()

	pending, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "kubeconfig-pending", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster pending: %v", err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: pending.ID, Profile: store.ProfileRead,
	}); err != nil {
		t.Fatalf("PutPolicy pending: %v", err)
	}
	unready := ts.doJSON(t, http.MethodPost, "/api/v1/me/kubeconfigs", map[string]any{
		"cluster_id": pending.ID.String(),
		"label":      "pending",
	}, login.CSRFToken)
	if unready.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("pending create status = %d, want 503", unready.StatusCode)
	}
	_ = unready.Body.Close()

	expiredToken := "expired-kubeconfig-token"
	encrypted, err := ts.cipher.Encrypt([]byte(expiredToken))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	past := time.Now().Add(-time.Hour)
	expired, err := ts.db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: admin.ID, ClusterID: cluster.ID, TokenHash: auth.HashToken(expiredToken),
		TokenEnc: encrypted, Label: "expired", ExpiresAt: &past,
	})
	if err != nil {
		t.Fatalf("CreateKubeconfig expired: %v", err)
	}
	expiredDownload := ts.doJSON(t, http.MethodGet, "/api/v1/me/kubeconfigs/"+expired.ID.String()+"/download", nil, "")
	if expiredDownload.StatusCode != http.StatusConflict {
		t.Fatalf("expired download status = %d, want 409", expiredDownload.StatusCode)
	}
	_ = expiredDownload.Body.Close()

	orphanCluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "kubeconfig-orphan", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster orphan: %v", err)
	}
	orphanText := "orphan-token"
	orphanEnc, err := ts.cipher.Encrypt([]byte(orphanText))
	if err != nil {
		t.Fatalf("Encrypt orphan: %v", err)
	}
	orphan, err := ts.db.CreateKubeconfig(ctx, store.CreateKubeconfigParams{
		UserID: admin.ID, ClusterID: orphanCluster.ID, TokenHash: auth.HashToken(orphanText),
		TokenEnc: orphanEnc, Label: "orphan",
	})
	if err != nil {
		t.Fatalf("CreateKubeconfig orphan: %v", err)
	}
	orphanAccess := ts.doJSON(t, http.MethodGet, "/api/v1/me/access", nil, "")
	var orphanList meAccessResponse
	decodeJSON(t, orphanAccess, &orphanList)
	if len(orphanList.OrphanedClusters) != 1 || orphanList.OrphanedClusters[0].ID != orphanCluster.ID.String() {
		t.Fatalf("orphaned clusters = %+v", orphanList.OrphanedClusters)
	}
	orphanDownload := ts.doJSON(t, http.MethodGet, "/api/v1/me/kubeconfigs/"+orphan.ID.String()+"/download", nil, "")
	if orphanDownload.StatusCode != http.StatusForbidden {
		t.Fatalf("orphan download status = %d, want 403", orphanDownload.StatusCode)
	}
	_ = orphanDownload.Body.Close()
	orphanDelete := ts.doJSON(t, http.MethodDelete, "/api/v1/me/kubeconfigs/"+orphan.ID.String(), nil, login.CSRFToken)
	if orphanDelete.StatusCode != http.StatusNoContent {
		t.Fatalf("orphan delete status = %d", orphanDelete.StatusCode)
	}
	_ = orphanDelete.Body.Close()

	blank := ts.doJSON(t, http.MethodPost, "/api/v1/me/kubeconfigs", map[string]any{
		"cluster_id": cluster.ID.String(),
		"label":      "",
	}, login.CSRFToken)
	if blank.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(blank.Body)
		t.Fatalf("blank-label create status = %d, body = %s", blank.StatusCode, body)
	}
	var blankCreated kubeconfigResult
	decodeJSON(t, blank, &blankCreated)
	if blankCreated.Kubeconfig.Label != "" {
		t.Fatalf("blank-label kubeconfig = %+v", blankCreated.Kubeconfig)
	}

	auditResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/audit", nil, "")
	auditBody, _ := io.ReadAll(auditResp.Body)
	_ = auditResp.Body.Close()
	for _, action := range []string{"kubeconfig.create", "kubeconfig.download", "kubeconfig.delete"} {
		if !strings.Contains(string(auditBody), action) {
			t.Fatalf("audit is missing %s: %s", action, auditBody)
		}
	}
	if strings.Contains(string(auditBody), created.Token) {
		t.Fatalf("audit leaked the kubeconfig token: %s", auditBody)
	}
}

func TestAuditListAndPrune(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)

	create := ts.doJSON(t, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":    "audited@example.com",
		"password": "audited-password-123",
	}, login.CSRFToken)
	if create.StatusCode != http.StatusCreated {
		t.Fatalf("create user status = %d", create.StatusCode)
	}
	_ = create.Body.Close()

	list := ts.doJSON(t, http.MethodGet, "/api/v1/admin/audit", nil, "")
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list audit status = %d", list.StatusCode)
	}
	body, _ := io.ReadAll(list.Body)
	_ = list.Body.Close()
	if !strings.Contains(string(body), "user.create") {
		t.Fatalf("audit body = %s", body)
	}
	for _, secret := range []string{"audited-password-123", "password", "token"} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("audit leaked %q: %s", secret, body)
		}
	}

	before := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	prune := ts.doJSON(t, http.MethodDelete, "/api/v1/admin/audit?before="+url.QueryEscape(before), nil, login.CSRFToken)
	if prune.StatusCode != http.StatusOK {
		t.Fatalf("prune audit status = %d", prune.StatusCode)
	}
	_ = prune.Body.Close()
}

func mustUUID(t *testing.T, value string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(value)
	if err != nil {
		t.Fatalf("parse UUID %q: %v", value, err)
	}
	return id
}

func TestClusterAPIDirectURLValidationAndNormalization(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)

	for _, urlValue := range []string{"", "http://api.example:6443", "https://api.example:6443/prefix", "https://api.example:6443?debug=1"} {
		resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
			"name":        "bad-url-" + strconv.Itoa(len(urlValue)),
			"access_mode": "direct",
			"direct_url":  urlValue,
		}, login.CSRFToken)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("create direct cluster with URL %q status = %d, want 400", urlValue, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name":        "normalized-url",
		"access_mode": "direct",
		"direct_url":  "https://api.example:6443/",
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create normalized cluster status = %d", resp.StatusCode)
	}
	var created map[string]any
	decodeJSON(t, resp, &created)
	if created["direct_url"] != "https://api.example:6443" {
		t.Fatalf("direct_url = %v", created["direct_url"])
	}
}

func TestClusterAPIBootstrapStoresResultCA(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	caPEM := testCAPEM(t)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name":        "bootstrap-ca",
		"access_mode": "direct",
		"direct_url":  "https://api.example:6443",
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create cluster status = %d", resp.StatusCode)
	}
	var created map[string]any
	decodeJSON(t, resp, &created)
	if created["has_direct_ca"] != false {
		t.Fatalf("has_direct_ca = %v before bootstrap", created["has_direct_ca"])
	}
	clusterID := mustUUID(t, created["id"].(string))

	scriptResp := ts.doJSON(t, http.MethodGet, "/api/v1/admin/clusters/"+clusterID.String()+"/bootstrap-script", nil, "")
	var script struct {
		Content string `json:"script"`
		Hash    string `json:"script_hash"`
	}
	decodeJSON(t, scriptResp, &script)
	resultLine, err := bootstrap.FormatResult(bootstrap.Result{
		ClusterName:       "bootstrap-ca",
		CAPEM:             string(caPEM),
		ProvisionerToken:  "provisioner-token",
		ImpersonatorToken: "impersonator-token",
		ScriptHash:        script.Hash,
	})
	if err != nil {
		t.Fatalf("FormatResult: %v", err)
	}
	bootstrapResp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters/"+clusterID.String()+"/bootstrap-result", map[string]string{
		"result": resultLine,
	}, login.CSRFToken)
	if bootstrapResp.StatusCode != http.StatusOK {
		t.Fatalf("bootstrap result status = %d", bootstrapResp.StatusCode)
	}
	_ = bootstrapResp.Body.Close()

	updated, err := ts.db.GetCluster(context.Background(), clusterID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.ValidationState != store.ValidationReady || updated.DirectCAEnc == nil {
		t.Fatalf("cluster = validation %q, CA %v", updated.ValidationState, updated.DirectCAEnc)
	}
	directCA, err := ts.cipher.Decrypt(*updated.DirectCAEnc)
	if err != nil || string(directCA) != string(caPEM) {
		t.Fatalf("direct CA = %q err=%v", directCA, err)
	}
}

func TestClusterAPIConnectionEdit(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/clusters", map[string]any{
		"name":        "edit-connection",
		"access_mode": "direct",
		"direct_url":  "https://old.example:6443",
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create cluster status = %d", resp.StatusCode)
	}
	var created map[string]any
	decodeJSON(t, resp, &created)
	clusterID := mustUUID(t, created["id"].(string))

	edit := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/clusters/"+clusterID.String()+"/connection", map[string]string{
		"direct_url":      "https://new.example:6443/",
		"tls_server_name": "new.example",
	}, login.CSRFToken)
	if edit.StatusCode != http.StatusNoContent {
		t.Fatalf("edit connection status = %d", edit.StatusCode)
	}
	_ = edit.Body.Close()
	updated, err := ts.db.GetCluster(context.Background(), clusterID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.DirectURL == nil || *updated.DirectURL != "https://new.example:6443" {
		t.Fatalf("direct URL = %v", updated.DirectURL)
	}
	if updated.TLSServerName == nil || *updated.TLSServerName != "new.example" {
		t.Fatalf("TLS server name = %v", updated.TLSServerName)
	}

	if err := ts.db.SetClusterValidationState(context.Background(), clusterID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	rejected := ts.doJSON(t, http.MethodPatch, "/api/v1/admin/clusters/"+clusterID.String()+"/connection", map[string]string{
		"direct_url": "https://another.example:6443",
	}, login.CSRFToken)
	if rejected.StatusCode != http.StatusConflict {
		t.Fatalf("edit Ready cluster status = %d, want 409", rejected.StatusCode)
	}
	_ = rejected.Body.Close()
}
