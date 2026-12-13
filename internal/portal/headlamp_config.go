package portal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
	"sigs.k8s.io/yaml"
)

const (
	// headlampConfigInterval is how often the portal refreshes the sidecar
	// kubeconfig, so cluster registrations and validation results show up
	// without a portal restart.
	headlampConfigInterval = 30 * time.Second

	// headlampKubeconfigUser is the single kubeconfig user shared by every
	// context. The manage proxy replaces the token on each request, so the
	// value written here is never used to authenticate.
	headlampKubeconfigUser = "unused"
)

// buildHeadlampKubeconfig renders the token-free multi-context kubeconfig the
// Manage sidecar reads. Every Ready, enabled cluster gets a context whose
// server points at the gateway route for that cluster. Non-Ready and disabled
// clusters are omitted: the gateway would reject them anyway.
func buildHeadlampKubeconfig(clusters []store.Cluster, gatewayURL string) ([]byte, error) {
	gatewayURL = strings.TrimRight(strings.TrimSpace(gatewayURL), "/")
	parsed, err := url.Parse(gatewayURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("manage gateway URL is not a valid URL: %q", gatewayURL)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("manage gateway URL must use http or https: %q", gatewayURL)
	}

	kubeClusters := make([]map[string]any, 0, len(clusters))
	kubeContexts := make([]map[string]any, 0, len(clusters))
	currentContext := ""
	for _, cluster := range clusters {
		if cluster.Disabled || cluster.ValidationState != store.ValidationReady {
			continue
		}

		name := cluster.Name
		kubeClusters = append(kubeClusters, map[string]any{
			"name":    name,
			"cluster": map[string]any{"server": gatewayURL + "/" + name},
		})
		kubeContexts = append(kubeContexts, map[string]any{
			"name": name,
			"context": map[string]any{
				"cluster": name,
				"user":    headlampKubeconfigUser,
			},
		})
		if currentContext == "" {
			currentContext = name
		}
	}

	config := map[string]any{
		"apiVersion": "v1",
		"kind":       "Config",
		"clusters":   kubeClusters,
		"contexts":   kubeContexts,
		"users": []map[string]any{{
			"name": headlampKubeconfigUser,
			"user": map[string]any{"token": headlampKubeconfigUser},
		}},
		"current-context": currentContext,
	}
	return yaml.Marshal(config)
}

// writeHeadlampKubeconfig rebuilds the sidecar kubeconfig from the current
// cluster list and publishes it atomically.
func (s *Server) writeHeadlampKubeconfig(ctx context.Context) error {
	path := strings.TrimSpace(s.cfg.HeadlampKubeconfigPath)
	if path == "" {
		return errors.New("HEADLAMP_KUBECONFIG_PATH is required when Manage is enabled")
	}
	gatewayURL := strings.TrimSpace(s.cfg.ManageGatewayURL)
	if gatewayURL == "" {
		return errors.New("MANAGE_GATEWAY_URL is required when Manage is enabled")
	}

	clusters, err := s.db.ListClusters(ctx)
	if err != nil {
		return fmt.Errorf("list clusters: %w", err)
	}
	data, err := buildHeadlampKubeconfig(clusters, gatewayURL)
	if err != nil {
		return err
	}
	if err := writeHeadlampKubeconfigFile(path, data); err != nil {
		return fmt.Errorf("write headlamp kubeconfig: %w", err)
	}
	return nil
}

// writeHeadlampKubeconfigFile writes data to path through a temporary file in
// the same directory and renames it into place. The sidecar polls the file by
// SHA-256, so readers only ever see a complete version, and an identical
// rewrite is skipped to avoid a pointless Headlamp restart.
func writeHeadlampKubeconfigFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
		// MkdirAll applies the process umask, which may be stricter than 0755.
		if err := os.Chmod(dir, 0o755); err != nil {
			return fmt.Errorf("set directory permissions on %s: %w", dir, err)
		}
	} else if err != nil {
		return fmt.Errorf("stat directory %s: %w", dir, err)
	}

	if existing, err := os.ReadFile(path); err == nil {
		if bytes.Equal(existing, data) {
			return nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read existing %s: %w", path, err)
	}

	temp, err := os.CreateTemp(dir, ".kubeconfig-*")
	if err != nil {
		return fmt.Errorf("create temporary file in %s: %w", dir, err)
	}
	tempName := temp.Name()
	remove := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}

	if _, err := temp.Write(data); err != nil {
		remove()
		return fmt.Errorf("write temporary file %s: %w", tempName, err)
	}
	if err := temp.Chmod(0o644); err != nil {
		remove()
		return fmt.Errorf("set permissions on temporary file %s: %w", tempName, err)
	}
	if err := temp.Sync(); err != nil {
		remove()
		return fmt.Errorf("sync temporary file %s: %w", tempName, err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("close temporary file %s: %w", tempName, err)
	}
	if err := os.Rename(tempName, path); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("rename %s to %s: %w", tempName, path, err)
	}
	return nil
}

// StartHeadlampConfigLoop starts the sidecar kubeconfig writer for a
// Manage-enabled deployment. It writes once immediately and then refreshes on
// a fixed interval until ctx is canceled.
func (s *Server) StartHeadlampConfigLoop(ctx context.Context) {
	s.startHeadlampConfigLoop(ctx)
}

func (s *Server) startHeadlampConfigLoop(ctx context.Context) {
	s.runHeadlampConfigLoop(ctx, headlampConfigInterval)
}

// runHeadlampConfigLoop is startHeadlampConfigLoop with an injectable interval
// so tests can exercise the retry path without waiting 30 seconds.
func (s *Server) runHeadlampConfigLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if err := s.writeHeadlampKubeconfig(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.logger.Error("write headlamp kubeconfig failed; retrying on the next tick",
				"path", s.cfg.HeadlampKubeconfigPath, "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
