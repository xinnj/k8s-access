package portal

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant"
	assistantprovider "github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/logsearch"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/transport"
)

// ClusterCleaner removes managed RBAC before a cluster row is deleted.
type ClusterCleaner interface {
	CleanupCluster(ctx context.Context, id uuid.UUID) error
}

// BootstrapService validates a parsed bootstrap result against a cluster.
type BootstrapService interface {
	Validate(ctx context.Context, cluster *store.Cluster, result *bootstrap.Result) (*bootstrap.Credentials, error)
}

// Dependencies are optional services injected into the portal server.
type Dependencies struct {
	Cipher    *secret.Cipher
	Endpoints transport.EndpointProvider
	Cleaner   ClusterCleaner
	Bootstrap BootstrapService

	// AssistantProvider overrides the provider built from settings. Tests inject a
	// fake here; production leaves it nil.
	AssistantProvider assistantprovider.Provider
	// AssistantExecutor overrides the sidecar executor. Tests inject a fake here.
	AssistantExecutor assistant.Executor
	// LogBackends builds the provisioner-authenticated kube-api client used by the
	// log-search service proxy. Production injects the reconciler factory.
	LogBackends LogBackendProvider
	// LogSourceFactory overrides the log-search adapter. Tests inject a fake here;
	// production leaves it nil so the real Elasticsearch adapter is built.
	LogSourceFactory func(ctx context.Context, cluster *store.Cluster, source store.LogSource) (logsearch.Source, error)
}

// clusterBootstrapService is the production bootstrap validator.
type clusterBootstrapService struct {
	endpoints transport.EndpointProvider
}

func (s *clusterBootstrapService) Validate(ctx context.Context, cluster *store.Cluster, result *bootstrap.Result) (*bootstrap.Credentials, error) {
	if result == nil {
		return nil, errors.New("bootstrap result is missing")
	}
	script, err := bootstrap.GenerateScript(cluster.Name)
	if err != nil {
		return nil, err
	}
	connection := bootstrap.Connection{CAPEM: []byte(result.CAPEM)}
	switch cluster.AccessMode {
	case store.AccessModeDirect:
		if cluster.DirectURL == nil || *cluster.DirectURL == "" {
			return nil, errors.New("cluster has no direct URL")
		}
		directURL, err := bootstrap.NormalizeServerURL(*cluster.DirectURL)
		if err != nil {
			return nil, err
		}
		connection.BaseURL = directURL
		if cluster.TLSServerName != nil {
			serverName, err := bootstrap.NormalizeTLSServerName(*cluster.TLSServerName)
			if err != nil {
				return nil, err
			}
			connection.ServerName = serverName
		}
	case store.AccessModeTunnel:
		if s.endpoints == nil {
			return nil, errors.New("transport manager is not configured")
		}
		endpoint, ok := s.endpoints.Endpoint(cluster.ID)
		if !ok {
			return nil, errors.New("cluster transport is not ready")
		}
		connection.BaseURL = endpoint.URL
		connection.ServerName = "kubernetes.default.svc"
	default:
		return nil, errors.New("unsupported cluster access mode")
	}
	validator, err := bootstrap.NewValidator(connection)
	if err != nil {
		return nil, err
	}
	return validator.Validate(ctx, cluster.Name, script.Hash, result)
}
