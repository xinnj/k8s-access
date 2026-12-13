package portal

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestLocalModeServesSPAAtRoot(t *testing.T) {
	ts := newTestServer(t, nil)
	resp, err := ts.client.Get(ts.baseURL + "/")
	if err != nil {
		t.Fatalf("GET root: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("root status = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `window.__K8S_ACCESS_BASE_PATH__ = "/k8s-access"`) {
		t.Fatalf("SPA base path was not injected: %s", body)
	}
	if !strings.Contains(string(body), `window.__K8S_ACCESS_OIDC_ENABLED__ = "false"`) {
		t.Fatalf("SPA OIDC mode was not injected: %s", body)
	}
	if !strings.Contains(string(body), `window.__K8S_ACCESS_MANAGE_ENABLED__ = "false"`) {
		t.Fatalf("SPA manage mode was not injected: %s", body)
	}
}

func TestManageFlagInjectedInSPA(t *testing.T) {
	ts := newTestServer(t, func(cfg *Config) {
		cfg.ManageEnabled = true
	})
	resp, err := ts.client.Get(ts.baseURL + "/")
	if err != nil {
		t.Fatalf("GET root: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `window.__K8S_ACCESS_MANAGE_ENABLED__ = "true"`) {
		t.Fatalf("SPA manage mode was not injected: %s", body)
	}
}

func TestOIDCModeRedirectsRootAndLoginToProvider(t *testing.T) {
	ts := newTestServer(t, func(cfg *Config) {
		cfg.OIDCEnabled = true
	})
	client := ts.http.Client()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}

	for _, path := range []string{"/", "/login"} {
		resp, err := client.Get(ts.baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("%s status = %d, want 302", path, resp.StatusCode)
		}
		if location := resp.Header.Get("Location"); location != "/k8s-access/auth/oidc/start" {
			t.Fatalf("%s Location = %q", path, location)
		}
	}
}

func TestLocalLoginPathRedirectsToSPALogin(t *testing.T) {
	ts := newTestServer(t, nil)
	client := ts.http.Client()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := client.Get(ts.baseURL + "/login")
	if err != nil {
		t.Fatalf("GET login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login status = %d, want 303", resp.StatusCode)
	}
	if location := resp.Header.Get("Location"); location != "/k8s-access/#login" {
		t.Fatalf("login Location = %q", location)
	}
}
