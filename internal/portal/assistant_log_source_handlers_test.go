package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/logsearch"
	"github.com/xinnj/k8s-access/internal/store"
)

const (
	logSourceTestProxyURL  = "http://elasticsearch.logging.svc:9200"
	logSourceTestDirectURL = "https://es.example.com:9200"
)

// logSourceTestResponse mirrors the admin API response. It is declared here so
// the handler tests compile before the handlers exist (a 404 RED run).
type logSourceTestResponse struct {
	Kind              string          `json:"kind"`
	AccessMode        string          `json:"access_mode"`
	URL               string          `json:"url"`
	IndexPattern      string          `json:"index_pattern"`
	AuthType          string          `json:"auth_type"`
	Username          string          `json:"username"`
	CAPEM             string          `json:"ca_pem"`
	FieldMap          json.RawMessage `json:"field_map"`
	Enabled           bool            `json:"enabled"`
	HasSecret         bool            `json:"has_secret"`
	SecretHint        string          `json:"secret_hint"`
	Configured        bool            `json:"configured"`
	UpdatedAt         *string         `json:"updated_at"`
	LogReaderManifest string          `json:"log_reader_manifest"`
}

type logSourceTestResult struct {
	OK      bool   `json:"ok"`
	Product string `json:"product"`
	Version string `json:"version"`
	Status  string `json:"status"`
	Indices int    `json:"indices"`
	Error   string `json:"error"`
}

// fakeCheckSource is a logsearch.Source whose Check result the test controls.
type fakeCheckSource struct {
	info logsearch.Info
	err  error
}

func (f *fakeCheckSource) Search(context.Context, logsearch.Query) (logsearch.Result, error) {
	return logsearch.Result{}, nil
}

func (f *fakeCheckSource) Check(context.Context) (logsearch.Info, error) {
	return f.info, f.err
}

func newLogSourceTestCluster(t *testing.T, ts *apiTestServer, name string) *store.Cluster {
	t.Helper()
	cluster, err := ts.db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name: name, AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster %s: %v", name, err)
	}
	return cluster
}

func logSourceTestPath(clusterID string) string {
	return "/api/v1/admin/clusters/" + clusterID + "/log-source"
}

func proxyLogSourceTestBody() map[string]any {
	return map[string]any{
		"access_mode": "api_proxy", "url": logSourceTestProxyURL,
		"index_pattern": "logstash-*", "auth_type": "none", "enabled": true,
	}
}

func directLogSourceTestBody() map[string]any {
	return map[string]any{
		"access_mode": "direct", "url": logSourceTestDirectURL,
		"index_pattern": "logstash-*", "auth_type": "none", "enabled": true,
	}
}

func updateBody(body map[string]any, mutate func(map[string]any)) map[string]any {
	cloned := make(map[string]any, len(body))
	for key, value := range body {
		cloned[key] = value
	}
	mutate(cloned)
	return cloned
}

