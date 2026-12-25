package portal

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/xinnj/k8s-access/internal/assistant"
	assistantprovider "github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/auth"
	"github.com/xinnj/k8s-access/internal/logsearch"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/transport"
)

// Server is the portal HTTP application.
type Server struct {
	db             *store.DB
	cfg            Config
	hasher         *auth.PasswordHasher
	limiter        *auth.LoginLimiter
	messageLimiter *auth.EventLimiter
	commandLimiter *auth.EventLimiter
	mux            *http.ServeMux
	now            func() time.Time

	oidcMu       sync.Mutex
	oidcProvider *oidc.Provider
	oidcVerifier *oidc.IDTokenVerifier

	cipher    *secret.Cipher
	endpoints transport.EndpointProvider
	cleaner   ClusterCleaner
	bootstrap BootstrapService
	logger    *slog.Logger

	assistantProviderFunc func(store.LLMSettings) (assistantprovider.Provider, error)
	assistantExecutor     assistant.Executor
	logBackends           LogBackendProvider
	logSourceFactory      func(ctx context.Context, cluster *store.Cluster, source store.LogSource) (logsearch.Source, error)
	runs                  *runRegistry
	manageTokens          *manageTokenCache
	manageProxy           *httputil.ReverseProxy
	manageStatus          *manageStatusCache
}

// New constructs the portal server. The caller is responsible for migrations and for
// calling BootstrapDefaultAdmin before serving.
func New(db *store.DB, cfg Config) *Server {
	return NewWithDependencies(db, cfg, Dependencies{})
}

