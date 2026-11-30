package portal

import (
	"encoding/base64"
	"errors"
	"strings"

	"sigs.k8s.io/yaml"
)

// BuildKubeconfig creates a kubeconfig that points at the platform gateway.
func BuildKubeconfig(clusterName, serverURL, userName, token string, caPEM []byte) ([]byte, error) {
	clusterName = strings.TrimSpace(clusterName)
	serverURL = strings.TrimRight(strings.TrimSpace(serverURL), "/")
	userName = strings.TrimSpace(userName)
	if clusterName == "" || serverURL == "" || userName == "" || token == "" {
		return nil, errors.New("cluster name, server URL, user name and token are required")
	}

	cluster := map[string]any{"server": serverURL}
	if len(caPEM) > 0 {
		cluster["certificate-authority-data"] = base64.StdEncoding.EncodeToString(caPEM)
	}
	config := map[string]any{
		"apiVersion": "v1",
		"kind":       "Config",
		"clusters": []map[string]any{{
			"name":    clusterName,
			"cluster": cluster,
		}},
		"users": []map[string]any{{
			"name": userName,
			"user": map[string]any{"token": token},
		}},
		"contexts": []map[string]any{{
			"name": clusterName,
			"context": map[string]any{
				"cluster": clusterName,
				"user":    userName,
			},
		}},
		"current-context": clusterName,
	}
	return yaml.Marshal(config)
}
