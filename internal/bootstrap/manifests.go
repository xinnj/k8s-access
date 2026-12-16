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

	// LogReaderRole is the namespaced Role that lets the provisioner reach the
	// conventional Elasticsearch or VictoriaLogs service through the API server proxy.
	LogReaderRole      = "k8s-access:log-reader"
	LogReaderNamespace = "logging"
	// LogReaderServiceProxy and LogReaderVictoriaLogsServiceProxy are the RBAC
	// resource names of a service-proxy request. The API server names it
	// "service:port", not the bare Service.
	LogReaderServiceProxy             = "elasticsearch:9200"
	LogReaderVictoriaLogsServiceProxy = "vlsingle-victoria-logs:9428"
)

// Manifests returns the complete, deterministic bootstrap YAML. The last two
// documents are the log-reader Role and RoleBinding; the generated script
// applies those only when the logging namespace exists.
func Manifests() (string, error) {
	core, reader, err := manifestParts()
	if err != nil {
		return "", err
	}
	return core + "---\n" + reader, nil
}

// manifestParts returns the unconditional bootstrap YAML and the log-reader
// YAML as separate documents so the script can guard the latter.
func manifestParts() (string, string, error) {
	core, err := coreManifests()
	if err != nil {
		return "", "", err
	}
	reader, err := logReaderManifests()
	if err != nil {
		return "", "", err
	}
	return core, reader, nil
}

func coreManifests() (string, error) {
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

// logReaderManifests returns the Role and RoleBinding for the conventional
// Elasticsearch or VictoriaLogs locations. Clusters that keep their log store
// elsewhere get the generated manifest from the admin UI instead.
func logReaderManifests() (string, error) {
	var documents []string
	add := func(object any) error {
		encoded, err := yaml.Marshal(object)
		if err != nil {
			return err
		}
		documents = append(documents, strings.TrimRight(string(encoded), "\n"))
		return nil
	}

	labels := map[string]string{"app.kubernetes.io/managed-by": "k8s-access"}
	metadata := map[string]any{
		"name":      LogReaderRole,
		"namespace": LogReaderNamespace,
		"labels":    labels,
	}
	if err := add(map[string]any{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "Role",
		"metadata":   metadata,
		"rules": []PolicyRule{{
			APIGroups:     []string{""},
			Resources:     []string{"services/proxy"},
			ResourceNames: []string{LogReaderServiceProxy, LogReaderVictoriaLogsServiceProxy},
			Verbs:         []string{"get", "create"},
		}},
	}); err != nil {
		return "", err
	}
	if err := add(map[string]any{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "RoleBinding",
		"metadata":   metadata,
		"roleRef": map[string]any{
			"apiGroup": "rbac.authorization.k8s.io",
			"kind":     "Role",
			"name":     LogReaderRole,
		},
		"subjects": []map[string]any{{
			"kind":      "ServiceAccount",
			"name":      ProvisionerServiceAccount,
			"namespace": Namespace,
		}},
	}); err != nil {
		return "", err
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