// NewWithDependencies constructs the portal with optional cluster services.
func NewWithDependencies(db *store.DB, cfg Config, deps Dependencies) *Server {
	s := &Server{
		db:               db,
		cfg:              cfg,
		hasher:           auth.NewPasswordHasher(cfg.PasswordParams),
		limiter:          auth.NewLoginLimiter(cfg.LoginRateLimit, cfg.LoginRateWindow),
		messageLimiter:   auth.NewEventLimiter(assistantMessagesPerMinute, time.Minute),
		commandLimiter:   auth.NewEventLimiter(assistantCommandsPerMinute, time.Minute),
		mux:              http.NewServeMux(),
		now:              time.Now,
		cipher:           deps.Cipher,
		endpoints:        deps.Endpoints,
		cleaner:          deps.Cleaner,
		bootstrap:        deps.Bootstrap,
		logBackends:      deps.LogBackends,
		logSourceFactory: deps.LogSourceFactory,
		logger:           slog.Default(),
		runs:             newRunRegistry(),
		manageTokens:     newManageTokenCache(),
		manageStatus:     newManageStatusCache(),
	}
	if deps.AssistantProvider != nil {
		s.assistantProviderFunc = func(store.LLMSettings) (assistantprovider.Provider, error) {
			return deps.AssistantProvider, nil
		}
	}
	if deps.AssistantExecutor != nil {
		s.assistantExecutor = deps.AssistantExecutor
	} else if cfg.AssistantExecutorSocket != "" {
		s.assistantExecutor = assistant.NewSidecarExecutor(cfg.AssistantExecutorSocket)
	}
	if s.bootstrap == nil && deps.Endpoints != nil {
		s.bootstrap = &clusterBootstrapService{endpoints: deps.Endpoints}
	}
	// kubectl silently drops the Authorization header on a plain http server, so the chat
	// token never arrives and every typed command fails with an opaque 401. Say it once at
	// startup instead of leaving the operator to discover it from a command card.
	if parsed, err := url.Parse(cfg.AssistantGatewayURL); err == nil &&
		parsed.Scheme == "http" && parsed.Hostname() != "" && !isLoopback(parsed.Hostname()) {
		s.logger.Warn("ASSISTANT_GATEWAY_URL uses plain http; kubectl will not send the chat token, so commands will fail. Point it at the https gateway URL",
			"url", cfg.AssistantGatewayURL)
	}
	if cfg.ManageEnabled {
		if proxy, err := s.newManageReverseProxy(); err != nil {
			// LoadConfig rejects a bad HEADLAMP_URL, so this only happens when the
			// server is constructed directly. Keep the route but fail closed.
			s.logger.Error("manage proxy is disabled: invalid HEADLAMP_URL", "url", cfg.HeadlampURL, "error", err)
		} else {
			s.manageProxy = proxy
		}
	}
	s.routes()
	return s
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

// LocalClusterDescription is the default description of the local cluster.
const LocalClusterDescription = "The cluster where this platform is installed"

// BootstrapLocalCluster ensures the local cluster row exists when the chart enables
// it. It is idempotent: a restart keeps the disabled state and description an
// administrator set. A row named local with another access mode is a manual
// registration and is left alone.
func (s *Server) BootstrapLocalCluster(ctx context.Context) error {
	if !s.cfg.LocalClusterEnabled {
		return nil
	}
	cluster, err := s.db.EnsureLocalCluster(ctx, store.LocalClusterName, LocalClusterDescription)
	if err != nil {
		return err
	}
	if cluster.AccessMode != store.AccessModeLocal {
		s.logger.Warn("cluster named local is not managed by the chart; leaving it unchanged",
			"cluster_id", cluster.ID, "access_mode", cluster.AccessMode)
	}
	return nil
}

// BootstrapDefaultAdmin ensures there is an enabled local admin. It does nothing when
// an enabled admin already exists, so a restart does not reset a changed password.
func (s *Server) BootstrapDefaultAdmin(ctx context.Context) error {
	if s.cfg.DefaultAdminEmail == "" || s.cfg.DefaultAdminPassword == "" {
		return errors.New("default admin email and password are required")
	}

	users, err := s.db.ListUsers(ctx)
	if err != nil {
		return err
	}
	for _, user := range users {
		if user.Enabled && user.IsAdmin {
			return nil
		}
	}

	hash, err := s.hasher.Hash(s.cfg.DefaultAdminPassword)
	if err != nil {
		return err
	}

	existing, err := s.db.GetUserByEmail(ctx, s.cfg.DefaultAdminEmail)
	switch {
	case err == nil:
		if !existing.Enabled {
			if err := s.db.SetUserEnabled(ctx, existing.ID, true); err != nil {
				return err
			}
		}
		if !existing.IsAdmin {
			if err := s.db.SetUserAdmin(ctx, existing.ID, true); err != nil {
				return err
			}
		}
		return s.db.SetUserPasswordHash(ctx, existing.ID, &hash, true)
	case errors.Is(err, store.ErrNotFound):
		_, err := s.db.CreateUser(ctx, store.CreateUserParams{
			Email:              s.cfg.DefaultAdminEmail,
			DisplayName:        "Administrator",
			PasswordHash:       &hash,
			IsAdmin:            true,
			MustChangePassword: true,
		})
		return err
	default:
		return err
	}
}

func (s *Server) routes() {
	base := s.cfg.BasePath

	s.mux.HandleFunc("GET "+base+"/", s.handleSPA)
	s.mux.HandleFunc("GET "+base+"/login", s.handleLoginPage)
	s.mux.HandleFunc("POST "+base+"/auth/login", s.handleLogin)
	s.mux.HandleFunc("GET "+base+"/auth/oidc/start", s.handleOIDCStart)
	s.mux.HandleFunc("GET "+base+"/auth/callback", s.handleOIDCCallback)
	s.mux.Handle("POST "+base+"/auth/logout", s.requireAuth(s.handleLogout))
	s.mux.HandleFunc("GET "+base+"/auth/logout", s.handleBrowserLogout)
	s.mux.Handle("GET "+base+"/api/v1/me", s.requireAuth(s.handleMe))
	s.mux.Handle("POST "+base+"/api/v1/me/password", s.requireAuth(s.handleChangePassword))

	s.mux.Handle("GET "+base+"/api/v1/admin/users", s.requireAdmin(s.handleListUsers))
	s.mux.Handle("GET "+base+"/api/v1/admin/users/{id}/profile", s.requireAdmin(s.handleUserProfile))
	s.mux.Handle("POST "+base+"/api/v1/admin/users", s.requireAdmin(s.handleCreateUser))
	s.mux.Handle("PATCH "+base+"/api/v1/admin/users/{id}", s.requireAdmin(s.handlePatchUser))
	s.mux.Handle("POST "+base+"/api/v1/admin/users/{id}/password", s.requireAdmin(s.handleResetUserPassword))

	s.mux.Handle("GET "+base+"/api/v1/admin/clusters", s.requireAdmin(s.handleListClusters))
	s.mux.Handle("POST "+base+"/api/v1/admin/clusters", s.requireAdmin(s.handleCreateCluster))
	s.mux.Handle("GET "+base+"/api/v1/admin/clusters/{id}", s.requireAdmin(s.handleGetCluster))
	s.mux.Handle("PATCH "+base+"/api/v1/admin/clusters/{id}", s.requireAdmin(s.handleUpdateClusterDescription))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/clusters/{id}", s.requireAdmin(s.handleDeleteCluster))
	s.mux.Handle("POST "+base+"/api/v1/admin/clusters/{id}/disable", s.requireAdmin(s.handleDisableCluster))
	s.mux.Handle("POST "+base+"/api/v1/admin/clusters/{id}/enable", s.requireAdmin(s.handleEnableCluster))
	s.mux.Handle("PATCH "+base+"/api/v1/admin/clusters/{id}/connection", s.requireAdmin(s.handleUpdateClusterConnection))
	s.mux.Handle("GET "+base+"/api/v1/admin/clusters/{id}/bootstrap-script", s.requireAdmin(s.handleBootstrapScript))
	s.mux.Handle("POST "+base+"/api/v1/admin/clusters/{id}/bootstrap-result", s.requireAdmin(s.handleBootstrapResult))
	s.mux.Handle("GET "+base+"/api/v1/admin/clusters/{id}/rotate-script", s.requireAdmin(s.handleRotateScript))
	s.mux.Handle("GET "+base+"/api/v1/admin/clusters/{id}/cleanup-script", s.requireAdmin(s.handleCleanupScript))
	s.mux.Handle("GET "+base+"/api/v1/admin/clusters/{id}/log-source", s.requireAdmin(s.handleGetLogSource))
	s.mux.Handle("PUT "+base+"/api/v1/admin/clusters/{id}/log-source", s.requireAdmin(s.handlePutLogSource))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/clusters/{id}/log-source", s.requireAdmin(s.handleDeleteLogSource))
	s.mux.Handle("POST "+base+"/api/v1/admin/clusters/{id}/log-source/test", s.requireAdmin(s.handleTestLogSource))

	s.mux.Handle("GET "+base+"/api/v1/admin/policies", s.requireAdmin(s.handleListPolicies))
	s.mux.Handle("POST "+base+"/api/v1/admin/policies", s.requireAdmin(s.handlePutPolicy))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/policies/{id}", s.requireAdmin(s.handleDeletePolicy))

	s.mux.Handle("GET "+base+"/api/v1/me/access", s.requireAuth(s.handleAccess))
	s.mux.Handle("GET "+base+"/api/v1/me/manage/status", s.requireAuth(s.handleManageStatus))
	s.mux.Handle("POST "+base+"/api/v1/me/kubeconfigs", s.requireAuth(s.handleCreateKubeconfig))
	s.mux.Handle("GET "+base+"/api/v1/me/kubeconfigs/{id}/download", s.requireAuth(s.handleDownloadKubeconfig))
	s.mux.Handle("DELETE "+base+"/api/v1/me/kubeconfigs/{id}", s.requireAuth(s.handleDeleteKubeconfig))

	s.mux.Handle("GET "+base+"/api/v1/me/assistant/status", s.requireAuth(s.handleAssistantStatus))
	s.mux.Handle("GET "+base+"/api/v1/me/assistant/clusters", s.requireAuth(s.handleAssistantClusters))
	s.mux.Handle("GET "+base+"/api/v1/me/assistant/clusters/{id}/skills", s.requireAuth(s.handleUserClusterSkills))
	s.mux.Handle("GET "+base+"/api/v1/me/assistant/clusters/{id}/mcp-servers", s.requireAuth(s.handleUserClusterMCP))
	s.mux.Handle("GET "+base+"/api/v1/me/assistant/conversations", s.requireAuth(s.handleAssistantListConversations))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations", s.requireConsole(s.handleAssistantCreateConversation))
	s.mux.Handle("GET "+base+"/api/v1/me/assistant/conversations/{id}", s.requireAuth(s.handleAssistantGetConversation))
	s.mux.Handle("PATCH "+base+"/api/v1/me/assistant/conversations/{id}", s.requireAuth(s.handleAssistantUpdateConversation))
	s.mux.Handle("DELETE "+base+"/api/v1/me/assistant/conversations/{id}", s.requireAuth(s.handleAssistantDeleteConversation))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations/{id}/messages", s.requireAssistant(s.handleAssistantSendMessage))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations/{id}/predict", s.requireAssistant(s.handleAssistantPredict))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/console/messages", s.requireAuth(s.handleConsoleMessage))
	s.mux.Handle("GET "+base+"/api/v1/me/assistant/conversations/{id}/stream", s.requireAuth(s.handleAssistantStream))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations/{id}/tool-runs/{runID}/decision", s.requireAuth(s.handleAssistantDecision))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations/{id}/mcp-calls/{callID}/decision", s.requireAuth(s.handleAssistantMCPDecision))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations/{id}/questions/{toolCallID}/answer", s.requireAuth(s.handleAssistantQuestionAnswer))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations/{id}/tool-runs/{runID}/analyze", s.requireAuth(s.handleAssistantAnalyze))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations/{id}/stop", s.requireAuth(s.handleAssistantStop))
	s.mux.Handle("POST "+base+"/api/v1/me/assistant/conversations/{id}/rewind", s.requireAuth(s.handleAssistantRewind))

	s.mux.Handle("GET "+base+"/api/v1/admin/assistant/settings", s.requireAdmin(s.handleGetAssistantSettings))
	s.mux.Handle("PUT "+base+"/api/v1/admin/assistant/settings", s.requireAdmin(s.handlePutAssistantSettings))
	s.mux.Handle("POST "+base+"/api/v1/admin/assistant/test", s.requireAdmin(s.handleTestAssistantSettings))

	s.mux.Handle("GET "+base+"/api/v1/admin/skills", s.requireAdmin(s.handleListSkills))
	s.mux.Handle("POST "+base+"/api/v1/admin/skills", s.requireAdmin(s.handleCreateSkill))
	s.mux.Handle("GET "+base+"/api/v1/admin/skills/{id}", s.requireAdmin(s.handleGetSkill))
	s.mux.Handle("PUT "+base+"/api/v1/admin/skills/{id}", s.requireAdmin(s.handleReplaceSkill))
	s.mux.Handle("PUT "+base+"/api/v1/admin/skills/{id}/settings", s.requireAdmin(s.handlePutSkillSettings))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/skills/{id}", s.requireAdmin(s.handleDeleteSkill))
	s.mux.Handle("GET "+base+"/api/v1/admin/clusters/{id}/skills", s.requireAdmin(s.handleGetClusterSkills))
	s.mux.Handle("PUT "+base+"/api/v1/admin/clusters/{id}/skills", s.requireAdmin(s.handlePutClusterSkills))

	s.mux.Handle("GET "+base+"/api/v1/admin/mcp-servers", s.requireAdmin(s.handleListMCPServers))
	s.mux.Handle("POST "+base+"/api/v1/admin/mcp-servers", s.requireAdmin(s.handleCreateMCPServer))
	s.mux.Handle("POST "+base+"/api/v1/admin/mcp-servers/test", s.requireAdmin(s.handleTestMCPServer))
	s.mux.Handle("GET "+base+"/api/v1/admin/mcp-servers/{id}", s.requireAdmin(s.handleGetMCPServer))
	s.mux.Handle("PUT "+base+"/api/v1/admin/mcp-servers/{id}", s.requireAdmin(s.handleUpdateMCPServerConnection))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/mcp-servers/{id}", s.requireAdmin(s.handleDeleteMCPServer))
	s.mux.Handle("PUT "+base+"/api/v1/admin/mcp-servers/{id}/settings", s.requireAdmin(s.handlePutMCPServerSettings))
	s.mux.Handle("POST "+base+"/api/v1/admin/mcp-servers/{id}/refresh-tools", s.requireAdmin(s.handleRefreshMCPServerTools))
	s.mux.Handle("GET "+base+"/api/v1/admin/clusters/{id}/mcp-servers", s.requireAdmin(s.handleGetClusterMCPServers))
	s.mux.Handle("PUT "+base+"/api/v1/admin/clusters/{id}/mcp-servers", s.requireAdmin(s.handlePutClusterMCPServers))

	s.mux.Handle("GET "+base+"/api/v1/admin/assistant/debug", s.requireAdmin(s.handleGetAssistantDebugState))
	s.mux.Handle("PUT "+base+"/api/v1/admin/assistant/debug", s.requireAdmin(s.handleSetAssistantDebug))
	s.mux.Handle("GET "+base+"/api/v1/admin/assistant/debug/conversations", s.requireAdmin(s.handleListAssistantDebugConversations))
	s.mux.Handle("GET "+base+"/api/v1/admin/assistant/debug/runs", s.requireAdmin(s.handleListAssistantDebugRuns))
	s.mux.Handle("GET "+base+"/api/v1/admin/assistant/debug/runs/{runID}", s.requireAdmin(s.handleGetAssistantDebugRun))
	s.mux.Handle("GET "+base+"/api/v1/admin/assistant/debug/calls/{callID}", s.requireAdmin(s.handleGetAssistantDebugCall))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/assistant/debug/calls", s.requireAdmin(s.handleClearAssistantDebugCalls))

	s.mux.Handle("GET "+base+"/api/v1/admin/audit", s.requireAdmin(s.handleListAudit))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/audit", s.requireAdmin(s.handlePruneAudit))
	s.mux.Handle("GET "+base+"/api/v1/admin/retention", s.requireAdmin(s.handleGetRetentionSettings))
	s.mux.Handle("PUT "+base+"/api/v1/admin/retention", s.requireAdmin(s.handleUpdateRetentionSettings))

	s.mux.Handle("GET "+base+"/api/v1/admin/groups", s.requireAdmin(s.handleListGroups))
	s.mux.Handle("POST "+base+"/api/v1/admin/groups", s.requireAdmin(s.handleCreateGroup))
	s.mux.Handle("PATCH "+base+"/api/v1/admin/groups/{id}", s.requireAdmin(s.handleUpdateGroup))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/groups/{id}", s.requireAdmin(s.handleDeleteGroup))
	s.mux.Handle("GET "+base+"/api/v1/admin/groups/{id}/members", s.requireAdmin(s.handleListGroupMembers))
	s.mux.Handle("POST "+base+"/api/v1/admin/groups/{id}/members", s.requireAdmin(s.handleAddGroupMember))
	s.mux.Handle("DELETE "+base+"/api/v1/admin/groups/{id}/members/{userID}", s.requireAdmin(s.handleRemoveGroupMember))

	// The Manage proxy only exists on deployments that enable it. The SPA route
	// ("GET "+base+"/") owns the same prefix, so register each method explicitly
	// rather than a method-less subtree (which would make the mux patterns conflict).
	if s.cfg.ManageEnabled {
		manage := s.requireManage(s.handleManageProxy)
		for _, method := range []string{
			http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
			http.MethodPatch, http.MethodDelete, http.MethodOptions,
		} {
			s.mux.Handle(method+" "+base+managePathSuffix+"/", manage)
		}
	}
}
