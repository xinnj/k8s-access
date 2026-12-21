// Package transport owns the per-cluster data path. In tunnel mode it supervises
// wstunnel client subprocesses on loopback; in direct mode it supplies verified TLS
// settings for the backend API URL.
package transport

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
)

const (
	defaultDest         = "kubernetes.default.svc:443"
	defaultLocalURL     = "https://kubernetes.default.svc"
	defaultReadyTimeout = 5 * time.Second
	defaultStopTimeout  = 5 * time.Second
	defaultRestartDelay = time.Second
	maxRestartDelay     = 30 * time.Second
)

// ErrClosed is returned after Close.
var ErrClosed = errors.New("transport manager is closed")

// Options configures the manager.
type Options struct {
	WstunnelPath string
	Dest         string
	// LocalURL is the in-cluster kube-apiserver address of a local cluster.
	// Empty means https://kubernetes.default.svc.
	LocalURL string
	// LocalCAFile is the CA bundle mounted for the local cluster. A local cluster
	// entry is only produced when it is set and readable.
	LocalCAFile  string
	ReadyTimeout time.Duration
	StopTimeout  time.Duration
	RestartDelay time.Duration
	Logger       *slog.Logger
}

// DefaultOptions returns the production defaults.
func DefaultOptions() Options {
	return Options{
		Dest:         defaultDest,
		LocalURL:     defaultLocalURL,
		ReadyTimeout: defaultReadyTimeout,
		StopTimeout:  defaultStopTimeout,
		RestartDelay: defaultRestartDelay,
		Logger:       slog.Default(),
	}
}

// EndpointProvider returns the current endpoint for a cluster.
type EndpointProvider interface {
	Endpoint(uuid.UUID) (Endpoint, bool)
}

// Endpoint is the backend API address and, for direct mode, its TLS settings.
// Tunnel mode leaves TLSConfig nil because the backend CA comes from the bootstrap
// credentials, not from the tunnel server.
type Endpoint struct {
	URL       string
	TLSConfig *tls.Config
	Mode      store.AccessMode
}

type entry struct {
	id       uuid.UUID
	name     string
	hash     string
	mode     store.AccessMode
	endpoint Endpoint

	cmd      *exec.Cmd
	port     int
	caFile   string
	stopping chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

// Manager reconciles the desired cluster rows into running tunnel clients and
// direct endpoints.
type Manager struct {
	db     *store.DB
	cipher *secret.Cipher
	opts   Options

	mu      sync.Mutex
	entries map[uuid.UUID]*entry
	closed  bool
	closeCh chan struct{}
	appName string
}

// NewManager constructs a manager. WstunnelPath is resolved from PATH when empty.
func NewManager(db *store.DB, cipher *secret.Cipher, opts Options) *Manager {
	defaults := DefaultOptions()
	if opts.Dest == "" {
		opts.Dest = defaults.Dest
	}
	if opts.LocalURL == "" {
		opts.LocalURL = defaults.LocalURL
	}
	if opts.ReadyTimeout == 0 {
		opts.ReadyTimeout = defaults.ReadyTimeout
	}
	if opts.StopTimeout == 0 {
		opts.StopTimeout = defaults.StopTimeout
	}
	if opts.RestartDelay == 0 {
		opts.RestartDelay = defaults.RestartDelay
	}
	if opts.Logger == nil {
		opts.Logger = defaults.Logger
	}
	if opts.WstunnelPath == "" {
		if path, err := exec.LookPath("wstunnel"); err == nil {
			opts.WstunnelPath = path
		}
	}
	return &Manager{
		db:      db,
		cipher:  cipher,
		opts:    opts,
		entries: make(map[uuid.UUID]*entry),
		closeCh: make(chan struct{}),
		appName: "k8s-access-transport-" + uuid.NewString(),
	}
}

// ReconcileAll reads all clusters and converges every entry.
func (m *Manager) ReconcileAll(ctx context.Context) error {
	clusters, err := m.db.ListClusters(ctx)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}

	desired := make(map[uuid.UUID]struct{}, len(clusters))
	for i := range clusters {
		cluster := &clusters[i]
		desired[cluster.ID] = struct{}{}
		if err := m.reconcileClusterLocked(ctx, cluster); err != nil {
			m.opts.Logger.Error("transport reconcile failed", "cluster", cluster.Name, "error", err)
		}
	}
	for id := range m.entries {
		if _, ok := desired[id]; !ok {
			m.stopLocked(id)
		}
	}
	return nil
}

// ReconcileCluster converges one cluster row.
func (m *Manager) ReconcileCluster(ctx context.Context, id uuid.UUID) error {
	cluster, err := m.db.GetCluster(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			m.mu.Lock()
			m.stopLocked(id)
			m.mu.Unlock()
			return nil
		}
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	return m.reconcileClusterLocked(ctx, cluster)
}

