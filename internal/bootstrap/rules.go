// Package bootstrap generates the backend bootstrap script and validates its result.
package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// RulesHashAnnotation marks a profile ClusterRole with the hash of its rules.
const RulesHashAnnotation = "k8s-access.io/rules-hash"

// Local cluster isolation. The host cluster may already be bootstrapped by another
// k8s-access platform, which owns the shared k8s-access:* names and the
// app.kubernetes.io/managed-by=k8s-access label. A local cluster therefore uses
// names derived from the release fullname and its own label value, so the two
// platforms never list, prune or bind each other's objects.
const (
	// LocalManagedBy is the app.kubernetes.io/managed-by value on local-cluster
	// bindings. The remote value is "k8s-access".
	LocalManagedBy = "k8s-access-local"
	// LocalOwnerLabel pins a local object to one installation: the Helm release
	// fullname. LocalNamespaceLabel pairs with it because two installs with the
	// same release name in different namespaces are different installations.
	// Both values are legal Kubernetes label values (no slash).
	LocalOwnerLabel     = "k8s-access.io/local-owner"
	LocalNamespaceLabel = "k8s-access.io/local-namespace"
)

// PolicyRule mirrors an RBAC policy rule. The field order is the canonical JSON
// order used for rules hashes.
type PolicyRule struct {
	APIGroups       []string `json:"apiGroups,omitempty"`
	Resources       []string `json:"resources,omitempty"`
	ResourceNames   []string `json:"resourceNames,omitempty"`
	Verbs           []string `json:"verbs"`
	NonResourceURLs []string `json:"nonResourceURLs,omitempty"`
}

var readRules = []PolicyRule{
	{
		APIGroups: []string{""},
		Resources: []string{
			"pods", "pods/log", "services", "endpoints", "configmaps", "events",
			"namespaces", "persistentvolumeclaims", "replicationcontrollers",
			"serviceaccounts",
		},
		Verbs: []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"apps"},
		Resources: []string{"deployments", "statefulsets", "daemonsets", "replicasets"},
		Verbs:     []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"batch"},
		Resources: []string{"jobs", "cronjobs"},
		Verbs:     []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"networking.k8s.io"},
		Resources: []string{"ingresses", "networkpolicies"},
		Verbs:     []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"discovery.k8s.io"},
		Resources: []string{"endpointslices"},
		Verbs:     []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"autoscaling"},
		Resources: []string{"horizontalpodautoscalers"},
		Verbs:     []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"policy"},
		Resources: []string{"poddisruptionbudgets"},
		Verbs:     []string{"get", "list", "watch"},
	},
}

var writeRules = append(append([]PolicyRule{}, readRules...),
	PolicyRule{
		APIGroups: []string{""},
		Resources: []string{"secrets"},
		Verbs:     []string{"get", "list", "watch"},
	},
	PolicyRule{
		APIGroups: []string{""},
		Resources: []string{
			"pods", "services", "endpoints", "configmaps", "events",
			"persistentvolumeclaims", "replicationcontrollers", "serviceaccounts", "secrets",
		},
		Verbs: []string{"create", "update", "patch", "delete", "deletecollection"},
	},
	PolicyRule{
		APIGroups: []string{"apps"},
		Resources: []string{"deployments", "statefulsets", "daemonsets", "replicasets"},
		Verbs:     []string{"create", "update", "patch", "delete", "deletecollection"},
	},
	PolicyRule{
		APIGroups: []string{"batch"},
		Resources: []string{"jobs", "cronjobs"},
		Verbs:     []string{"create", "update", "patch", "delete", "deletecollection"},
	},
	PolicyRule{
		APIGroups: []string{"networking.k8s.io"},
		Resources: []string{"ingresses", "networkpolicies"},
		Verbs:     []string{"create", "update", "patch", "delete", "deletecollection"},
	},
	PolicyRule{
		APIGroups: []string{"autoscaling"},
		Resources: []string{"horizontalpodautoscalers"},
		Verbs:     []string{"create", "update", "patch", "delete", "deletecollection"},
	},
	PolicyRule{
		APIGroups: []string{"policy"},
		Resources: []string{"poddisruptionbudgets"},
		Verbs:     []string{"create", "update", "patch", "delete", "deletecollection"},
	},
)

var execRule = PolicyRule{
	APIGroups: []string{""},
	Resources: []string{"pods/exec", "pods/attach", "pods/portforward"},
	Verbs:     []string{"create", "get"},
}

var secretsListRule = PolicyRule{
	APIGroups: []string{""},
	Resources: []string{"secrets"},
	Verbs:     []string{"list"},
}

var executeRules = append(append([]PolicyRule{}, readRules...), secretsListRule, execRule)

var logSearchRules = []PolicyRule{
	{
		APIGroups: []string{""},
		Resources: []string{"pods"},
		Verbs:     []string{"get", "list"},
	},
	{
		APIGroups: []string{""},
		Resources: []string{"pods/log"},
		Verbs:     []string{"get"},
	},
}

var baselineRules = []PolicyRule{
	{
		APIGroups: []string{""},
		Resources: []string{"namespaces"},
		Verbs:     []string{"get", "list"},
	},
	{
		APIGroups: []string{"authorization.k8s.io"},
		Resources: []string{"selfsubjectaccessreviews"},
		Verbs:     []string{"create"},
	},
}

var clusterAdminRules = []PolicyRule{
	{
		APIGroups: []string{"*"},
		Resources: []string{"*"},
		Verbs:     []string{"*"},
	},
	{
		NonResourceURLs: []string{"*"},
		Verbs:           []string{"*"},
	},
}