func TestLogSourceAdminCRUD(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	cluster := newLogSourceTestCluster(t, ts, "log-crud")
	ctx := context.Background()
	path := logSourceTestPath(cluster.ID.String())

	get := ts.doJSON(t, http.MethodGet, path, nil, "")
	if get.StatusCode != http.StatusOK {
		t.Fatalf("get missing status = %d, body = %s", get.StatusCode, readBody(t, get))
	}
	var before logSourceTestResponse
	decodeJSON(t, get, &before)
	if before.Configured {
		t.Fatalf("a cluster with no source reports configured = true")
	}
	if !before.Enabled {
		t.Fatal("an unconfigured source must report enabled = true so a new source starts on")
	}

	put := ts.doJSON(t, http.MethodPut, path, proxyLogSourceTestBody(), login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	var saved logSourceTestResponse
	decodeJSON(t, put, &saved)
	if !saved.Configured {
		t.Fatalf("put response is not configured: %+v", saved)
	}
	if saved.Kind != "elasticsearch" || saved.AccessMode != "api_proxy" ||
		saved.URL != logSourceTestProxyURL || saved.IndexPattern != "logstash-*" ||
		saved.AuthType != "none" || !saved.Enabled {
		t.Fatalf("put response = %+v", saved)
	}
	if saved.HasSecret {
		t.Fatal("an api_proxy source reports has_secret")
	}
	if saved.UpdatedAt == nil || *saved.UpdatedAt == "" {
		t.Fatalf("updated_at missing: %+v", saved)
	}
	if !strings.Contains(saved.LogReaderManifest, "namespace: logging") {
		t.Fatalf("put response has no log-reader manifest:\n%s", saved.LogReaderManifest)
	}

	stored, err := ts.db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource: %v", err)
	}
	if stored.AccessMode != "api_proxy" || stored.URL != logSourceTestProxyURL ||
		stored.IndexPattern != "logstash-*" || stored.AuthType != "none" || !stored.Enabled {
		t.Fatalf("stored source = %+v", stored)
	}

	get = ts.doJSON(t, http.MethodGet, path, nil, "")
	raw := readBody(t, get)
	if strings.Contains(raw, `"secret":`) {
		t.Fatalf("response leaks a secret field: %s", raw)
	}
	var fetched logSourceTestResponse
	if err := json.Unmarshal([]byte(raw), &fetched); err != nil {
		t.Fatalf("decode get response: %v", err)
	}
	if !fetched.Configured || fetched.URL != logSourceTestProxyURL {
		t.Fatalf("get response = %+v", fetched)
	}

	events, err := ts.db.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	var update *store.AuditEvent
	for i := range events {
		if events[i].Action == "log_source.update" {
			update = &events[i]
		}
	}
	if update == nil {
		t.Fatal("no log_source.update audit event")
	}
	if update.TargetType != "cluster" || update.TargetID != cluster.ID.String() {
		t.Fatalf("update audit target = %s/%s, want cluster/%s",
			update.TargetType, update.TargetID, cluster.ID)
	}
	var detail map[string]any
	if err := json.Unmarshal(update.Detail, &detail); err != nil {
		t.Fatalf("decode update audit detail: %v", err)
	}
	if detail["cluster"] != cluster.Name {
		t.Fatalf("audit cluster = %v, want %q", detail["cluster"], cluster.Name)
	}
	if detail["auth_type"] != "none" || detail["enabled"] != true {
		t.Fatalf("audit detail = %v", detail)
	}
	if strings.Contains(string(update.Detail), "password") ||
		strings.Contains(string(update.Detail), "secret") {
		t.Fatalf("audit detail mentions secret material: %s", update.Detail)
	}

	del := ts.doJSON(t, http.MethodDelete, path, nil, login.CSRFToken)
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d, body = %s", del.StatusCode, readBody(t, del))
	}
	get = ts.doJSON(t, http.MethodGet, path, nil, "")
	decodeJSON(t, get, &fetched)
	if fetched.Configured {
		t.Fatalf("the source is still configured after delete: %+v", fetched)
	}

	events, err = ts.db.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit after delete: %v", err)
	}
	foundDelete := false
	for i := range events {
		if events[i].Action == "log_source.delete" {
			foundDelete = true
			if events[i].TargetID != cluster.ID.String() {
				t.Fatalf("delete audit target = %s, want %s", events[i].TargetID, cluster.ID)
			}
		}
	}
	if !foundDelete {
		t.Fatal("no log_source.delete audit event")
	}

	del = ts.doJSON(t, http.MethodDelete, path, nil, login.CSRFToken)
	if del.StatusCode != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", del.StatusCode)
	}
	_ = readBody(t, del)
}

