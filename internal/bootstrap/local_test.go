package bootstrap_test

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/bootstrap"
	"sigs.k8s.io/yaml"
)

func TestProfileRolesForPrefix(t *testing.T) {
	remote := bootstrap.ProfileRulesFor("")
	if !reflect.DeepEqual(remote, bootstrap.ProfileRules) {
		t.Fatal("ProfileRulesFor(\"\") must equal ProfileRules")
	}
	prefix := bootstrap.LocalRolePrefix("k8s-access")
	prefixed := bootstrap.ProfileRulesFor(prefix)
	if len(prefixed) != len(bootstrap.ProfileRules) {
		t.Fatalf("prefixed profiles = %d, want %d", len(prefixed), len(bootstrap.ProfileRules))
	}
	for suffix, want := range map[string]string{
		"read": "read", "write": "write", "execute": "execute",
		"log-search": "log-search", "baseline": "baseline", "cluster-admin": "cluster-admin",
	} {
		got, ok := prefixed[prefix+suffix]
		if !ok {
			t.Fatalf("missing prefixed profile %s", prefix+suffix)
		}
		base, ok := bootstrap.ProfileRules["k8s-access:"+want]
		if !ok || !reflect.DeepEqual(got, base) {
			t.Fatalf("rules for %s differ from the shared profile", prefix+suffix)
		}
	}
}

func TestProvisionerRulesForPrefixBindOnlyPrefixedRoles(t *testing.T) {
	prefix := bootstrap.LocalRolePrefix("my-release")
	rules := bootstrap.ProvisionerRulesFor(prefix)
	for _, rule := range rules {
		for _, name := range rule.ResourceNames {
			if !strings.HasPrefix(name, prefix) {
				t.Fatalf("provisioner rule names %q outside the local prefix", name)
			}
		}
	}
	remote := bootstrap.ProvisionerRulesFor("")
	for _, rule := range remote {
		if len(rule.ResourceNames) == 0 {
			continue
		}
		for _, name := range rule.ResourceNames {
			if strings.HasPrefix(name, "k8s-access:") {
				return
			}
		}
	}
	t.Fatal("remote provisioner rules no longer name the shared profile roles")
}

// TestChartLocalClusterRolesMatchGoRules pins the chart's rendered ClusterRole
// file to the Go bootstrap rules. The chart applies those roles to the host
// cluster, so drift would make the local cluster fail VerifyProfiles.
func TestChartLocalClusterRolesMatchGoRules(t *testing.T) {
	path := filepath.Join("..", "..", "charts", "k8s-access-platform", "files", "local-cluster-roles.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read chart roles file: %v", err)
	}
	rendered := strings.ReplaceAll(string(raw), "__PREFIX__", "k8s-access-local:")
	rendered = strings.ReplaceAll(rendered, "__OWNER__", "k8s-access")
	rendered = strings.ReplaceAll(rendered, "__OWNER_NAMESPACE__", "k8s-access")

	type role struct {
		Metadata struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Rules []bootstrap.PolicyRule `json:"rules"`
	}
	got := make(map[string][]bootstrap.PolicyRule)
	for _, doc := range strings.Split(rendered, "\n---\n") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		var parsed role
		if err := yaml.Unmarshal([]byte(doc), &parsed); err != nil {
			t.Fatalf("decode chart role: %v\n%s", err, doc)
		}
		if parsed.Metadata.Labels[bootstrap.LocalOwnerLabel] != "k8s-access" ||
			parsed.Metadata.Labels[bootstrap.LocalNamespaceLabel] != "k8s-access" {
			t.Fatalf("role %s is missing the local owner labels: %+v", parsed.Metadata.Name, parsed.Metadata.Labels)
		}
		got[parsed.Metadata.Name] = parsed.Rules
	}

	prefix := "k8s-access-local:"
	want := make(map[string][]bootstrap.PolicyRule)
	for name, rules := range bootstrap.ProfileRulesFor(prefix) {
		want[name] = rules
	}
	want[bootstrap.LocalProvisionerRole(prefix)] = bootstrap.ProvisionerRulesFor(prefix)
	want[bootstrap.LocalImpersonatorRole(prefix)] = bootstrap.ImpersonatorRulesFor(prefix)

	if len(got) != len(want) {
		t.Fatalf("chart roles = %d (%s), want %d (%s)", len(got), sortedRoleNames(got), len(want), sortedRoleNames(want))
	}
	for name, wantRules := range want {
		gotRules, ok := got[name]
		if !ok {
			t.Fatalf("chart file is missing role %s", name)
		}
		if !reflect.DeepEqual(gotRules, wantRules) {
			t.Fatalf("rules for %s differ from the Go rules:\ngot  %+v\nwant %+v", name, gotRules, wantRules)
		}
	}
}

func sortedRoleNames(roles map[string][]bootstrap.PolicyRule) []string {
	names := make([]string, 0, len(roles))
	for name := range roles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
