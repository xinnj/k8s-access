package bootstrap_test

import (
	"testing"

	"github.com/xinnj/k8s-access/internal/bootstrap"
)

func TestExecuteProfileListsSecrets(t *testing.T) {
	var found []bootstrap.PolicyRule
	for _, rule := range bootstrap.ProfileRules["k8s-access:execute"] {
		for _, resource := range rule.Resources {
			if resource == "secrets" {
				found = append(found, rule)
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("execute secrets rules = %d, want 1", len(found))
	}
	rule := found[0]
	if len(rule.APIGroups) != 1 || rule.APIGroups[0] != "" {
		t.Errorf("apiGroups = %v, want [\"\"]", rule.APIGroups)
	}
	if len(rule.Resources) != 1 || rule.Resources[0] != "secrets" {
		t.Errorf("resources = %v, want [secrets]", rule.Resources)
	}
	if len(rule.Verbs) != 1 || rule.Verbs[0] != "list" {
		t.Errorf("verbs = %v, want [list]", rule.Verbs)
	}
}

func TestReadProfileDeniesSecrets(t *testing.T) {
	for _, rule := range bootstrap.ProfileRules["k8s-access:read"] {
		for _, resource := range rule.Resources {
			if resource == "secrets" {
				t.Fatalf("read profile has a secrets rule: %+v", rule)
			}
		}
	}
}

func TestWriteProfileKeepsSecretAccess(t *testing.T) {
	var verbs []string
	for _, rule := range bootstrap.ProfileRules["k8s-access:write"] {
		if len(rule.Resources) == 1 && rule.Resources[0] == "secrets" {
			verbs = rule.Verbs
		}
	}
	for _, want := range []string{"get", "list", "watch"} {
		found := false
		for _, verb := range verbs {
			if verb == want {
				found = true
			}
		}
		if !found {
			t.Errorf("write profile secrets verbs = %v, missing %q", verbs, want)
		}
	}
}