func TestLogSourceUpdateKeepsSecretWhenBlank(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	cluster := newLogSourceTestCluster(t, ts, "log-secret")
	ctx := context.Background()
	path := logSourceTestPath(cluster.ID.String())

	body := directLogSourceTestBody()
	body["auth_type"] = "basic"
	body["username"] = "elastic"
	body["secret"] = "correct-horse-battery"
	put := ts.doJSON(t, http.MethodPut, path, body, login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	var saved logSourceTestResponse
	decodeJSON(t, put, &saved)
	if !saved.HasSecret {
		t.Fatal("has_secret = false after saving a secret")
	}
	if saved.SecretHint == "" || strings.Contains(saved.SecretHint, "correct-horse-battery") {
		t.Fatalf("secret_hint = %q, want a masked hint", saved.SecretHint)
	}

	stored, err := ts.db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource: %v", err)
	}
	if stored.SecretEnc == "" || stored.SecretEnc == "correct-horse-battery" {
		t.Fatalf("secret is not encrypted at rest: %q", stored.SecretEnc)
	}
	plaintext, err := ts.cipher.Decrypt(stored.SecretEnc)
	if err != nil {
		t.Fatalf("decrypt stored secret: %v", err)
	}
	if string(plaintext) != "correct-horse-battery" {
		t.Fatalf("stored secret = %q", plaintext)
	}
	firstCiphertext := stored.SecretEnc

	// A blank secret on update keeps the stored one.
	body = directLogSourceTestBody()
	body["auth_type"] = "basic"
	body["username"] = "elastic"
	put = ts.doJSON(t, http.MethodPut, path, body, login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put without secret status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	_ = readBody(t, put)
	stored, err = ts.db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource after blank update: %v", err)
	}
	if stored.SecretEnc != firstCiphertext {
		t.Fatal("a blank secret replaced the stored ciphertext")
	}

	// clear_secret cannot leave basic auth without a credential.
	body = directLogSourceTestBody()
	body["auth_type"] = "basic"
	body["username"] = "elastic"
	body["clear_secret"] = true
	put = ts.doJSON(t, http.MethodPut, path, body, login.CSRFToken)
	if put.StatusCode != http.StatusBadRequest {
		t.Fatalf("put with clear_secret status = %d, want 400, body = %s",
			put.StatusCode, readBody(t, put))
	}
	stored, err = ts.db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource after rejected clear_secret: %v", err)
	}
	if stored.SecretEnc != firstCiphertext {
		t.Fatal("a rejected clear_secret changed the stored secret")
	}

	// Switching the auth type to none drops the credential instead.
	body = directLogSourceTestBody()
	put = ts.doJSON(t, http.MethodPut, path, body, login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put with auth_type none status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	var cleared logSourceTestResponse
	decodeJSON(t, put, &cleared)
	if cleared.HasSecret {
		t.Fatal("has_secret = true after switching to auth_type none")
	}
	stored, err = ts.db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource after auth_type none: %v", err)
	}
	if stored.SecretEnc != "" {
		t.Fatalf("secret_enc = %q after auth_type none, want empty", stored.SecretEnc)
	}
}

