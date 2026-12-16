package bootstrap_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"flag"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/bootstrap"
)

var update = flag.Bool("update", false, "update golden files")

func TestGenerateScript(t *testing.T) {
	script, err := bootstrap.GenerateScript("alpha")
	if err != nil {
		t.Fatalf("GenerateScript: %v", err)
	}
	if len(script.Hash) != 64 {
		t.Fatalf("script hash length = %d", len(script.Hash))
	}
	again, err := bootstrap.GenerateScript("alpha")
	if err != nil {
		t.Fatalf("second GenerateScript: %v", err)
	}
	if again.Content != script.Content || again.Hash != script.Hash {
		t.Fatal("script generation is not deterministic")
	}

	for _, want := range []string{
		"CLUSTER='alpha'",
		"SCRIPT_SHA256='" + script.Hash + "'",
		"kubectl apply -f -",
		"k8s-access-provisioner-token",
		"k8s-access-impersonator-token",
		"kube-root-ca.crt",
		"Copy the entire line below",
		"K8S_ACCESS_RESULT_BEGIN:",
	} {
		if !strings.Contains(script.Content, want) {
			t.Errorf("script does not contain %q", want)
		}
	}
	for _, name := range []string{
		"k8s-access:read",
		"k8s-access:write",
		"k8s-access:execute",
		"k8s-access:log-search",
		"k8s-access:baseline",
		"k8s-access:cluster-admin",
		"k8s-access:provisioner",
		"k8s-access:impersonator",
		"k8s-access:log-reader",
	} {
		if !strings.Contains(script.Content, name) {
			t.Errorf("script does not contain role %q", name)
		}
	}
}

func TestBootstrapScriptIncludesLogReaderRole(t *testing.T) {
	script, err := bootstrap.GenerateScript("alpha")
	if err != nil {
		t.Fatalf("GenerateScript: %v", err)
	}
	for _, want := range []string{
		"if kubectl get namespace logging >/dev/null 2>&1; then",
		"k8s-access:log-reader",
		"kind: Role",
		"kind: RoleBinding",
		"namespace: logging",
		"services/proxy",
		"resourceNames:",
		"elasticsearch:9200",
		"vlsingle-victoria-logs:9428",
		"name: k8s-access-provisioner",
		"namespace: kube-system",
		"app.kubernetes.io/managed-by: k8s-access",
	} {
		if !strings.Contains(script.Content, want) {
			t.Errorf("script does not contain %q", want)
		}
	}

	rotate, err := bootstrap.GenerateRotateScript("alpha")
	if err != nil {
		t.Fatalf("GenerateRotateScript: %v", err)
	}
	if !strings.Contains(rotate.Content, "k8s-access:log-reader") {
		t.Error("rotate script does not contain the log-reader Role")
	}
}

func TestGenerateScriptRejectsBadClusterNames(t *testing.T) {
	for _, name := range []string{"", "Alpha", "alpha_beta", "-alpha", "alpha-", strings.Repeat("a", 64)} {
		if _, err := bootstrap.GenerateScript(name); err == nil {
			t.Errorf("GenerateScript accepted %q", name)
		}
	}
}

func TestFormatAndParseResult(t *testing.T) {
	script, err := bootstrap.GenerateScript("alpha")
	if err != nil {
		t.Fatalf("GenerateScript: %v", err)
	}
	caPEM := testCAPEM(t)
	want := bootstrap.Result{
		ClusterName:       "alpha",
		CAPEM:             string(caPEM),
		ProvisionerToken:  "provisioner-token",
		ImpersonatorToken: "impersonator-token",
		ScriptHash:        script.Hash,
	}
	line, err := bootstrap.FormatResult(want)
	if err != nil {
		t.Fatalf("FormatResult: %v", err)
	}

	parsed, err := bootstrap.ParseResult("some terminal noise\n" + line + "\nmore noise")
	if err != nil {
		t.Fatalf("ParseResult: %v", err)
	}
	if parsed.ClusterName != want.ClusterName ||
		parsed.CAPEM != want.CAPEM ||
		parsed.ProvisionerToken != want.ProvisionerToken ||
		parsed.ImpersonatorToken != want.ImpersonatorToken ||
		parsed.ScriptHash != want.ScriptHash {
		t.Fatalf("parsed result = %+v, want %+v", parsed, want)
	}
}

