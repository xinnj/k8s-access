// Command k8s-executor is the assistant executor sidecar. It runs kubectl and helm as
// child processes and streams their output over a unix socket.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/xinnj/k8s-access/internal/executor"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := executor.Config{
		SocketPath:     env("EXECUTOR_SOCKET", "/var/run/k8s-access-executor/executor.sock"),
		KubectlPath:    env("KUBECTL_PATH", "/usr/local/bin/kubectl"),
		HelmPath:       env("HELM_PATH", "/usr/local/bin/helm"),
		MaxOutputBytes: 1 << 20,
	}
	if value := os.Getenv("EXECUTOR_MAX_OUTPUT_BYTES"); value != "" {
		if parsed, err := strconv.ParseInt(value, 10, 64); err == nil && parsed > 0 {
			cfg.MaxOutputBytes = parsed
		}
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	server := executor.NewServer(cfg)
	logger.Info("executor listening", "socket", cfg.SocketPath)
	if err := server.Serve(ctx); err != nil {
		logger.Error("executor stopped", "error", err)
		os.Exit(1)
	}
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