func TestLogSourceValidation(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)

	proxy := func(mutate func(map[string]any)) map[string]any {
		return updateBody(proxyLogSourceTestBody(), mutate)
	}
	direct := func(mutate func(map[string]any)) map[string]any {
		return updateBody(directLogSourceTestBody(), mutate)
	}

	cases := []struct {
		name     string
		body     map[string]any
		wantCode int
	}{
		{"unknown access mode", proxy(func(b map[string]any) { b["access_mode"] = "tunnel" }), http.StatusBadRequest},
		{"unknown kind", proxy(func(b map[string]any) { b["kind"] = "loki" }), http.StatusBadRequest},
		{"proxy with basic auth", proxy(func(b map[string]any) { b["auth_type"] = "basic" }), http.StatusBadRequest},
		{"proxy with credentials", proxy(func(b map[string]any) {
			b["username"] = "elastic"
			b["secret"] = "hunter2"
		}), http.StatusBadRequest},
		{"proxy https", proxy(func(b map[string]any) { b["url"] = "https://elasticsearch.logging.svc:9200" }), http.StatusBadRequest},
		{"proxy path", proxy(func(b map[string]any) { b["url"] = logSourceTestProxyURL + "/es" }), http.StatusBadRequest},
		{"proxy query", proxy(func(b map[string]any) { b["url"] = logSourceTestProxyURL + "?x=1" }), http.StatusBadRequest},
		{"proxy fragment", proxy(func(b map[string]any) { b["url"] = logSourceTestProxyURL + "#frag" }), http.StatusBadRequest},
		{"proxy bare fragment", proxy(func(b map[string]any) { b["url"] = logSourceTestProxyURL + "#" }), http.StatusBadRequest},
		{"proxy userinfo", proxy(func(b map[string]any) { b["url"] = "http://user:pass@elasticsearch.logging.svc:9200" }), http.StatusBadRequest},
		{"proxy no port", proxy(func(b map[string]any) { b["url"] = "http://elasticsearch.logging.svc" }), http.StatusBadRequest},
		{"proxy not a service", proxy(func(b map[string]any) { b["url"] = "http://elasticsearch.example.com:9200" }), http.StatusBadRequest},
		{"direct bad scheme", direct(func(b map[string]any) { b["url"] = "ftp://es.example.com:9200" }), http.StatusBadRequest},
		{"direct no host", direct(func(b map[string]any) { b["url"] = "https://" }), http.StatusBadRequest},
		{"direct userinfo", direct(func(b map[string]any) { b["url"] = "https://user:pass@es.example.com:9200" }), http.StatusBadRequest},
		{"direct path", direct(func(b map[string]any) { b["url"] = logSourceTestDirectURL + "/es" }), http.StatusBadRequest},
		{"direct query", direct(func(b map[string]any) { b["url"] = logSourceTestDirectURL + "?x=1" }), http.StatusBadRequest},
		{"direct fragment", direct(func(b map[string]any) { b["url"] = logSourceTestDirectURL + "#frag" }), http.StatusBadRequest},
		{"direct bare fragment", direct(func(b map[string]any) { b["url"] = logSourceTestDirectURL + "#" }), http.StatusBadRequest},
		{"unknown auth type", direct(func(b map[string]any) { b["auth_type"] = "token" }), http.StatusBadRequest},
		{"basic without username", direct(func(b map[string]any) {
			b["auth_type"] = "basic"
			b["secret"] = "hunter2"
		}), http.StatusBadRequest},
		{"basic over http", direct(func(b map[string]any) {
			b["url"] = "http://es.example.com:9200"
			b["auth_type"] = "basic"
			b["username"] = "elastic"
			b["secret"] = "hunter2"
		}), http.StatusBadRequest},
		{"api key over http", direct(func(b map[string]any) {
			b["url"] = "http://es.example.com:9200"
			b["auth_type"] = "api_key"
			b["secret"] = "key"
		}), http.StatusBadRequest},
		{"basic without secret on first save", direct(func(b map[string]any) {
			b["auth_type"] = "basic"
			b["username"] = "elastic"
		}), http.StatusBadRequest},
		{"clear secret with basic", direct(func(b map[string]any) {
			b["auth_type"] = "basic"
			b["username"] = "elastic"
			b["clear_secret"] = true
		}), http.StatusBadRequest},
		{"bad index pattern", proxy(func(b map[string]any) { b["index_pattern"] = "log stash" }), http.StatusBadRequest},
		{"unknown field map key", proxy(func(b map[string]any) {
			b["field_map"] = map[string]any{"bogus": "field"}
		}), http.StatusBadRequest},
		{"invalid field name", proxy(func(b map[string]any) {
			b["field_map"] = map[string]any{"message": "bad field"}
		}), http.StatusBadRequest},

		// Valid shapes.
		{"proxy defaults", map[string]any{"url": logSourceTestProxyURL, "enabled": true}, http.StatusOK},
		{"direct none over http", direct(func(b map[string]any) {
			b["url"] = "http://es.example.com:9200"
		}), http.StatusOK},
		{"direct basic over https", direct(func(b map[string]any) {
			b["auth_type"] = "basic"
			b["username"] = "elastic"
			b["secret"] = "hunter2"
		}), http.StatusOK},
		{"direct api key over https", direct(func(b map[string]any) {
			b["auth_type"] = "api_key"
			b["secret"] = "id:api_key"
		}), http.StatusOK},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cluster := newLogSourceTestCluster(t, ts, fmt.Sprintf("log-val-%d", i))
			resp := ts.doJSON(t, http.MethodPut, logSourceTestPath(cluster.ID.String()), tc.body, login.CSRFToken)
			if resp.StatusCode != tc.wantCode {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tc.wantCode, readBody(t, resp))
			}
			if tc.wantCode != http.StatusOK {
				var problem map[string]string
				decodeJSON(t, resp, &problem)
				if problem["error"] == "" {
					t.Fatal("validation error has no message")
				}
				return
			}
			var saved logSourceTestResponse
			decodeJSON(t, resp, &saved)
			if !saved.Configured {
				t.Fatalf("valid request was not saved: %+v", saved)
			}
			if saved.Kind != "elasticsearch" {
				t.Fatalf("kind = %q, want the elasticsearch default", saved.Kind)
			}
			if saved.IndexPattern == "" {
				t.Fatal("index_pattern was not defaulted")
			}
		})
	}
}

