package bootstrap_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/bootstrap"
	"github.com/xinnj/k8s-access/internal/secret"
	"github.com/xinnj/k8s-access/internal/store"
	"github.com/xinnj/k8s-access/internal/testdb"
)

type fakeBackend struct {
	server  *httptest.Server
	caPEM   []byte
	badHash bool
	deny    bool
}

func newFakeBackend(t *testing.T) *fakeBackend {
	t.Helper()
	fake := &fakeBackend{}
	fake.server = httptest.NewUnstartedServer(http.HandlerFunc(fake.handle))
	fake.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	fake.server.StartTLS()
	t.Cleanup(fake.server.Close)
	fake.caPEM = pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: fake.server.Certificate().Raw,
	})
	return fake
}

func (f *fakeBackend) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/version":
		w.WriteHeader(http.StatusOK)
	case strings.HasSuffix(r.URL.Path, "/selfsubjectreviews"):
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		username := ""
		switch token {
		case "prov-token":
			username = "system:serviceaccount:kube-system:k8s-access-provisioner"
		case "imp-token":
			username = "system:serviceaccount:kube-system:k8s-access-impersonator"
		default:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"status": map[string]any{"userInfo": map[string]any{"username": username}},
		})
	case strings.HasSuffix(r.URL.Path, "/selfsubjectaccessreviews"):
		writeJSON(w, http.StatusCreated, map[string]any{
			"status": map[string]any{"allowed": !f.deny, "reason": "test"},
		})
	case strings.HasPrefix(r.URL.Path, "/apis/rbac.authorization.k8s.io/v1/clusterroles/"):
		name := strings.TrimPrefix(r.URL.Path, "/apis/rbac.authorization.k8s.io/v1/clusterroles/")
		rules, ok := bootstrap.ProfileRules[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		hash := bootstrap.RulesHash(rules)
		if f.badHash {
			hash = strings.Repeat("0", 64)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"metadata": map[string]any{
				"annotations": map[string]string{bootstrap.RulesHashAnnotation: hash},
			},
			"rules": rules,
		})
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func validResult(t *testing.T, backend *fakeBackend) (*bootstrap.Result, string) {
	t.Helper()
	script, err := bootstrap.GenerateScript("alpha")
	if err != nil {
		t.Fatalf("GenerateScript: %v", err)
	}
	return &bootstrap.Result{
		ClusterName:       "alpha",
		CAPEM:             string(backend.caPEM),
		ProvisionerToken:  "prov-token",
		ImpersonatorToken: "imp-token",
		ScriptHash:        script.Hash,
	}, script.Hash
}

func TestValidateBootstrapResult(t *testing.T) {
	backend := newFakeBackend(t)
	result, scriptHash := validResult(t, backend)
	validator, err := bootstrap.NewValidator(bootstrap.Connection{
		BaseURL: backend.server.URL,
		CAPEM:   backend.caPEM,
	})
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}

	creds, err := validator.Validate(context.Background(), "alpha", scriptHash, result)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if string(creds.CAPEM) != result.CAPEM ||
		string(creds.ProvisionerToken) != "prov-token" ||
		string(creds.ImpersonatorToken) != "imp-token" {
		t.Fatalf("credentials = %+v", creds)
	}
}

func TestValidateExplainsTLSServerNameMismatch(t *testing.T) {
	backend := newFakeBackend(t)
	result, scriptHash := validResult(t, backend)
	validator, err := bootstrap.NewValidator(bootstrap.Connection{
		BaseURL:    backend.server.URL,
		CAPEM:      backend.caPEM,
		ServerName: "wrong.invalid",
	})
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}
	_, err = validator.Validate(context.Background(), "alpha", scriptHash, result)
	if err == nil {
		t.Fatal("Validate accepted a certificate that does not match the TLS server name")
	}
	message := err.Error()
	for _, want := range []string{
		`does not match "wrong.invalid"`,
		"example.com",
		"Edit the cluster connection",
		`"TLS server name"`,
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("error %q does not contain %q", message, want)
		}
	}
}

func TestValidateRejectsWrongClusterOrScriptHash(t *testing.T) {
	backend := newFakeBackend(t)
	result, scriptHash := validResult(t, backend)
	validator, err := bootstrap.NewValidator(bootstrap.Connection{
		BaseURL: backend.server.URL,
		CAPEM:   backend.caPEM,
	})
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}

	if _, err := validator.Validate(context.Background(), "beta", scriptHash, result); err == nil {
		t.Fatal("Validate accepted the wrong cluster name")
	}
	if _, err := validator.Validate(context.Background(), "alpha", strings.Repeat("a", 64), result); err == nil {
		t.Fatal("Validate accepted the wrong script hash")
	}
}

