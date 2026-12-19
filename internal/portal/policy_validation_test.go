package portal

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/store"
)

func TestValidateNamespace(t *testing.T) {
	valid := []string{
		"default",
		"ai",
		"a-b",
		"a1",
		"*",
		" ai ",
		"a" + strings.Repeat("b", 62),
	}
	for _, value := range valid {
		if err := validateNamespace(value); err != nil {
			t.Errorf("validateNamespace(%q) = %v, want nil", value, err)
		}
	}

	invalid := []string{
		"AI",
		"a_b",
		"-a",
		"a-",
		"a.b",
		"",
		" AI ",
		strings.Repeat("a", 64),
	}
	for _, value := range invalid {
		if err := validateNamespace(value); err == nil {
			t.Errorf("validateNamespace(%q) = nil, want error", value)
		}
	}

	if err := validateNamespace("AI"); err == nil || !strings.Contains(err.Error(), `invalid namespace "AI"`) {
		t.Errorf("error = %v, want it to name the namespace", err)
	}
}

func TestPolicyValidationAcceptsLogSearchProfile(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()

	group, err := ts.db.CreateGroup(ctx, "log-search-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "policy-validation", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/policies", map[string]any{
		"group_id":   group.ID.String(),
		"cluster_id": cluster.ID.String(),
		"profile":    "log-search",
		"namespaces": []string{"logging"},
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("log-search policy status = %d, want 200", resp.StatusCode)
	}
	var policy policyResponse
	decodeJSON(t, resp, &policy)
	if policy.Profile != "log-search" {
		t.Fatalf("profile = %q, want log-search", policy.Profile)
	}

	unknown := ts.doJSON(t, http.MethodPost, "/api/v1/admin/policies", map[string]any{
		"group_id":   group.ID.String(),
		"cluster_id": cluster.ID.String(),
		"profile":    "owner",
		"namespaces": []string{"logging"},
	}, login.CSRFToken)
	if unknown.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown profile status = %d, want 400", unknown.StatusCode)
	}
	var body map[string]string
	decodeJSON(t, unknown, &body)
	if !strings.Contains(body["error"], "invalid profile") {
		t.Fatalf("unknown profile error = %q", body["error"])
	}
}

func TestPolicyValidationAcceptsSkillsProfile(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	ctx := context.Background()

	group, err := ts.db.CreateGroup(ctx, "skills-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "policy-skills", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	resp := ts.doJSON(t, http.MethodPost, "/api/v1/admin/policies", map[string]any{
		"group_id":   group.ID.String(),
		"cluster_id": cluster.ID.String(),
		"profile":    "skills",
		"namespaces": []string{"shop"},
	}, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("skills policy status = %d, want 200", resp.StatusCode)
	}
	var policy policyResponse
	decodeJSON(t, resp, &policy)
	if policy.Profile != "skills" {
		t.Fatalf("profile = %q, want skills", policy.Profile)
	}
	if len(policy.Namespaces) != 1 || policy.Namespaces[0] != "*" {
		t.Fatalf("namespaces = %v, want [*]", policy.Namespaces)
	}
}
