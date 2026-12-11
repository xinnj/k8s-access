package bootstrap_test

import (
	"reflect"
	"testing"

	"github.com/xinnj/k8s-access/internal/bootstrap"
)

func TestLogSearchProfileRules(t *testing.T) {
	rules, ok := bootstrap.ProfileRules["k8s-access:log-search"]
	if !ok {
		t.Fatal("ProfileRules has no k8s-access:log-search entry")
	}
	want := []bootstrap.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}},
		{APIGroups: []string{""}, Resources: []string{"pods/log"}, Verbs: []string{"get"}},
	}
	if !reflect.DeepEqual(rules, want) {
		t.Fatalf("log-search rules = %+v, want %+v", rules, want)
	}

	hashes := bootstrap.ExpectedRulesHashes()
	hash, ok := hashes["k8s-access:log-search"]
	if !ok {
		t.Fatal("ExpectedRulesHashes has no k8s-access:log-search entry")
	}
	if wantHash := bootstrap.RulesHash(rules); hash != wantHash {
		t.Fatalf("log-search hash = %q, want %q", hash, wantHash)
	}
}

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