func TestValidateRejectsBadToken(t *testing.T) {
	backend := newFakeBackend(t)
	result, scriptHash := validResult(t, backend)
	result.ProvisionerToken = "bad-token"
	validator, err := bootstrap.NewValidator(bootstrap.Connection{
		BaseURL: backend.server.URL,
		CAPEM:   backend.caPEM,
	})
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}
	if _, err := validator.Validate(context.Background(), "alpha", scriptHash, result); err == nil {
		t.Fatal("Validate accepted a bad token")
	}
}

func TestValidateRejectsWrongCA(t *testing.T) {
	backend := newFakeBackend(t)
	result, scriptHash := validResult(t, backend)
	validator, err := bootstrap.NewValidator(bootstrap.Connection{
		BaseURL: backend.server.URL,
		CAPEM:   testCAPEM(t),
	})
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}
	if _, err := validator.Validate(context.Background(), "alpha", scriptHash, result); err == nil {
		t.Fatal("Validate accepted the wrong CA")
	}
}

func TestValidateRejectsDeniedPermission(t *testing.T) {
	backend := newFakeBackend(t)
	backend.deny = true
	result, scriptHash := validResult(t, backend)
	validator, err := bootstrap.NewValidator(bootstrap.Connection{
		BaseURL: backend.server.URL,
		CAPEM:   backend.caPEM,
	})
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}
	if _, err := validator.Validate(context.Background(), "alpha", scriptHash, result); err == nil {
		t.Fatal("Validate accepted a denied permission")
	}
}

func TestValidateRejectsWrongRulesHash(t *testing.T) {
	backend := newFakeBackend(t)
	backend.badHash = true
	result, scriptHash := validResult(t, backend)
	validator, err := bootstrap.NewValidator(bootstrap.Connection{
		BaseURL: backend.server.URL,
		CAPEM:   backend.caPEM,
	})
	if err != nil {
		t.Fatalf("NewValidator: %v", err)
	}
	if _, err := validator.Validate(context.Background(), "alpha", scriptHash, result); err == nil {
		t.Fatal("Validate accepted a wrong rules hash")
	}
}

func TestPersistEncryptsCredentialsAndMarksReady(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	cipher := testCipher(t)
	cluster, err := db.CreateCluster(ctx, store.CreateClusterParams{
		Name:       "persist",
		AccessMode: store.AccessModeDirect,
		DirectURL:  strptr("https://127.0.0.1:6443"),
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	creds := &bootstrap.Credentials{
		CAPEM:             []byte(testCAPEM(t)),
		ProvisionerToken:  []byte("provisioner-token"),
		ImpersonatorToken: []byte("impersonator-token"),
	}
	if err := bootstrap.Persist(ctx, db, cipher, cluster.ID, creds); err != nil {
		t.Fatalf("Persist: %v", err)
	}

	provisioner, err := db.GetProvisionerCreds(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetProvisionerCreds: %v", err)
	}
	provisionerToken, err := cipher.Decrypt(provisioner.TokenEnc)
	if err != nil {
		t.Fatalf("decrypt provisioner token: %v", err)
	}
	if string(provisionerToken) != "provisioner-token" {
		t.Fatalf("provisioner token = %q", provisionerToken)
	}
	impersonator, err := db.GetImpersonatorCreds(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetImpersonatorCreds: %v", err)
	}
	impersonatorToken, err := cipher.Decrypt(impersonator.TokenEnc)
	if err != nil {
		t.Fatalf("decrypt impersonator token: %v", err)
	}
	if string(impersonatorToken) != "impersonator-token" {
		t.Fatalf("impersonator token = %q", impersonatorToken)
	}

	updated, err := db.GetCluster(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetCluster: %v", err)
	}
	if updated.ValidationState != store.ValidationReady {
		t.Fatalf("validation state = %q, want Ready", updated.ValidationState)
	}
	if updated.DirectCAEnc == nil {
		t.Fatal("direct CA was not stored")
	}
	directCA, err := cipher.Decrypt(*updated.DirectCAEnc)
	if err != nil {
		t.Fatalf("decrypt direct CA: %v", err)
	}
	if string(directCA) != string(creds.CAPEM) {
		t.Fatalf("direct CA = %q, want bootstrap result CA", directCA)
	}
}

func testCipher(t *testing.T) *secret.Cipher {
	t.Helper()
	cipher, err := secret.NewCipher([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	return cipher
}

func strptr(value string) *string { return &value }
