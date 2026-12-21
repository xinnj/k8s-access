package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/xinnj/k8s-access/internal/gateway"
	"github.com/xinnj/k8s-access/internal/portal"
	"github.com/xinnj/k8s-access/internal/reconciler"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/transport"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "k8s-access:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string) error {
	if len(args) == 0 {
		return errors.New("usage: k8s-access migrate|serve|gateway")
	}

	switch args[0] {
	case "migrate":
		return runMigrate(ctx, getenv)
	case "serve":
		return runServe(ctx, getenv)
	case "gateway":
		return runGateway(ctx, getenv)
	default:
		return fmt.Errorf("unknown command %q (usage: k8s-access migrate|serve|gateway)", args[0])
	}
}

func runMigrate(ctx context.Context, getenv func(string) string) error {
	dsn := portal.DatabaseURL(getenv)
	if dsn == "" {
		return errors.New("DATABASE_URL or PGHOST/PGDATABASE is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	db, err := store.Open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	if err := db.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	fmt.Fprintln(os.Stderr, "migrations applied")
	return nil
}

func runServe(ctx context.Context, getenv func(string) string) error {
	cfg, err := portal.LoadConfig(getenv)
	if err != nil {
		return err
	}

	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	if err := db.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if len(cfg.EncryptionKey) != 32 {
		return errors.New("K8S_ACCESS_ENCRYPTION_KEY is required")
	}
	cipher, err := secret.NewCipher(cfg.EncryptionKey)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	go portal.RunRetention(ctx, db, logger)

	transportOpts := transport.DefaultOptions()
	transportOpts.Logger = logger
	if path := getenv("WSTUNNEL_PATH"); path != "" {
		transportOpts.WstunnelPath = path
	}
	if dest := getenv("TRANSPORT_DEST"); dest != "" {
		transportOpts.Dest = dest
	}
	transportOpts.LocalCAFile = getenv("LOCAL_CLUSTER_CA_FILE")
	localNaming := localNamingFromEnv(getenv)
	manager := transport.NewManager(db, cipher, transportOpts)
	defer manager.Close()

	factory := reconciler.NewBackendFactory(db, cipher, manager)
	factory.ConfigureLocal(getenv("LOCAL_CLUSTER_TOKEN_FILE"), localNaming)
	reconcilerWorker := reconciler.New(db, factory, reconciler.Options{Logger: logger, Local: localNaming})

	server := portal.NewWithDependencies(db, cfg, portal.Dependencies{
		Cipher:      cipher,
		Endpoints:   manager,
		Cleaner:     reconcilerWorker,
		LogBackends: factory,
	})
	if err := server.BootstrapDefaultAdmin(ctx); err != nil {
		return fmt.Errorf("bootstrap default admin: %w", err)
	}
	// Seed the local cluster before the transport manager and reconciler start:
	// on a fresh install their first pass would otherwise run before the row
	// exists and miss the insert notification.
	if err := server.BootstrapLocalCluster(ctx); err != nil {
		return fmt.Errorf("bootstrap local cluster: %w", err)
	}
	go func() {
		if err := manager.Run(ctx); err != nil {
			logger.Error("transport manager stopped", "error", err)
		}
	}()
	go func() {
		if err := reconcilerWorker.Run(ctx); err != nil {
			logger.Error("RBAC reconciler stopped", "error", err)
		}
	}()
	if cfg.ManageEnabled {
		go server.StartHeadlampConfigLoop(ctx)
	}
	if _, err := db.MarkRunningToolRunsInterrupted(ctx); err != nil {
		logger.Warn("mark interrupted assistant runs failed", "error", err)
	}
	if _, err := db.MarkRunningLogSearchesInterrupted(ctx); err != nil {
		logger.Warn("mark interrupted log searches failed", "error", err)
	}
	if _, err := db.MarkRunningMCPCallsInterrupted(ctx); err != nil {
		logger.Warn("mark interrupted MCP calls failed", "error", err)
	}

	addr := getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.ListenAndServe()
	}()
	fmt.Fprintf(os.Stderr, "listening on %s%s\n", addr, cfg.BasePath)

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)
	}
}

func runGateway(ctx context.Context, getenv func(string) string) error {
	dsn := portal.DatabaseURL(getenv)
	if dsn == "" {
		return errors.New("DATABASE_URL or PGHOST/PGDATABASE is required")
	}
	key, err := encryptionKey(getenv("K8S_ACCESS_ENCRYPTION_KEY"))
	if err != nil {
		return err
	}
	cipher, err := secret.NewCipher(key)
	if err != nil {
		return err
	}

	db, err := store.Open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	opts := transport.DefaultOptions()
	opts.Logger = logger
	if path := getenv("WSTUNNEL_PATH"); path != "" {
		opts.WstunnelPath = path
	}
	if dest := getenv("TRANSPORT_DEST"); dest != "" {
		opts.Dest = dest
	}
	opts.LocalCAFile = getenv("LOCAL_CLUSTER_CA_FILE")
	manager := transport.NewManager(db, cipher, opts)
	defer manager.Close()
	go func() {
		if err := manager.Run(ctx); err != nil {
			logger.Error("transport manager stopped", "error", err)
		}
	}()

	basePath := getenv("BASE_PATH")
	if basePath == "" {
		basePath = "/k8s-access"
	}
	server := gateway.New(db, cipher, manager, gateway.Config{
		BasePath:       basePath,
		LocalTokenFile: getenv("LOCAL_CLUSTER_GATEWAY_TOKEN_FILE"),
	}, logger)
	go func() {
		if err := server.Run(ctx); err != nil {
			logger.Error("gateway cache stopped", "error", err)
		}
	}()

	addr := getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.ListenAndServe()
	}()
	fmt.Fprintf(os.Stderr, "gateway listening on %s%s/c/<cluster>\n", addr, basePath)

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("gateway: %w", err)
	}
}

func encryptionKey(value string) ([]byte, error) {
	if value == "" {
		return nil, errors.New("K8S_ACCESS_ENCRYPTION_KEY is required")
	}
	key, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("K8S_ACCESS_ENCRYPTION_KEY is not valid base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("K8S_ACCESS_ENCRYPTION_KEY must decode to 32 bytes, got %d", len(key))
	}
	return key, nil
}

// localNamingFromEnv builds the local-cluster object names from the chart env.
// Without a role prefix the local cluster has no naming and cannot reconcile.
func localNamingFromEnv(getenv func(string) string) reconciler.LocalNaming {
	prefix := getenv("LOCAL_CLUSTER_ROLE_PREFIX")
	if prefix == "" {
		return reconciler.LocalNaming{}
	}
	fullname := getenv("LOCAL_CLUSTER_OWNER")
	return reconciler.LocalNaming{
		RolePrefix:    prefix,
		BindingPrefix: getenv("LOCAL_CLUSTER_BINDING_PREFIX"),
		Owner:         fullname,
		Namespace:     getenv("LOCAL_CLUSTER_SA_NAMESPACE"),
	}
}