func TestLogSourceTestConnection(t *testing.T) {
	var gotSource store.LogSource
	var gotCluster *store.Cluster
	fake := &fakeCheckSource{info: logsearch.Info{
		Product: "elasticsearch", Version: "9.1.0", Status: "green", Indices: 47,
	}}
	ts := newAPITestServerWithDeps(t, nil, Dependencies{
		LogSourceFactory: func(_ context.Context, cluster *store.Cluster, source store.LogSource) (logsearch.Source, error) {
			gotCluster = cluster
			gotSource = source
			return fake, nil
		},
	})
	login := loginAdmin(t, ts.testServer)
	cluster := newLogSourceTestCluster(t, ts, "log-test")
	path := logSourceTestPath(cluster.ID.String()) + "/test"

	resp := ts.doJSON(t, http.MethodPost, path, proxyLogSourceTestBody(), login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy test status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	var result logSourceTestResult
	decodeJSON(t, resp, &result)
	if !result.OK || result.Product != "elasticsearch" || result.Version != "9.1.0" ||
		result.Status != "green" || result.Indices != 47 {
		t.Fatalf("proxy test result = %+v", result)
	}
	if gotCluster == nil || gotCluster.ID != cluster.ID {
		t.Fatalf("factory cluster = %+v, want %s", gotCluster, cluster.ID)
	}
	if gotSource.AccessMode != "api_proxy" || gotSource.URL != logSourceTestProxyURL {
		t.Fatalf("factory source = %+v, want the supplied api_proxy config", gotSource)
	}

	// Direct mode goes through the same builder with the encrypted credential.
	direct := directLogSourceTestBody()
	direct["auth_type"] = "basic"
	direct["username"] = "elastic"
	direct["secret"] = "hunter2"
	resp = ts.doJSON(t, http.MethodPost, path, direct, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("direct test status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	decodeJSON(t, resp, &result)
	if !result.OK {
		t.Fatalf("direct test result = %+v", result)
	}
	if gotSource.AccessMode != "direct" || gotSource.URL != logSourceTestDirectURL ||
		gotSource.AuthType != "basic" || gotSource.Username != "elastic" {
		t.Fatalf("direct factory source = %+v", gotSource)
	}
	if gotSource.SecretEnc == "" || gotSource.SecretEnc == "hunter2" {
		t.Fatalf("direct factory source secret is not encrypted: %q", gotSource.SecretEnc)
	}
	plaintext, err := ts.cipher.Decrypt(gotSource.SecretEnc)
	if err != nil {
		t.Fatalf("decrypt factory secret: %v", err)
	}
	if string(plaintext) != "hunter2" {
		t.Fatalf("factory secret = %q", plaintext)
	}

	// A failure is returned as {ok:false} with HTTP 200.
	fake.err = fmt.Errorf("%w: connection failed", logsearch.ErrUnavailable)
	resp = ts.doJSON(t, http.MethodPost, path, proxyLogSourceTestBody(), login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("failure test status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	decodeJSON(t, resp, &result)
	if result.OK || !strings.Contains(result.Error, "connection failed") {
		t.Fatalf("failure result = %+v", result)
	}
	fake.err = nil

	// A body-less POST tests the stored configuration.
	put := ts.doJSON(t, http.MethodPut, logSourceTestPath(cluster.ID.String()), proxyLogSourceTestBody(), login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	_ = readBody(t, put)
	resp = ts.doJSON(t, http.MethodPost, path, nil, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stored test status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	decodeJSON(t, resp, &result)
	if !result.OK || gotSource.URL != logSourceTestProxyURL {
		t.Fatalf("stored test result = %+v, source = %+v", result, gotSource)
	}
}

func TestLogSourceTestConnectionForbidden(t *testing.T) {
	fake := &fakeCheckSource{err: fmt.Errorf("%w: status 403 Forbidden", logsearch.ErrUnavailable)}
	ts := newAPITestServerWithDeps(t, nil, Dependencies{
		LogSourceFactory: func(context.Context, *store.Cluster, store.LogSource) (logsearch.Source, error) {
			return fake, nil
		},
	})
	login := loginAdmin(t, ts.testServer)
	cluster := newLogSourceTestCluster(t, ts, "log-forbidden")
	path := logSourceTestPath(cluster.ID.String()) + "/test"

	resp := ts.doJSON(t, http.MethodPost, path, proxyLogSourceTestBody(), login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	raw := readBody(t, resp)
	var result logSourceTestResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.OK {
		t.Fatalf("a 403 from the service proxy reported ok: %s", raw)
	}
	if !strings.Contains(result.Error, "services/proxy") {
		t.Fatalf("403 error = %q, want a services/proxy hint", result.Error)
	}
	if !strings.Contains(result.Error, "k8s-access:log-reader") {
		t.Fatalf("403 error = %q, want the log-reader Role name", result.Error)
	}

	// A direct store's 403 is its own answer; the provisioner Role hint would mislead.
	resp = ts.doJSON(t, http.MethodPost, path, directLogSourceTestBody(), login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("direct status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	raw = readBody(t, resp)
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("decode direct response: %v", err)
	}
	if result.OK {
		t.Fatalf("a direct 403 reported ok: %s", raw)
	}
	if strings.Contains(result.Error, "services/proxy") || strings.Contains(result.Error, "log-reader") {
		t.Fatalf("direct 403 error = %q, want no provisioner hint", result.Error)
	}
	if !strings.Contains(result.Error, "403") {
		t.Fatalf("direct 403 error = %q, want the store's own error", result.Error)
	}
}

func TestLogSourceResponseIncludesLogReaderManifest(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	cluster := newLogSourceTestCluster(t, ts, "log-manifest")
	path := logSourceTestPath(cluster.ID.String())

	put := ts.doJSON(t, http.MethodPut, path, proxyLogSourceTestBody(), login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	var saved logSourceTestResponse
	decodeJSON(t, put, &saved)
	for _, want := range []string{
		"kind: Role", "kind: RoleBinding", "name: k8s-access:log-reader",
		"namespace: logging", "- elasticsearch:9200", "- services/proxy",
		"k8s-access-provisioner",
	} {
		if !strings.Contains(saved.LogReaderManifest, want) {
			t.Fatalf("manifest is missing %q:\n%s", want, saved.LogReaderManifest)
		}
	}

	get := ts.doJSON(t, http.MethodGet, path, nil, "")
	var fetched logSourceTestResponse
	decodeJSON(t, get, &fetched)
	if fetched.LogReaderManifest != saved.LogReaderManifest {
		t.Fatalf("GET manifest differs from PUT manifest:\nGET:\n%s\nPUT:\n%s",
			fetched.LogReaderManifest, saved.LogReaderManifest)
	}

	// Direct mode does not use the service proxy, so it gets no manifest.
	put = ts.doJSON(t, http.MethodPut, path, directLogSourceTestBody(), login.CSRFToken)
	if put.StatusCode != http.StatusOK {
		t.Fatalf("direct put status = %d, body = %s", put.StatusCode, readBody(t, put))
	}
	raw := readBody(t, put)
	if strings.Contains(raw, "log_reader_manifest") {
		t.Fatalf("a direct source returned a manifest: %s", raw)
	}
	get = ts.doJSON(t, http.MethodGet, path, nil, "")
	raw = readBody(t, get)
	if strings.Contains(raw, "log_reader_manifest") {
		t.Fatalf("a direct source GET returned a manifest: %s", raw)
	}
}

func TestLogSourceVictoriaLogsSaveAndManifest(t *testing.T) {
	ts := newAPITestServer(t, nil)
	login := loginAdmin(t, ts.testServer)
	cluster := newLogSourceTestCluster(t, ts, "log-vl-save")
	ctx := context.Background()
	path := logSourceTestPath(cluster.ID.String())

	const vlURL = "http://vlsingle-victoria-logs.logging.svc:9428"
	body := map[string]any{
		"kind": "victorialogs", "access_mode": "api_proxy", "url": vlURL,
		"index_pattern": "stale-pattern", "auth_type": "none", "enabled": true,
	}
	resp := ts.doJSON(t, http.MethodPut, path, body, login.CSRFToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", resp.StatusCode, readBody(t, resp))
	}
	var saved logSourceTestResponse
	decodeJSON(t, resp, &saved)
	if saved.Kind != "victorialogs" || saved.AccessMode != "api_proxy" || saved.URL != vlURL ||
		saved.IndexPattern != "" || saved.AuthType != "none" || !saved.Enabled {
		t.Fatalf("put response = %+v", saved)
	}
	if !strings.Contains(saved.LogReaderManifest, "vlsingle-victoria-logs:9428") {
		t.Fatalf("manifest does not name the VictoriaLogs service proxy:\n%s", saved.LogReaderManifest)
	}
	stored, err := ts.db.GetLogSource(ctx, cluster.ID)
	if err != nil {
		t.Fatalf("GetLogSource: %v", err)
	}
	if stored.Kind != "victorialogs" || stored.IndexPattern != "" || stored.URL != vlURL {
		t.Fatalf("stored source = %+v", stored)
	}
}
