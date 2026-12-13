package portal

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
	"k8s.io/client-go/tools/clientcmd"
)

func headlampTestCluster(name string, state store.ValidationState, disabled bool) store.Cluster {
	return store.Cluster{Name: name, ValidationState: state, Disabled: disabled}
}

func TestBuildHeadlampKubeconfig(t *testing.T) {
	clusters := []store.Cluster{
		headlampTestCluster("alpha", store.ValidationReady, false),
		headlampTestCluster("beta", store.ValidationReady, false),
		headlampTestCluster("gamma", store.ValidationPending, false),
		headlampTestCluster("delta", store.ValidationReady, true),
		headlampTestCluster("epsilon", store.ValidationDegraded, false),
	}
	const gateway = "http://k8s-access-gateway:8080/k8s-access/c/"

	data, err := buildHeadlampKubeconfig(clusters, gateway)
	if err != nil {
		t.Fatalf("buildHeadlampKubeconfig: %v", err)
	}

	// The file must be a valid kubeconfig according to client-go's loader.
	config, err := clientcmd.Load(data)
	if err != nil {
		t.Fatalf("clientcmd.Load: %v\n%s", err, data)
	}

	if len(config.Clusters) != 2 {
		t.Fatalf("clusters = %d, want 2: %s", len(config.Clusters), data)
	}
	if len(config.Contexts) != 2 {
		t.Fatalf("contexts = %d, want 2: %s", len(config.Contexts), data)
	}
	if len(config.AuthInfos) != 1 {
		t.Fatalf("users = %d, want the single shared user: %s", len(config.AuthInfos), data)
	}
	if _, ok := config.Clusters["gamma"]; ok {
		t.Fatalf("pending cluster gamma is in the kubeconfig: %s", data)
	}
	if _, ok := config.Clusters["delta"]; ok {
		t.Fatalf("disabled cluster delta is in the kubeconfig: %s", data)
	}
	if _, ok := config.Clusters["epsilon"]; ok {
		t.Fatalf("degraded cluster epsilon is in the kubeconfig: %s", data)
	}

	wantServer := "http://k8s-access-gateway:8080/k8s-access/c"
	for _, name := range []string{"alpha", "beta"} {
		cluster, ok := config.Clusters[name]
		if !ok {
			t.Fatalf("cluster %q missing: %s", name, data)
		}
		if got, want := cluster.Server, wantServer+"/"+name; got != want {
			t.Errorf("cluster %q server = %q, want %q", name, got, want)
		}

		kubeContext, ok := config.Contexts[name]
		if !ok {
			t.Fatalf("context %q missing: %s", name, data)
		}
		if kubeContext.Cluster != name || kubeContext.AuthInfo != headlampKubeconfigUser {
			t.Errorf("context %q = cluster %q user %q, want %q/%q",
				name, kubeContext.Cluster, kubeContext.AuthInfo, name, headlampKubeconfigUser)
		}
	}

	user, ok := config.AuthInfos[headlampKubeconfigUser]
	if !ok {
		t.Fatalf("user %q missing: %s", headlampKubeconfigUser, data)
	}
	if user.Token != "unused" {
		t.Errorf("token = %q, want %q", user.Token, "unused")
	}
	if config.CurrentContext != "alpha" {
		t.Errorf("current-context = %q, want the first ready cluster", config.CurrentContext)
	}
	if bytes.Contains(data, []byte("certificate-authority-data")) {
		t.Errorf("kubeconfig embeds certificate data: %s", data)
	}

	// The supervisor compares content hashes, so identical input must render
	// identical bytes.
	again, err := buildHeadlampKubeconfig(clusters, gateway)
	if err != nil {
		t.Fatalf("buildHeadlampKubeconfig again: %v", err)
	}
	if !bytes.Equal(data, again) {
		t.Errorf("builder output is not deterministic:\n%s\n---\n%s", data, again)
	}
}

func TestBuildHeadlampKubeconfigEmpty(t *testing.T) {
	data, err := buildHeadlampKubeconfig(nil, "http://gateway:8080/k8s-access/c")
	if err != nil {
		t.Fatalf("buildHeadlampKubeconfig: %v", err)
	}
	config, err := clientcmd.Load(data)
	if err != nil {
		t.Fatalf("clientcmd.Load: %v\n%s", err, data)
	}
	if len(config.Clusters) != 0 || len(config.Contexts) != 0 {
		t.Fatalf("kubeconfig is not empty: %s", data)
	}
	if config.CurrentContext != "" {
		t.Errorf("current-context = %q, want empty", config.CurrentContext)
	}
}

func TestBuildHeadlampKubeconfigRejectsBadGateway(t *testing.T) {
	for _, gateway := range []string{"", "   ", "not-a-url"} {
		if _, err := buildHeadlampKubeconfig(nil, gateway); err == nil {
			t.Errorf("buildHeadlampKubeconfig(%q) = nil error, want an error", gateway)
		}
	}
}

func TestWriteHeadlampKubeconfigIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "kubeconfig")

	v1, err := buildHeadlampKubeconfig([]store.Cluster{
		headlampTestCluster("alpha", store.ValidationReady, false),
	}, "http://gateway:8080/k8s-access/c")
	if err != nil {
		t.Fatalf("build v1: %v", err)
	}
	v2, err := buildHeadlampKubeconfig([]store.Cluster{
		headlampTestCluster("alpha", store.ValidationReady, false),
		headlampTestCluster("beta", store.ValidationReady, false),
	}, "http://gateway:8080/k8s-access/c")
	if err != nil {
		t.Fatalf("build v2: %v", err)
	}

	if err := writeHeadlampKubeconfigFile(path, v1); err != nil {
		t.Fatalf("write v1: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, v1) {
		t.Fatalf("read after v1 = %q, %v; want exact v1 content", got, err)
	}

	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("stat directory: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o755 {
		t.Errorf("directory mode = %o, want 755", got)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	if got := fileInfo.Mode().Perm(); got != 0o644 {
		t.Errorf("file mode = %o, want 644", got)
	}

	// Rewriting unchanged content must leave the file untouched, so the
	// supervisor's SHA-256 poll never restarts Headlamp for a no-op cycle.
	if err := writeHeadlampKubeconfigFile(path, v1); err != nil {
		t.Fatalf("rewrite identical content: %v", err)
	}
	sameInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	if !os.SameFile(fileInfo, sameInfo) {
		t.Error("identical content was rewritten instead of left in place")
	}

	// Readers running concurrently with rewrites must only ever observe a
	// complete version, never a partial file.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan string, 8)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				got, err := os.ReadFile(path)
				if err != nil {
					errCh <- "read: " + err.Error()
					return
				}
				if !bytes.Equal(got, v1) && !bytes.Equal(got, v2) {
					errCh <- "partial content"
					return
				}
			}
		}()
	}

	for i := 0; i < 50; i++ {
		data := v1
		if i%2 == 0 {
			data = v2
		}
		if err := writeHeadlampKubeconfigFile(path, data); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Error(msg)
	}

	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, v1) {
		t.Fatalf("final content = %q, %v; want exact v1", got, err)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "kubeconfig" {
			t.Errorf("leftover file %q from the atomic write", entry.Name())
		}
	}
}

func TestWriteHeadlampKubeconfigFromStore(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()

	ready1, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "ready-one", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SetClusterValidationState(ctx, ready1.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	ready2, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "ready-two", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SetClusterValidationState(ctx, ready2.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	disabled, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "off", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SetClusterValidationState(ctx, disabled.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}
	if err := db.SetClusterDisabled(ctx, disabled.ID, true); err != nil {
		t.Fatalf("SetClusterDisabled: %v", err)
	}
	if _, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "pending", AccessMode: store.AccessModeDirect,
	}); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	path := filepath.Join(t.TempDir(), "headlamp", "kubeconfig")
	server := New(db, Config{
		HeadlampKubeconfigPath: path,
		ManageGatewayURL:       "http://gateway:8080/k8s-access/c",
	})
	if err := server.writeHeadlampKubeconfig(ctx); err != nil {
		t.Fatalf("writeHeadlampKubeconfig: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read kubeconfig: %v", err)
	}
	config, err := clientcmd.Load(data)
	if err != nil {
		t.Fatalf("clientcmd.Load: %v\n%s", err, data)
	}
	if len(config.Contexts) != 2 {
		t.Fatalf("contexts = %d, want the two ready clusters: %s", len(config.Contexts), data)
	}
	if _, ok := config.Contexts["ready-one"]; !ok {
		t.Errorf("context ready-one missing: %s", data)
	}
	if _, ok := config.Contexts["ready-two"]; !ok {
		t.Errorf("context ready-two missing: %s", data)
	}
	if _, ok := config.Contexts["off"]; ok {
		t.Errorf("disabled cluster is in the kubeconfig: %s", data)
	}
	if _, ok := config.Contexts["pending"]; ok {
		t.Errorf("pending cluster is in the kubeconfig: %s", data)
	}
}

func TestWriteHeadlampKubeconfigRequiresConfig(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()

	for name, cfg := range map[string]Config{
		"missing path":    {ManageGatewayURL: "http://gateway:8080/k8s-access/c"},
		"missing gateway": {HeadlampKubeconfigPath: filepath.Join(t.TempDir(), "kubeconfig")},
	} {
		t.Run(name, func(t *testing.T) {
			server := New(db, cfg)
			if err := server.writeHeadlampKubeconfig(ctx); err == nil {
				t.Fatal("writeHeadlampKubeconfig = nil error, want an error")
			}
		})
	}
}

func TestStartHeadlampConfigLoopWritesImmediately(t *testing.T) {
	db := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "loop-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SetClusterValidationState(ctx, cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}

	path := filepath.Join(t.TempDir(), "kubeconfig")
	server := New(db, Config{
		HeadlampKubeconfigPath: path,
		ManageGatewayURL:       "http://gateway:8080/k8s-access/c",
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		server.startHeadlampConfigLoop(ctx)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("kubeconfig was not written immediately on loop start")
		}
		time.Sleep(10 * time.Millisecond)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read kubeconfig: %v", err)
	}
	config, err := clientcmd.Load(data)
	if err != nil {
		t.Fatalf("clientcmd.Load: %v\n%s", err, data)
	}
	if _, ok := config.Contexts["loop-cluster"]; !ok {
		t.Fatalf("context loop-cluster missing: %s", data)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not stop after context cancellation")
	}
}

func TestHeadlampConfigLoopRetriesAfterError(t *testing.T) {
	db := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "retry-cluster", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := db.SetClusterValidationState(ctx, cluster.ID, store.ValidationReady); err != nil {
		t.Fatalf("SetClusterValidationState: %v", err)
	}

	// A regular file where the writer needs a directory makes the first
	// attempts fail; removing it must let a later tick succeed.
	parent := t.TempDir()
	blocked := filepath.Join(parent, "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("seed blocking file: %v", err)
	}
	path := filepath.Join(blocked, "kubeconfig")

	server := New(db, Config{
		HeadlampKubeconfigPath: path,
		ManageGatewayURL:       "http://gateway:8080/k8s-access/c",
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		server.runHeadlampConfigLoop(ctx, 20*time.Millisecond)
	}()

	// Give the loop time to log its failure and queue a retry.
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("kubeconfig was written through a regular file")
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatalf("unblock writer: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("loop did not retry after the write error cleared")
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not stop after context cancellation")
	}
}
