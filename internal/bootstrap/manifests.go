package bootstrap

import (
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

const (
	// Namespace is where the bootstrap objects live.
	Namespace = "kube-system"

	ProvisionerServiceAccount  = "k8s-access-provisioner"
	ImpersonatorServiceAccount = "k8s-access-impersonator"
	ProvisionerTokenSecret     = "k8s-access-provisioner-token"
	ImpersonatorTokenSecret    = "k8s-access-impersonator-token"

	ProvisionerRole  = "k8s-access:provisioner"
	ImpersonatorRole = "k8s-access:impersonator"
)

// Manifests returns the complete, deterministic bootstrap YAML.
func Manifests() (string, error) {
	var documents []string
	add := func(object any) error {
		encoded, err := yaml.Marshal(object)
		if err != nil {
			return err
		}
		documents = append(documents, strings.TrimRight(string(encoded), "\n"))
		return nil
	}

	for _, name := range []string{ProvisionerServiceAccount, ImpersonatorServiceAccount} {
		if err := add(map[string]any{
			"apiVersion": "v1",
			"kind":       "ServiceAccount",
			"metadata": map[string]any{
				"name":      name,
				"namespace": Namespace,
			},
		}); err != nil {
			return "", err
		}
	}

	for _, secret := range []struct {
		name string
		sa   string
	}{
		{ProvisionerTokenSecret, ProvisionerServiceAccount},
		{ImpersonatorTokenSecret, ImpersonatorServiceAccount},
	} {
		if err := add(map[string]any{
			"apiVersion": "v1",
			"kind":       "Secret",
			"metadata": map[string]any{
				"name":      secret.name,
				"namespace": Namespace,
				"annotations": map[string]string{
					"kubernetes.io/service-account.name": secret.sa,
				},
			},
			"type": "kubernetes.io/service-account-token",
		}); err != nil {
			return "", err
		}
	}

	profileNames := profileRoleNames()
	sort.Strings(profileNames)
	for _, name := range profileNames {
		if err := add(clusterRole(name, ProfileRules[name], true)); err != nil {
			return "", err
		}
	}
	if err := add(clusterRole(ProvisionerRole, provisionerRules, false)); err != nil {
		return "", err
	}
	if err := add(clusterRole(ImpersonatorRole, impersonatorRules, false)); err != nil {
		return "", err
	}

	for _, binding := range []struct {
		name string
		role string
		sa   string
	}{
		{"k8s-access-provisioner", ProvisionerRole, ProvisionerServiceAccount},
		{"k8s-access-impersonator", ImpersonatorRole, ImpersonatorServiceAccount},
	} {
		if err := add(map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "ClusterRoleBinding",
			"metadata": map[string]any{
				"name": binding.name,
			},
			"roleRef": map[string]any{
				"apiGroup": "rbac.authorization.k8s.io",
				"kind":     "ClusterRole",
				"name":     binding.role,
			},
			"subjects": []map[string]any{{
				"kind":      "ServiceAccount",
				"name":      binding.sa,
				"namespace": Namespace,
			}},
		}); err != nil {
			return "", err
		}
	}

	return strings.Join(documents, "\n---\n") + "\n", nil
}

func clusterRole(name string, rules []PolicyRule, annotate bool) map[string]any {
	metadata := map[string]any{"name": name}
	if annotate {
		metadata["annotations"] = map[string]string{
			RulesHashAnnotation: RulesHash(rules),
		}
	}
	return map[string]any{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "ClusterRole",
		"metadata":   metadata,
		"rules":      rules,
	}
}