var provisionerRules = []PolicyRule{
	{
		APIGroups: []string{""},
		Resources: []string{"namespaces"},
		Verbs:     []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"rbac.authorization.k8s.io"},
		Resources: []string{"rolebindings", "clusterrolebindings"},
		Verbs:     []string{"get", "list", "watch", "create", "update", "patch", "delete"},
	},
	{
		APIGroups:     []string{"rbac.authorization.k8s.io"},
		Resources:     []string{"clusterroles"},
		ResourceNames: profileRoleNames(),
		Verbs:         []string{"get"},
	},
	{
		APIGroups:     []string{"rbac.authorization.k8s.io"},
		Resources:     []string{"clusterroles"},
		ResourceNames: profileRoleNames(),
		Verbs:         []string{"bind"},
	},
}

var impersonatorRules = []PolicyRule{
	{
		APIGroups: []string{""},
		Resources: []string{"users", "groups", "serviceaccounts"},
		Verbs:     []string{"impersonate"},
	},
}

// ProfileRules are the six roles created by the bootstrap. The map keys are the
// actual ClusterRole names.
var ProfileRules = map[string][]PolicyRule{
	"k8s-access:read":          readRules,
	"k8s-access:write":         writeRules,
	"k8s-access:execute":       executeRules,
	"k8s-access:log-search":    logSearchRules,
	"k8s-access:baseline":      baselineRules,
	"k8s-access:cluster-admin": clusterAdminRules,
}

// RulesHash returns the canonical SHA-256 hash of a rule list.
func RulesHash(rules []PolicyRule) string {
	encoded, _ := json.Marshal(rules)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// ExpectedRulesHashes returns the hash each profile ClusterRole must carry.
func ExpectedRulesHashes() map[string]string {
	hashes := make(map[string]string, len(ProfileRules))
	for name, rules := range ProfileRules {
		hashes[name] = RulesHash(rules)
	}
	return hashes
}

func profileRoleNames() []string {
	return []string{
		"k8s-access:read",
		"k8s-access:write",
		"k8s-access:execute",
		"k8s-access:log-search",
		"k8s-access:baseline",
		"k8s-access:cluster-admin",
	}
}

// profileSuffixes are the profile names without the "k8s-access:" prefix.
var profileSuffixes = []string{"read", "write", "execute", "log-search", "baseline", "cluster-admin"}

// LocalRolePrefix returns the ClusterRole name prefix for a local cluster
// installed under the given Helm fullname, for example "k8s-access-local:".
func LocalRolePrefix(fullname string) string {
	return fullname + "-local:"
}

// ProfileRoleNamesFor returns the profile ClusterRole names for a role prefix.
// An empty prefix uses the shared remote names.
func ProfileRoleNamesFor(prefix string) []string {
	if prefix == "" {
		return profileRoleNames()
	}
	names := make([]string, 0, len(profileSuffixes))
	for _, suffix := range profileSuffixes {
		names = append(names, prefix+suffix)
	}
	return names
}

// ProfileRulesFor returns the profile rules keyed by the actual ClusterRole name
// under the given prefix. An empty prefix returns ProfileRules.
func ProfileRulesFor(prefix string) map[string][]PolicyRule {
	if prefix == "" {
		return ProfileRules
	}
	base := map[string][]PolicyRule{
		"read":          readRules,
		"write":         writeRules,
		"execute":       executeRules,
		"log-search":    logSearchRules,
		"baseline":      baselineRules,
		"cluster-admin": clusterAdminRules,
	}
	rules := make(map[string][]PolicyRule, len(base))
	for suffix, rule := range base {
		rules[prefix+suffix] = rule
	}
	return rules
}

// ProvisionerRulesFor returns the provisioner rules for a role prefix. The remote
// rules name the shared profile roles; a prefixed set names the prefixed roles.
func ProvisionerRulesFor(prefix string) []PolicyRule {
	if prefix == "" {
		return provisionerRules
	}
	names := ProfileRoleNamesFor(prefix)
	return []PolicyRule{
		{
			APIGroups: []string{""},
			Resources: []string{"namespaces"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{
			APIGroups: []string{"rbac.authorization.k8s.io"},
			Resources: []string{"rolebindings", "clusterrolebindings"},
			Verbs:     []string{"get", "list", "watch", "create", "update", "patch", "delete"},
		},
		{
			APIGroups:     []string{"rbac.authorization.k8s.io"},
			Resources:     []string{"clusterroles"},
			ResourceNames: names,
			Verbs:         []string{"get"},
		},
		{
			APIGroups:     []string{"rbac.authorization.k8s.io"},
			Resources:     []string{"clusterroles"},
			ResourceNames: names,
			Verbs:         []string{"bind"},
		},
	}
}

// ImpersonatorRulesFor returns the impersonator rules for a role prefix. The
// rules are the same for remote and local clusters.
func ImpersonatorRulesFor(prefix string) []PolicyRule {
	return impersonatorRules
}

// LocalProvisionerRole, LocalImpersonatorRole and LocalLogReaderRole return the
// host-cluster names for a role prefix.
func LocalProvisionerRole(prefix string) string  { return prefix + "provisioner" }
func LocalImpersonatorRole(prefix string) string { return prefix + "impersonator" }
func LocalLogReaderRole(prefix string) string    { return prefix + "log-reader" }

// legacyProfileRoleNames are ClusterRoles created by earlier releases and no
// longer part of the active profile set. Cleanup scripts must still remove them.
func legacyProfileRoleNames() []string {
	return []string{"k8s-access:execute-cluster"}
}
