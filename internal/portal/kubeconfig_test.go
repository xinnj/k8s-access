package portal

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var updateKubeconfigGolden = flag.Bool("update-kubeconfig", false, "update kubeconfig golden file")

func TestBuildKubeconfig(t *testing.T) {
	config, err := BuildKubeconfig(
		"alpha",
		"https://platform.example/k8s-access/c/alpha/",
		"user@example.com",
		"platform-token",
		[]byte("test-ca"),
	)
	if err != nil {
		t.Fatalf("BuildKubeconfig: %v", err)
	}
	path := filepath.Join("testdata", "kubeconfig.golden")
	if *updateKubeconfigGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatalf("create testdata: %v", err)
		}
		if err := os.WriteFile(path, config, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if string(want) != string(config) {
		t.Fatalf("kubeconfig golden mismatch; run go test ./internal/portal -run TestBuildKubeconfig -update-kubeconfig")
	}
}