func (m *Manager) reconcileClusterLocked(ctx context.Context, cluster *store.Cluster) error {
	if cluster.Disabled {
		m.stopLocked(cluster.ID)
		return nil
	}

	hash := clusterSpecHash(cluster)
	if existing := m.entries[cluster.ID]; existing != nil && existing.hash == hash {
		return nil
	}
	m.stopLocked(cluster.ID)

	var (
		next *entry
		err  error
	)
	switch cluster.AccessMode {
	case store.AccessModeTunnel:
		next, err = m.startTunnelLocked(ctx, cluster, hash)
	case store.AccessModeDirect:
		next, err = m.directEntry(cluster, hash)
	case store.AccessModeLocal:
		next, err = m.localEntry(cluster, hash)
	default:
		err = fmt.Errorf("unsupported access mode %q", cluster.AccessMode)
	}
	if err != nil {
		return err
	}
	m.entries[cluster.ID] = next
	return nil
}

func (m *Manager) startTunnelLocked(ctx context.Context, cluster *store.Cluster, hash string) (*entry, error) {
	if m.opts.WstunnelPath == "" {
		return nil, errors.New("wstunnel binary not found")
	}
	if cluster.TunnelHost == nil || *cluster.TunnelHost == "" {
		return nil, errors.New("tunnel host is missing")
	}
	if cluster.TunnelUser == nil || *cluster.TunnelUser == "" {
		return nil, errors.New("tunnel user is missing")
	}
	if cluster.TunnelPasswordEnc == nil || *cluster.TunnelPasswordEnc == "" {
		return nil, errors.New("tunnel password is missing")
	}

	host := strings.TrimSpace(*cluster.TunnelHost)
	if strings.Contains(host, "://") {
		return nil, errors.New("tunnel host must not include a scheme")
	}
	user := *cluster.TunnelUser
	password, err := m.decrypt(cluster.TunnelPasswordEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypt tunnel password: %w", err)
	}
	prefix := ""
	if cluster.TunnelPrefixEnc != nil {
		prefix, err = m.decrypt(cluster.TunnelPrefixEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt tunnel prefix: %w", err)
		}
	}
	caPEM := ""
	if cluster.TunnelCAEnc != nil && *cluster.TunnelCAEnc != "" {
		caPEM, err = m.decrypt(cluster.TunnelCAEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt tunnel CA: %w", err)
		}
	}

	port, err := freeLoopbackPort()
	if err != nil {
		return nil, err
	}
	caFile, err := writeTempCA(caPEM)
	if err != nil {
		return nil, err
	}
	cleanupCA := func() {
		if caFile != "" {
			_ = os.Remove(caFile)
		}
	}

	args := []string{
		"client",
		"-L", fmt.Sprintf("tcp://127.0.0.1:%d:%s", port, m.opts.Dest),
		"--http-upgrade-credentials", user + ":" + password,
		"--tls-verify-certificate",
		"--websocket-ping-frequency", "30s",
		"--connection-retry-max-backoff", "30s",
		"--log-lvl", "WARN",
		"wss://" + host,
	}
	cmd := exec.Command(m.opts.WstunnelPath, args...)
	cmd.Env = setEnv(cleanEnv(), "WSTUNNEL_HTTP_UPGRADE_PATH_PREFIX", prefix)
	if caFile != "" {
		cmd.Env = setEnv(cmd.Env, "SSL_CERT_FILE", caFile)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		cleanupCA()
		return nil, fmt.Errorf("start wstunnel: %w", err)
	}

	if err := waitForListener(ctx, port, m.opts.ReadyTimeout); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		cleanupCA()
		return nil, fmt.Errorf("wstunnel did not become ready: %w", err)
	}

	next := &entry{
		id:       cluster.ID,
		name:     cluster.Name,
		hash:     hash,
		mode:     store.AccessModeTunnel,
		endpoint: Endpoint{URL: fmt.Sprintf("https://127.0.0.1:%d", port), Mode: store.AccessModeTunnel},
		cmd:      cmd,
		port:     port,
		caFile:   caFile,
		stopping: make(chan struct{}),
		done:     make(chan struct{}),
	}
	go m.watch(next)
	return next, nil
}