func TestParseResultRejectsMalformedInput(t *testing.T) {
	for _, input := range []string{
		"",
		"no result here",
		"K8S_ACCESS_RESULT_BEGIN:not-base64:K8S_ACCESS_RESULT_END",
		"K8S_ACCESS_RESULT_BEGIN:YWJj:K8S_ACCESS_RESULT_END",
		"K8S_ACCESS_RESULT_BEGIN:" + base64.StdEncoding.EncodeToString([]byte("wrong-fields")) + ":K8S_ACCESS_RESULT_END",
	} {
		if _, err := bootstrap.ParseResult(input); err == nil {
			t.Errorf("ParseResult accepted %q", input)
		}
	}
}

func TestExpectedRulesHashes(t *testing.T) {
	hashes := bootstrap.ExpectedRulesHashes()
	if len(hashes) != 6 {
		t.Fatalf("expected 6 profile hashes, got %d", len(hashes))
	}
	for name, hash := range hashes {
		if len(hash) != 64 {
			t.Errorf("%s hash length = %d", name, len(hash))
		}
	}
	manifests, err := bootstrap.Manifests()
	if err != nil {
		t.Fatalf("Manifests: %v", err)
	}
	for name, hash := range hashes {
		if !strings.Contains(manifests, hash) {
			t.Errorf("manifests for %s do not contain hash %s", name, hash)
		}
	}
}

func TestGoldenFiles(t *testing.T) {
	manifests, err := bootstrap.Manifests()
	if err != nil {
		t.Fatalf("Manifests: %v", err)
	}
	script, err := bootstrap.GenerateScript("alpha")
	if err != nil {
		t.Fatalf("GenerateScript: %v", err)
	}
	checkGolden(t, "manifests.golden", manifests)
	checkGolden(t, "script-alpha.golden", script.Content)
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatalf("create testdata: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", name, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	if string(want) != got {
		t.Fatalf("golden %s is stale; run go test ./internal/bootstrap -run TestGoldenFiles -update", name)
	}
}

func testCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestGenerateRotateScript(t *testing.T) {
	bootstrapScript, err := bootstrap.GenerateScript("alpha")
	if err != nil {
		t.Fatalf("GenerateScript: %v", err)
	}
	rotate, err := bootstrap.GenerateRotateScript("alpha")
	if err != nil {
		t.Fatalf("GenerateRotateScript: %v", err)
	}
	if rotate.Hash != bootstrapScript.Hash {
		t.Fatalf("rotate hash = %q, want bootstrap hash %q", rotate.Hash, bootstrapScript.Hash)
	}
	for _, want := range []string{
		"CLUSTER='alpha'",
		"SCRIPT_SHA256='" + bootstrapScript.Hash + "'",
		"delete serviceaccount k8s-access-provisioner k8s-access-impersonator",
		"delete secret k8s-access-provisioner-token k8s-access-impersonator-token",
		"kubectl apply -f -",
		"Copy the entire line below",
		"K8S_ACCESS_RESULT_BEGIN:",
	} {
		if !strings.Contains(rotate.Content, want) {
			t.Errorf("rotate script does not contain %q", want)
		}
	}
	if rotate.Content == bootstrapScript.Content {
		t.Fatal("rotate script is identical to the bootstrap script")
	}
}

func TestGenerateCleanupScript(t *testing.T) {
	cleanup, err := bootstrap.GenerateCleanupScript("alpha")
	if err != nil {
		t.Fatalf("GenerateCleanupScript: %v", err)
	}
	for _, want := range []string{
		"CLUSTER='alpha'",
		"kubectl delete rolebinding --all-namespaces -l app.kubernetes.io/managed-by=k8s-access",
		"kubectl delete role --all-namespaces -l app.kubernetes.io/managed-by=k8s-access",
		"kubectl delete clusterrolebinding -l app.kubernetes.io/managed-by=k8s-access",
		"k8s-access-provisioner",
		"k8s-access-impersonator",
		"k8s-access:read",
		"k8s-access:write",
		"k8s-access:execute",
		"k8s-access:log-search",
		"k8s-access:execute-cluster",
		"k8s-access:baseline",
		"k8s-access:cluster-admin",
		"k8s-access:provisioner",
		"k8s-access:impersonator",
		"k8s-access-provisioner-token",
		"k8s-access-impersonator-token",
		"--ignore-not-found",
	} {
		if !strings.Contains(cleanup, want) {
			t.Errorf("cleanup script does not contain %q", want)
		}
	}
	if strings.Contains(cleanup, "K8S_ACCESS_RESULT_BEGIN:") {
		t.Fatal("cleanup script must not produce a result line")
	}
	if _, err := bootstrap.GenerateCleanupScript("Bad_Name"); err == nil {
		t.Fatal("GenerateCleanupScript accepted an invalid cluster name")
	}
}