func (m *Manager) directEntry(cluster *store.Cluster, hash string) (*entry, error) {
	if cluster.DirectURL == nil || *cluster.DirectURL == "" {
		return nil, errors.New("direct URL is missing")
	}
	directURL, err := bootstrap.NormalizeServerURL(*cluster.DirectURL)
	if err != nil {
		return nil, err
	}
	caPEM := ""
	if cluster.DirectCAEnc != nil && *cluster.DirectCAEnc != "" {
		caPEM, err = m.decrypt(cluster.DirectCAEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypt direct CA: %w", err)
		}
	}

	var pool *x509.CertPool
	if caPEM != "" {
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(caPEM)) {
			return nil, errors.New("direct CA contains no certificates")
		}
	}
	serverName := ""
	if cluster.TLSServerName != nil {
		serverName = strings.TrimSpace(*cluster.TLSServerName)
	}
	return &entry{
		id:   cluster.ID,
		name: cluster.Name,
		hash: hash,
		mode: store.AccessModeDirect,
		endpoint: Endpoint{
			URL:  directURL,
			Mode: store.AccessModeDirect,
			TLSConfig: &tls.Config{
				RootCAs:    pool,
				ServerName: serverName,
				MinVersion: tls.VersionTLS12,
			},
		},
	}, nil
}

// localEntry returns the in-cluster endpoint for the host cluster. There is no
// subprocess to supervise: the API server address and CA bundle are supplied by
// the chart, and credentials are read from the projected token file at request
// time by the gateway and reconciler.
func (m *Manager) localEntry(cluster *store.Cluster, hash string) (*entry, error) {
	if m.opts.LocalCAFile == "" {
		return nil, errors.New("local cluster CA file is not configured")
	}
	caPEM, err := os.ReadFile(m.opts.LocalCAFile)
	if err != nil {
		return nil, fmt.Errorf("read local cluster CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("local cluster CA contains no certificates")
	}
	localURL, err := bootstrap.NormalizeServerURL(m.opts.LocalURL)
	if err != nil {
		return nil, fmt.Errorf("local cluster URL: %w", err)
	}
	return &entry{
		id:   cluster.ID,
		name: cluster.Name,
		hash: hash,
		mode: store.AccessModeLocal,
		endpoint: Endpoint{
			URL:  localURL,
			Mode: store.AccessModeLocal,
			TLSConfig: &tls.Config{
				RootCAs:    pool,
				ServerName: "kubernetes.default.svc",
				MinVersion: tls.VersionTLS12,
			},
		},
	}, nil
}

func (m *Manager) watch(next *entry) {
	err := next.cmd.Wait()
	close(next.done)

	m.mu.Lock()
	current := m.entries[next.id]
	stopping := isClosed(next.stopping)
	if current != next || stopping || m.closed {
		m.mu.Unlock()
		if next.caFile != "" {
			_ = os.Remove(next.caFile)
		}
		return
	}
	delete(m.entries, next.id)
	m.mu.Unlock()

	if next.caFile != "" {
		_ = os.Remove(next.caFile)
	}
	m.opts.Logger.Warn("wstunnel exited; restarting", "cluster", next.name, "error", err)

	select {
	case <-time.After(m.opts.RestartDelay):
	case <-m.closeCh:
		return
	}
	if err := m.ReconcileCluster(context.Background(), next.id); err != nil && !errors.Is(err, ErrClosed) {
		m.opts.Logger.Error("transport restart failed", "cluster", next.name, "error", err)
	}
}

func (m *Manager) stopLocked(id uuid.UUID) {
	next := m.entries[id]
	if next == nil {
		return
	}
	delete(m.entries, id)
	if next.cmd == nil {
		return
	}

	next.stopOnce.Do(func() { close(next.stopping) })
	if next.cmd.Process != nil {
		_ = next.cmd.Process.Kill()
	}
	select {
	case <-next.done:
	case <-time.After(m.opts.StopTimeout):
		m.opts.Logger.Warn("wstunnel did not stop in time", "cluster", next.name)
	}
	if next.caFile != "" {
		_ = os.Remove(next.caFile)
	}
}

// ApplicationName identifies this manager's listener connection in pg_stat_activity.
func (m *Manager) ApplicationName() string {
	return m.appName
}

// Endpoint returns the current backend endpoint for a cluster.
func (m *Manager) Endpoint(id uuid.UUID) (Endpoint, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.entries[id]
	if next == nil {
		return Endpoint{}, false
	}
	endpoint := next.endpoint
	if endpoint.TLSConfig != nil {
		endpoint.TLSConfig = endpoint.TLSConfig.Clone()
	}
	return endpoint, true
}

// Run performs one full reconcile, then listens for cluster changes. Listener
// failures trigger a reconnect and another full reconcile.
func (m *Manager) Run(ctx context.Context) error {
	// The first reconcile can fail before the portal has migrated the schema,
	// which is the normal ordering on a fresh install. Retry until the database
	// is ready instead of exiting and leaving every cluster without an endpoint.
	delay := m.opts.RestartDelay
	for {
		err := m.ReconcileAll(ctx)
		if err == nil {
			break
		}
		if errors.Is(err, ErrClosed) {
			return err
		}
		m.opts.Logger.Warn("transport initial reconcile failed; retrying", "error", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		if delay < maxRestartDelay {
			delay *= 2
			if delay > maxRestartDelay {
				delay = maxRestartDelay
			}
		}
	}

	delay = time.Second
	for {
		err := m.listenOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		m.opts.Logger.Warn("transport listener disconnected", "error", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		if delay < maxRestartDelay {
			delay *= 2
			if delay > maxRestartDelay {
				delay = maxRestartDelay
			}
		}
		if err := m.ReconcileAll(ctx); err != nil {
			m.opts.Logger.Error("transport full reconcile failed", "error", err)
		}
	}
}

func (m *Manager) listenOnce(ctx context.Context) error {
	conn, err := m.db.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	var schema string
	if err := conn.QueryRow(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "LISTEN k8s_access_changes"); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "SELECT set_config('application_name', $1, false)", m.appName); err != nil {
		return err
	}

	for {
		notification, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		parts := strings.SplitN(notification.Payload, ":", 4)
		if len(parts) < 3 || parts[0] != schema || parts[1] != "clusters" {
			continue
		}
		id, err := uuid.Parse(parts[2])
		if err != nil {
			continue
		}
		if err := m.ReconcileCluster(ctx, id); err != nil && !errors.Is(err, ErrClosed) {
			m.opts.Logger.Error("transport reconcile failed", "cluster_id", id, "error", err)
		}
	}
}

// Close stops every process and releases the manager.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	close(m.closeCh)
	for id := range m.entries {
		m.stopLocked(id)
	}
}

func (m *Manager) decrypt(value *string) (string, error) {
	if m.cipher == nil {
		return "", errors.New("encryption key is not configured")
	}
	if value == nil || *value == "" {
		return "", nil
	}
	plaintext, err := m.cipher.Decrypt(*value)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// cleanEnv removes ambient proxy variables. wstunnel honors HTTP_PROXY, and a
// container-wide proxy setting would silently reroute the tunnel. A future option
// can add an explicit proxy if a deployment needs one.
func cleanEnv(extra ...string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra))
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		switch strings.ToUpper(name) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			continue
		}
		env = append(env, value)
	}
	return append(env, extra...)
}

func setEnv(env []string, key, value string) []string {
	result := make([]string, 0, len(env)+1)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if name == key {
			continue
		}
		result = append(result, entry)
	}
	return append(result, key+"="+value)
}

func freeLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate loopback port: %w", err)
	}
	defer listener.Close()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("unexpected listener address type")
	}
	return addr.Port, nil
}

func writeTempCA(caPEM string) (string, error) {
	if caPEM == "" {
		return "", nil
	}
	file, err := os.CreateTemp("", "k8s-access-tunnel-ca-*.pem")
	if err != nil {
		return "", fmt.Errorf("create tunnel CA file: %w", err)
	}
	path := file.Name()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("chmod tunnel CA file: %w", err)
	}
	if _, err := file.WriteString(caPEM); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("write tunnel CA file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("close tunnel CA file: %w", err)
	}
	return path, nil
}

func waitForListener(ctx context.Context, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	address := fmt.Sprintf("127.0.0.1:%d", port)
	for {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no listener on %s: %w", address, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

type clusterSpec struct {
	Name           string `json:"name"`
	Mode           string `json:"mode"`
	TunnelHost     string `json:"tunnel_host"`
	TunnelPrefix   string `json:"tunnel_prefix"`
	TunnelUser     string `json:"tunnel_user"`
	TunnelPassword string `json:"tunnel_password"`
	TunnelCA       string `json:"tunnel_ca"`
	DirectURL      string `json:"direct_url"`
	DirectCA       string `json:"direct_ca"`
	TLSServerName  string `json:"tls_server_name"`
	Disabled       bool   `json:"disabled"`
}

func clusterSpecHash(cluster *store.Cluster) string {
	spec := clusterSpec{
		Name:           cluster.Name,
		Mode:           string(cluster.AccessMode),
		Disabled:       cluster.Disabled,
		TunnelHost:     stringValue(cluster.TunnelHost),
		TunnelPrefix:   stringValue(cluster.TunnelPrefixEnc),
		TunnelUser:     stringValue(cluster.TunnelUser),
		TunnelPassword: stringValue(cluster.TunnelPasswordEnc),
		TunnelCA:       stringValue(cluster.TunnelCAEnc),
		DirectURL:      stringValue(cluster.DirectURL),
		DirectCA:       stringValue(cluster.DirectCAEnc),
		TLSServerName:  stringValue(cluster.TLSServerName),
	}
	encoded, _ := json.Marshal(spec)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
