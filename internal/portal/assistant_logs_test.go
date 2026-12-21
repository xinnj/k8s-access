package portal

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/logsearch"
	"github.com/xinnj/k8s-access/internal/store"
)

// fakeLogSource stands in for the Elasticsearch adapter. The LogSourceFactory hook
// lets a test control every search without a network.
type fakeLogSource struct {
	result  logsearch.Result
	err     error
	queries []logsearch.Query
}

func (f *fakeLogSource) Search(ctx context.Context, q logsearch.Query) (logsearch.Result, error) {
	f.queries = append(f.queries, q)
	return f.result, f.err
}

func (f *fakeLogSource) Check(context.Context) (logsearch.Info, error) {
	return logsearch.Info{}, nil
}

func TestLogScopeForLogSearchOnly(t *testing.T) {
	ts := newAPITestServer(t, nil)
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	group, err := ts.db.CreateGroup(ctx, "scope-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, admin.ID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	newCluster := func(name string) *store.Cluster {
		t.Helper()
		cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
			Name: name, AccessMode: store.AccessModeTunnel,
		})
		if err != nil {
			t.Fatalf("CreateCluster %s: %v", name, err)
		}
		return cluster
	}
	put := func(clusterID uuid.UUID, profile store.Profile, namespaces ...string) {
		t.Helper()
		if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
			GroupID: group.ID, ClusterID: clusterID, Profile: profile, Namespaces: namespaces,
		}); err != nil {
			t.Fatalf("PutPolicy %s: %v", profile, err)
		}
	}

	logCluster := newCluster("scope-log")
	put(logCluster.ID, store.ProfileRead, "payment")
	put(logCluster.ID, store.ProfileLogSearch, "checkout", "payments", "checkout")

	readCluster := newCluster("scope-read")
	put(readCluster.ID, store.ProfileRead, "payment")

	wildcardCluster := newCluster("scope-wildcard")
	put(wildcardCluster.ID, store.ProfileLogSearch, "*")

	adminCluster := newCluster("scope-admin")
	put(adminCluster.ID, store.ProfileClusterAdmin, "ignored")

	executeCluster := newCluster("scope-execute")
	put(executeCluster.ID, store.ProfileExecute, "dev")

	namespaces, all, err := ts.server.logScopeFor(ctx, admin.ID, logCluster.ID)
	if err != nil {
		t.Fatalf("logScopeFor: %v", err)
	}
	if all {
		t.Fatal("a log-search grant listing namespaces must not mean all namespaces")
	}
	if got, want := strings.Join(namespaces, ","), "checkout,payments"; got != want {
		t.Fatalf("namespaces = %q, want %q (deduped and sorted)", got, want)
	}

	namespaces, all, err = ts.server.logScopeFor(ctx, admin.ID, readCluster.ID)
	if err != nil {
		t.Fatalf("logScopeFor read-only: %v", err)
	}
	if all || len(namespaces) != 0 {
		t.Fatalf("read-only grant scope = %v/%v, want empty", namespaces, all)
	}

	namespaces, all, err = ts.server.logScopeFor(ctx, admin.ID, wildcardCluster.ID)
	if err != nil {
		t.Fatalf("logScopeFor wildcard: %v", err)
	}
	if !all || len(namespaces) != 0 {
		t.Fatalf("wildcard scope = %v/%v, want all", namespaces, all)
	}

	namespaces, all, err = ts.server.logScopeFor(ctx, admin.ID, adminCluster.ID)
	if err != nil {
		t.Fatalf("logScopeFor cluster-admin: %v", err)
	}
	if !all || len(namespaces) != 0 {
		t.Fatalf("cluster-admin scope = %v/%v, want all", namespaces, all)
	}

	namespaces, all, err = ts.server.logScopeFor(ctx, admin.ID, executeCluster.ID)
	if err != nil {
		t.Fatalf("logScopeFor execute-only: %v", err)
	}
	if all || len(namespaces) != 0 {
		t.Fatalf("execute-only grant scope = %v/%v, want empty", namespaces, all)
	}
}

func TestServiceProxyBase(t *testing.T) {
	base, err := serviceProxyBase("https://api.test", "http://elasticsearch.logging.svc:9200")
	if err != nil {
		t.Fatalf("serviceProxyBase: %v", err)
	}
	want := "https://api.test/api/v1/namespaces/logging/services/elasticsearch:9200/proxy"
	if base != want {
		t.Fatalf("base = %q, want %q", base, want)
	}
	base, err = serviceProxyBase("https://api.test/", "http://elasticsearch.logging.svc:9200/")
	if err != nil {
		t.Fatalf("serviceProxyBase with trailing slashes: %v", err)
	}
	if base != want {
		t.Fatalf("base = %q, want %q", base, want)
	}

	for _, esURL := range []string{
		"https://elasticsearch.logging.svc:9200",        // https is not the apiserver proxy scheme
		"http://elasticsearch.logging.example.com:9200", // not a .svc Service name
		"http://elasticsearch.logging.svc",              // no port
		"http://elasticsearch:9200",                     // not service.namespace.svc
	} {
		if _, err := serviceProxyBase("https://api.test", esURL); err == nil {
			t.Fatalf("serviceProxyBase(%q) = no error, want an error", esURL)
		}
	}
}

// roundTripFunc adapts a function to http.RoundTripper for transport tests.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// fakeLogBackend stands in for the provisioner-authenticated kube-api client.
type fakeLogBackend struct {
	client  *http.Client
	apiBase string
	cluster *store.Cluster
}

func (f *fakeLogBackend) APIClientForCluster(_ context.Context, cluster *store.Cluster) (*http.Client, string, error) {
	f.cluster = cluster
	return f.client, f.apiBase, nil
}

func TestBuildDirectClientAuthHeaders(t *testing.T) {
	var got string
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		got = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cases := []struct {
		name   string
		source store.LogSource
		secret string
		want   string
	}{
		{"none sends no credential", store.LogSource{AuthType: logSourceAuthNone}, "", ""},
		{
			"basic sets Authorization Basic", store.LogSource{AuthType: logSourceAuthBasic, Username: "elastic"},
			"correct-horse", "Basic " + base64.StdEncoding.EncodeToString([]byte("elastic:correct-horse")),
		},
		{
			"api key encoded value is sent verbatim", store.LogSource{AuthType: logSourceAuthAPIKey},
			"YWJjZGVmZ2hpams=", "ApiKey YWJjZGVmZ2hpams=",
		},
		{
			"api key raw id:key is encoded", store.LogSource{AuthType: logSourceAuthAPIKey},
			"id:api_key", "ApiKey " + base64.StdEncoding.EncodeToString([]byte("id:api_key")),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, requests = "", 0
			client, err := buildDirectClient(tc.source, tc.secret)
			if err != nil {
				t.Fatalf("buildDirectClient: %v", err)
			}
			resp, err := client.Get(server.URL)
			if err != nil {
				t.Fatalf("GET: %v", err)
			}
			resp.Body.Close()
			if requests != 1 {
				t.Fatalf("requests = %d, want 1", requests)
			}
			if got != tc.want {
				t.Fatalf("Authorization = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildDirectClientTimeoutExceedsTheAdapterBudget(t *testing.T) {
	client, err := buildDirectClient(store.LogSource{AuthType: logSourceAuthNone}, "")
	if err != nil {
		t.Fatalf("buildDirectClient: %v", err)
	}
	// The direct-mode client is a backstop above the adapters' 25 s search
	// timeout; it must not cut a search first.
	if client.Timeout < 25*time.Second {
		t.Fatalf("direct client timeout = %v, want at least 25s", client.Timeout)
	}
}

func TestBuildDirectClientUsesTheCA(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})

	// System roots do not trust the httptest certificate.
	untrusted, err := buildDirectClient(store.LogSource{AuthType: logSourceAuthNone}, "")
	if err != nil {
		t.Fatalf("buildDirectClient without CA: %v", err)
	}
	if resp, err := untrusted.Get(server.URL); err == nil {
		resp.Body.Close()
		t.Fatal("an HTTPS store was reached without its CA")
	}

	trusted, err := buildDirectClient(store.LogSource{AuthType: logSourceAuthNone, CAPEM: string(caPEM)}, "")
	if err != nil {
		t.Fatalf("buildDirectClient with CA: %v", err)
	}
	resp, err := trusted.Get(server.URL)
	if err != nil {
		t.Fatalf("GET with the configured CA: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	if _, err := buildDirectClient(store.LogSource{CAPEM: "not a certificate"}, ""); err == nil {
		t.Fatal("buildDirectClient accepted a CA with no certificates")
	}
}

func TestSourceForAPIProxyUsesTheProvisionerClient(t *testing.T) {
	var gotPath, gotAuth string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"hits":{"total":{"value":1,"relation":"eq"},"hits":[]}}`)
	}))
	defer proxy.Close()

	// The real kube-api client authenticates to the apiserver with the provisioner
	// token; this transport adds it, like internal/reconciler does in production.
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.Header.Set("Authorization", "Bearer provisioner-token")
		return http.DefaultTransport.RoundTrip(clone)
	})}
	backends := &fakeLogBackend{client: client, apiBase: proxy.URL}
	ts := newAPITestServerWithDeps(t, nil, Dependencies{LogBackends: backends})
	cluster, err := ts.db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name: "logs-proxy", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	source := store.LogSource{
		ClusterID: cluster.ID, Kind: "elasticsearch", AccessMode: logSourceAccessAPIProxy,
		URL: "http://elasticsearch.logging.svc:9200", IndexPattern: "logstash-*",
		AuthType: logSourceAuthNone, FieldMap: json.RawMessage(`{}`), Enabled: true,
	}

	searcher, err := ts.server.sourceFor(context.Background(), cluster, source)
	if err != nil {
		t.Fatalf("sourceFor: %v", err)
	}
	if backends.cluster == nil || backends.cluster.ID != cluster.ID {
		t.Fatalf("backend cluster = %+v, want %s", backends.cluster, cluster.ID)
	}
	if _, err := searcher.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeSample,
		Start: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
		Limit: 5,
	}); err != nil {
		t.Fatalf("Search: %v", err)
	}

	wantPath := "/api/v1/namespaces/logging/services/elasticsearch:9200/proxy/logstash-*/_search"
	if gotPath != wantPath {
		t.Fatalf("path = %q, want %q (the request must go through the service proxy)", gotPath, wantPath)
	}
	// The only credential on the request is the provisioner token; no ES credential is
	// attached in api_proxy mode.
	if gotAuth != "Bearer provisioner-token" {
		t.Fatalf("Authorization = %q, want the provisioner bearer token", gotAuth)
	}
}

func TestLogSearchSinkLogsTheFailureWithoutContent(t *testing.T) {
	var output bytes.Buffer
	ts := newAPITestServer(t, nil)
	ts.server.logger = slog.New(slog.NewTextHandler(&output, nil))
	sink := &logSearchSink{
		s: ts.server, conversationID: uuid.New(), clusterID: uuid.New(),
		clusterName: "prod", sourceKind: "elasticsearch",
	}
	q := logsearch.Query{
		Mode: logsearch.ModeSample, Text: "checkout timeout", App: "checkout",
		Start: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
	}
	// There is no stored row, so the update fails; the diagnostic line is written
	// before that, just as it is for a real failed search.
	_ = sink.Finish(context.Background(), uuid.New().String(), "failed", q, logsearch.Result{},
		"2026-12-10T00:30:00Z ERROR payment timeout", "log store unavailable: status 500 Internal Server Error")

	logged := output.String()
	for _, want := range []string{
		"status=failed", "status 500 Internal Server Error",
		"cluster=prod", "kind=elasticsearch", "duration_ms=",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("log output is missing %q:\n%s", want, logged)
		}
	}
	// The query text and the formatted result never reach the server log.
	for _, leak := range []string{"checkout timeout", "payment timeout"} {
		if strings.Contains(logged, leak) {
			t.Fatalf("log output contains search text or log content %q:\n%s", leak, logged)
		}
	}
}

func loadLogRun(t *testing.T, ts *apiTestServer, conversationID string) (*store.User, *store.Conversation) {
	t.Helper()
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	conversation, err := ts.db.GetConversationForUser(ctx, mustUUID(t, conversationID), admin.ID)
	if err != nil {
		t.Fatalf("GetConversationForUser: %v", err)
	}
	return admin, conversation
}

func saveTestLogSource(t *testing.T, ts *apiTestServer, clusterID uuid.UUID, enabled bool) {
	t.Helper()
	if err := ts.db.SaveLogSource(context.Background(), store.LogSource{
		ClusterID: clusterID, Kind: "elasticsearch", AccessMode: "api_proxy",
		URL: "http://elasticsearch.logging.svc:9200", IndexPattern: "logstash-*",
		AuthType: "none", FieldMap: json.RawMessage(`{}`), Enabled: enabled,
	}); err != nil {
		t.Fatalf("SaveLogSource: %v", err)
	}
}

func addLogSearchGrant(t *testing.T, ts *apiTestServer, userID, clusterID uuid.UUID, namespaces ...string) {
	t.Helper()
	ctx := context.Background()
	group, err := ts.db.CreateGroup(ctx, "log-search-team")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := ts.db.AddGroupMember(ctx, group.ID, userID); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	if _, err := ts.db.PutPolicy(ctx, store.PutPolicyParams{
		GroupID: group.ID, ClusterID: clusterID, Profile: store.ProfileLogSearch,
		Namespaces: namespaces,
	}); err != nil {
		t.Fatalf("PutPolicy log-search: %v", err)
	}
}

func TestLogToolForSkipsWithoutLogSearchGrant(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	admin, conversation := loadLogRun(t, ts, conversationID)
	// setupAssistantRun seeds a read grant only; an enabled source is not enough.
	saveTestLogSource(t, ts, conversation.ClusterID, true)

	tool, err := ts.server.logToolFor(context.Background(), admin, conversation, "")
	if err != nil {
		t.Fatalf("logToolFor: %v", err)
	}
	if tool != nil {
		t.Fatalf("logToolFor = %+v, want nil without a log-search grant", tool)
	}
}

func TestLogToolForSkipsDisabledOrMissingSource(t *testing.T) {
	ts, _, _, _, conversationID := setupAssistantRun(t, nil, nil)
	admin, conversation := loadLogRun(t, ts, conversationID)
	addLogSearchGrant(t, ts, admin.ID, conversation.ClusterID, "my")

	tool, err := ts.server.logToolFor(context.Background(), admin, conversation, "")
	if err != nil {
		t.Fatalf("logToolFor without a source: %v", err)
	}
	if tool != nil {
		t.Fatalf("logToolFor = %+v, want nil without a source", tool)
	}

	saveTestLogSource(t, ts, conversation.ClusterID, false)
	tool, err = ts.server.logToolFor(context.Background(), admin, conversation, "")
	if err != nil {
		t.Fatalf("logToolFor with a disabled source: %v", err)
	}
	if tool != nil {
		t.Fatalf("logToolFor = %+v, want nil with a disabled source", tool)
	}
}

func TestLogToolForUsesFakeSource(t *testing.T) {
	fake := &fakeLogSource{result: logsearch.Result{Mode: logsearch.ModeSample, Total: 1}}
	var gotCluster *store.Cluster
	var gotSource store.LogSource
	ts := newAPITestServerWithDeps(t, nil, Dependencies{
		LogSourceFactory: func(ctx context.Context, cluster *store.Cluster, source store.LogSource) (logsearch.Source, error) {
			gotCluster = cluster
			gotSource = source
			return fake, nil
		},
	})
	ctx := context.Background()
	admin, err := ts.db.GetUserByEmail(ctx, ts.cfg.DefaultAdminEmail)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	cluster, err := ts.db.CreateCluster(ctx, store.CreateClusterParams{
		Name: "logs-tool", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	addLogSearchGrant(t, ts, admin.ID, cluster.ID, "checkout")
	saveTestLogSource(t, ts, cluster.ID, true)
	created, err := ts.db.CreateConversation(ctx, store.CreateConversationParams{
		UserID: admin.ID, ClusterID: cluster.ID, Title: "logs",
	})
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	conversation, err := ts.db.GetConversationForUser(ctx, created.ID, admin.ID)
	if err != nil {
		t.Fatalf("GetConversationForUser: %v", err)
	}

	tool, err := ts.server.logToolFor(ctx, admin, conversation, "Asia/Shanghai")
	if err != nil {
		t.Fatalf("logToolFor: %v", err)
	}
	if tool == nil {
		t.Fatal("logToolFor returned no tool")
	}
	if tool.Searcher != fake {
		t.Fatalf("Searcher = %T, want the injected fake", tool.Searcher)
	}
	if tool.Sink == nil {
		t.Fatal("Sink is nil")
	}
	if tool.AllNamespaces {
		t.Fatal("AllNamespaces = true, want the grant namespaces")
	}
	if got, want := strings.Join(tool.AllowedNamespaces, ","), "checkout"; got != want {
		t.Fatalf("AllowedNamespaces = %q, want %q", got, want)
	}
	if tool.UserTimeZone != "Asia/Shanghai" {
		t.Fatalf("UserTimeZone = %q, want Asia/Shanghai", tool.UserTimeZone)
	}
	if tool.MaxSearches != 6 {
		t.Fatalf("MaxSearches = %d, want 6", tool.MaxSearches)
	}
	if tool.Now.IsZero() {
		t.Fatal("Now is zero")
	}
	if gotCluster == nil || gotCluster.ID != cluster.ID {
		t.Fatalf("factory cluster = %+v, want %s", gotCluster, cluster.ID)
	}
	if gotSource.ClusterID != cluster.ID || gotSource.AccessMode != "api_proxy" {
		t.Fatalf("factory source = %+v, want the stored api_proxy source", gotSource)
	}

	// A run without a browser timezone gets UTC, never an empty prompt zone.
	tool, err = ts.server.logToolFor(ctx, admin, conversation, "")
	if err != nil {
		t.Fatalf("logToolFor without a timezone: %v", err)
	}
	if tool == nil || tool.UserTimeZone != "UTC" {
		t.Fatalf("default timezone tool = %+v, want UTC", tool)
	}
}

// logSearchToolTurn scripts one search_logs call.
func logSearchToolTurn(toolCallID string, input map[string]any) provider.Response {
	encoded, _ := json.Marshal(input)
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{{
			Type: "tool_call", ToolCallID: toolCallID, ToolName: "search_logs", Input: encoded,
		}},
	}
}

// validLogSearchInput is a valid sample query; namespaces may be omitted so the
// server injects the user's scope.
func validLogSearchInput(namespaces ...string) map[string]any {
	input := map[string]any{
		"purpose": "find the connection errors",
		"mode":    "sample",
		"text":    "connection",
		"start":   "2026-12-10T00:00:00Z",
		"end":     "2026-12-10T01:00:00Z",
	}
	if len(namespaces) > 0 {
		input["namespaces"] = namespaces
	}
	return input
}

// setupAssistantLogRun builds a normal chat run server and adds a log source and a
// log-search grant on "my". A non-nil source is injected through the test hook.
func setupAssistantLogRun(t *testing.T, responses []provider.Response, source logsearch.Source, seedSource bool) (*apiTestServer, loginResponse, *scriptedProvider, *store.User, *store.Conversation, string) {
	t.Helper()
	ts, login, fakeProvider, _, conversationID := setupAssistantRunWith(t, responses, nil, false)
	admin, conversation := loadLogRun(t, ts, conversationID)
	addLogSearchGrant(t, ts, admin.ID, conversation.ClusterID, "my")
	if seedSource {
		saveTestLogSource(t, ts, conversation.ClusterID, true)
	}
	if source != nil {
		ts.server.logSourceFactory = func(context.Context, *store.Cluster, store.LogSource) (logsearch.Source, error) {
			return source, nil
		}
	}
	return ts, login, fakeProvider, admin, conversation, conversationID
}

func lastToolResult(t *testing.T, request provider.Request) string {
	t.Helper()
	if len(request.Messages) == 0 {
		t.Fatal("provider request has no messages")
	}
	for _, block := range request.Messages[len(request.Messages)-1].Content {
		if block.Type == "tool_result" {
			return block.Text
		}
	}
	t.Fatal("the last provider message carries no tool_result")
	return ""
}

func TestAssistantRunWithLogSearchStoresRowAndAudits(t *testing.T) {
	fake := &fakeLogSource{result: logsearch.Result{
		Mode: logsearch.ModeSample, Total: 2, Exact: true,
		Hits: []logsearch.Hit{
			{Time: time.Date(2026, 12, 10, 0, 30, 0, 0, time.UTC), Namespace: "my",
				App: "api", Level: "ERROR", Pod: "api-1", Message: "boom one"},
			{Time: time.Date(2026, 12, 10, 0, 31, 0, 0, time.UTC), Namespace: "my",
				App: "api", Level: "ERROR", Pod: "api-2", Message: "boom two"},
		},
	}}
	ts, login, fakeProvider, admin, conversation, conversationID := setupAssistantLogRun(t,
		[]provider.Response{
			logSearchToolTurn("ls-1", validLogSearchInput()),
			textTurn("The connection errors came from the api pods."),
		}, fake, true)

	resp := startAssistantRun(t, ts, login, conversationID, "why did checkout fail?")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, "log_search_started") || !strings.Contains(body, "log_search_finished") {
		t.Fatalf("stream is missing the log-search events:\n%s", body)
	}
	if !strings.Contains(body, "boom one") {
		t.Fatalf("stream is missing the formatted result:\n%s", body)
	}
	if !strings.Contains(body, "The connection errors came from the api pods.") {
		t.Fatalf("the run did not finish after the search:\n%s", body)
	}

	// The model omitted namespaces, so the server injected the grant's scope.
	if len(fake.queries) != 1 {
		t.Fatalf("searches = %d, want 1", len(fake.queries))
	}
	if got := strings.Join(fake.queries[0].Namespaces, ","); got != "my" {
		t.Fatalf("query namespaces = %q, want the injected scope my", got)
	}
	if len(fakeProvider.requests) == 0 || providerToolNames(fakeProvider.requests[0].Tools) != "run_command,search_logs,ask_user" {
		t.Fatalf("provider tools = %+v, want run_command, search_logs and ask_user", fakeProvider.requests[0].Tools)
	}
	if !strings.Contains(fakeProvider.requests[0].System, "## Logs") {
		t.Fatalf("system prompt has no Logs section:\n%s", fakeProvider.requests[0].System)
	}

	ctx := context.Background()
	searches, err := ts.db.ListLogSearches(ctx, mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListLogSearches: %v", err)
	}
	if len(searches) != 1 {
		t.Fatalf("stored searches = %d, want 1", len(searches))
	}
	search := searches[0]
	if search.ToolCallID != "ls-1" || search.Status != "finished" || search.Mode != "sample" {
		t.Fatalf("stored search = %+v", search)
	}
	if search.TotalHits == nil || *search.TotalHits != 2 {
		t.Fatalf("total hits = %v, want 2", search.TotalHits)
	}
	if search.ReturnedHits == nil || *search.ReturnedHits != 2 {
		t.Fatalf("returned hits = %v, want 2", search.ReturnedHits)
	}
	if !strings.Contains(search.Output, "boom one") {
		t.Fatalf("stored output = %q, want the formatted hits", search.Output)
	}
	if search.FinishedAt == nil {
		t.Fatal("finished_at is nil")
	}
	// The stored query uses the tool-schema (snake_case) keys, matching the conversation
	// detail contract in design §10.3.
	var storedQuery map[string]any
	if err := json.Unmarshal(search.Query, &storedQuery); err != nil {
		t.Fatalf("decode stored query: %v", err)
	}
	if storedQuery["mode"] != "sample" || storedQuery["text"] != "connection" ||
		storedQuery["limit"] != float64(20) {
		t.Fatalf("stored query = %v, want the snake_case tool fields", storedQuery)
	}
	if namespaces, ok := storedQuery["namespaces"].([]any); !ok || len(namespaces) != 1 ||
		namespaces[0] != "my" {
		t.Fatalf("stored query namespaces = %v, want [my]", storedQuery["namespaces"])
	}
	if _, ok := storedQuery["start"]; !ok {
		t.Fatalf("stored query has no start: %v", storedQuery)
	}
	for _, goName := range []string{"Mode", "Text", "Namespaces", "Start", "End", "GroupBy", "Limit"} {
		if _, ok := storedQuery[goName]; ok {
			t.Fatalf("stored query uses the Go field name %q: %v", goName, storedQuery)
		}
	}

	events, err := ts.db.ListAudit(ctx, 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	var audit *store.AuditEvent
	for i := range events {
		if events[i].Action == "assistant.log_search" {
			audit = &events[i]
			break
		}
	}
	if audit == nil {
		t.Fatal("no assistant.log_search audit event")
	}
	if audit.TargetType != "assistant_log_search" || audit.TargetID != search.ID.String() {
		t.Fatalf("audit target = %s/%s, want assistant_log_search/%s",
			audit.TargetType, audit.TargetID, search.ID)
	}
	if audit.ActorUserID == nil || *audit.ActorUserID != admin.ID {
		t.Fatalf("audit actor = %v, want %s", audit.ActorUserID, admin.ID)
	}
	var detail map[string]any
	if err := json.Unmarshal(audit.Detail, &detail); err != nil {
		t.Fatalf("decode audit detail: %v", err)
	}
	if detail["cluster"] != conversation.ClusterName {
		t.Fatalf("audit cluster = %v, want %q", detail["cluster"], conversation.ClusterName)
	}
	if detail["status"] != "finished" || detail["mode"] != "sample" {
		t.Fatalf("audit status/mode = %v/%v", detail["status"], detail["mode"])
	}
	if detail["total_hits"] != float64(2) || detail["returned_hits"] != float64(2) {
		t.Fatalf("audit hits = %v/%v, want 2/2", detail["total_hits"], detail["returned_hits"])
	}
	if bytes, ok := detail["output_bytes"].(float64); !ok || bytes <= 0 {
		t.Fatalf("audit output_bytes = %v, want a positive count", detail["output_bytes"])
	}
	// Audit stores metadata only: neither log lines nor the free-text filter.
	if strings.Contains(string(audit.Detail), "boom one") {
		t.Fatalf("audit detail contains log output: %s", audit.Detail)
	}
	if strings.Contains(string(audit.Detail), "connection") {
		t.Fatalf("audit detail contains the search text: %s", audit.Detail)
	}
}

func TestAssistantRunRefusesDisallowedNamespaceWithoutSearch(t *testing.T) {
	fake := &fakeLogSource{result: logsearch.Result{Mode: logsearch.ModeSample, Total: 1}}
	ts, login, fakeProvider, _, _, conversationID := setupAssistantLogRun(t,
		[]provider.Response{
			logSearchToolTurn("ls-out", validLogSearchInput("other")),
			textTurn("I cannot search that namespace."),
		}, fake, true)

	resp := startAssistantRun(t, ts, login, conversationID, "search the other namespace")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if len(fake.queries) != 0 {
		t.Fatalf("searches = %d, want 0 for a namespace outside the scope", len(fake.queries))
	}
	if strings.Contains(body, "log_search_started") {
		t.Fatalf("a rejected search emitted a started event:\n%s", body)
	}
	searches, err := ts.db.ListLogSearches(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListLogSearches: %v", err)
	}
	if len(searches) != 0 {
		t.Fatalf("stored searches = %d, want 0", len(searches))
	}
	toolResult := lastToolResult(t, fakeProvider.requests[len(fakeProvider.requests)-1])
	if !strings.Contains(toolResult, "outside the namespaces you can search") {
		t.Fatalf("tool result = %q, want the scope rejection", toolResult)
	}
	if !strings.Contains(body, "I cannot search that namespace.") {
		t.Fatalf("the run did not finish after the rejection:\n%s", body)
	}
}

func TestAssistantRunLogSearchFailureContinues(t *testing.T) {
	fake := &fakeLogSource{err: fmt.Errorf("%w: dial tcp 10.0.0.1:9200", logsearch.ErrUnavailable)}
	ts, login, fakeProvider, _, conversation, conversationID := setupAssistantLogRun(t,
		[]provider.Response{
			logSearchToolTurn("ls-fail", validLogSearchInput()),
			textTurn("The log store is unavailable."),
		}, fake, true)
	var serverLog bytes.Buffer
	ts.server.logger = slog.New(slog.NewTextHandler(&serverLog, nil))

	resp := startAssistantRun(t, ts, login, conversationID, "search the logs")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, "The log store is unavailable.") {
		t.Fatalf("the run did not continue after the search failure:\n%s", body)
	}
	if !strings.Contains(body, `"status":"failed"`) {
		t.Fatalf("the stream does not report a failed search:\n%s", body)
	}
	// The internal transport error stays server-side.
	if strings.Contains(body, "dial tcp") {
		t.Fatalf("the stream leaked the transport error:\n%s", body)
	}
	if toolResult := lastToolResult(t, fakeProvider.requests[len(fakeProvider.requests)-1]); !strings.Contains(toolResult, "log store unavailable") {
		t.Fatalf("tool result = %q, want the generic failure", toolResult)
	}

	// The adapter's underlying error is logged server-side with the cluster, status and
	// duration (design §7.3), and the query text stays out of the log.
	logged := serverLog.String()
	for _, want := range []string{
		"status=failed", "dial tcp 10.0.0.1:9200", "cluster=" + conversation.ClusterName,
		"duration_ms=",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("server log is missing %q:\n%s", want, logged)
		}
	}
	if strings.Contains(logged, "connection") {
		t.Fatalf("server log contains the query text:\n%s", logged)
	}

	searches, err := ts.db.ListLogSearches(context.Background(), mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListLogSearches: %v", err)
	}
	if len(searches) != 1 || searches[0].Status != "failed" {
		t.Fatalf("stored searches = %+v, want one failed row", searches)
	}

	events, err := ts.db.ListAudit(context.Background(), 100)
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	found := false
	for _, event := range events {
		if event.Action != "assistant.log_search" {
			continue
		}
		found = true
		var detail map[string]any
		if err := json.Unmarshal(event.Detail, &detail); err != nil {
			t.Fatalf("decode audit detail: %v", err)
		}
		if detail["status"] != "failed" {
			t.Fatalf("audit status = %v, want failed", detail["status"])
		}
		if strings.Contains(string(event.Detail), "dial tcp") {
			t.Fatalf("audit detail contains the underlying error: %s", event.Detail)
		}
	}
	if !found {
		t.Fatal("no assistant.log_search audit event for the failed search")
	}
}

func TestAssistantRunLogToolSetupFailureContinues(t *testing.T) {
	// A configured source whose transport cannot be built must not break chat.
	ts, login, fakeProvider, _, _, conversationID := setupAssistantLogRun(t,
		[]provider.Response{textTurn("Hello without log search.")}, nil, true)
	ts.server.logSourceFactory = func(context.Context, *store.Cluster, store.LogSource) (logsearch.Source, error) {
		return nil, errors.New("kube-api transport is not ready")
	}

	resp := startAssistantRun(t, ts, login, conversationID, "hi")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, "Hello without log search.") {
		t.Fatalf("the run did not continue after the log tool setup failure:\n%s", body)
	}
	request := fakeProvider.requests[0]
	if got := providerToolNames(request.Tools); got != "run_command,ask_user" {
		t.Fatalf("tools = %s, want run_command and ask_user after a source failure", got)
	}
	if strings.Contains(request.System, "## Logs") {
		t.Fatalf("the prompt has a Logs section after a source failure:\n%s", request.System)
	}
}

func TestAssistantRunWithoutLogGrantFallsBackFromLogSearch(t *testing.T) {
	// The model asks for logs even though this user has no log-search grant. The run must
	// not end with an empty answer: the prompt tells the model logs are unavailable, and a
	// defensive fallback informs the user when the model still returns nothing.
	ts, login, fakeProvider, _, conversationID := setupAssistantRunWith(t,
		[]provider.Response{
			logSearchToolTurn("ls-1", validLogSearchInput()),
			textTurn(""),
		}, nil, false)
	_, conversation := loadLogRun(t, ts, conversationID)
	saveTestLogSource(t, ts, conversation.ClusterID, true)
	// Deliberately no addLogSearchGrant: the source exists but the user cannot search it.

	resp := startAssistantRun(t, ts, login, conversationID, "search the logs for errors")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if len(fakeProvider.requests) == 0 {
		t.Fatal("the provider was never called")
	}
	request := fakeProvider.requests[0]
	if got := providerToolNames(request.Tools); got != "run_command,ask_user" {
		t.Fatalf("tools = %s, want run_command and ask_user without a log-search grant", got)
	}
	if !strings.Contains(request.System, "Log search is not available") {
		t.Fatalf("the prompt does not tell the model log search is unavailable:\n%s", request.System)
	}
	if !strings.Contains(body, "Log search is not available") {
		t.Fatalf("the run ended silently instead of informing the user:\n%s", body)
	}

	ctx := context.Background()
	messages, err := ts.db.ListMessages(ctx, mustUUID(t, conversationID))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(messages) == 0 {
		t.Fatal("the conversation has no messages")
	}
	last := messages[len(messages)-1]
	if last.Role != "assistant" || !strings.Contains(string(last.Content), "Log search is not available") {
		t.Fatalf("the fallback was not stored as the last assistant message: %+v", last)
	}
}

func TestAssistantRunWithoutLogSourceHasNoTool(t *testing.T) {
	ts, login, fakeProvider, _, _, conversationID := setupAssistantLogRun(t,
		[]provider.Response{textTurn("Hello.")}, nil, false)

	resp := startAssistantRun(t, ts, login, conversationID, "hi")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	_ = readBody(t, resp)
	if len(fakeProvider.requests) == 0 {
		t.Fatal("the provider was never called")
	}
	request := fakeProvider.requests[0]
	if got := providerToolNames(request.Tools); got != "run_command,ask_user" {
		t.Fatalf("tools = %s, want run_command and ask_user without a log source", got)
	}
	if strings.Contains(request.System, "## Logs") {
		t.Fatalf("the prompt has a Logs section without a log source:\n%s", request.System)
	}
}

func TestSourceForVictoriaLogsAPIProxyUsesTheProvisionerClient(t *testing.T) {
	var gotPath, gotAuth, gotQuery string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if gotPath == "" {
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			gotQuery = r.Form.Get("query")
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/select/logsql/query"):
			// empty JSON-lines body: no hits
		case strings.HasSuffix(r.URL.Path, "/select/logsql/stats_query"):
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"count"},"value":[1,"0"]}]}}`)
		default:
			t.Errorf("unexpected proxy path %s", r.URL.Path)
		}
	}))
	defer proxy.Close()

	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.Header.Set("Authorization", "Bearer provisioner-token")
		return http.DefaultTransport.RoundTrip(clone)
	})}
	backends := &fakeLogBackend{client: client, apiBase: proxy.URL}
	ts := newAPITestServerWithDeps(t, nil, Dependencies{LogBackends: backends})
	cluster, err := ts.db.CreateCluster(context.Background(), store.CreateClusterParams{
		Name: "logs-vl-proxy", AccessMode: store.AccessModeDirect,
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	source := store.LogSource{
		ClusterID: cluster.ID, Kind: logsearch.KindVictoriaLogs, AccessMode: logSourceAccessAPIProxy,
		URL:      "http://vlsingle-victoria-logs.logging.svc:9428",
		AuthType: logSourceAuthNone, FieldMap: json.RawMessage(`{}`), Enabled: true,
	}
	searcher, err := ts.server.sourceFor(context.Background(), cluster, source)
	if err != nil {
		t.Fatalf("sourceFor: %v", err)
	}
	if backends.cluster == nil || backends.cluster.ID != cluster.ID {
		t.Fatalf("backend cluster = %+v, want %s", backends.cluster, cluster.ID)
	}
	result, err := searcher.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeSample,
		Start: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
		Limit: 5,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if result.Total != 0 {
		t.Fatalf("total = %d, want 0", result.Total)
	}
	wantPath := "/api/v1/namespaces/logging/services/vlsingle-victoria-logs:9428/proxy/select/logsql/query"
	if gotPath != wantPath {
		t.Fatalf("path = %q, want %q", gotPath, wantPath)
	}
	if gotAuth != "Bearer provisioner-token" {
		t.Fatalf("Authorization = %q, want the provisioner bearer token", gotAuth)
	}
	wantQuery := `* | fields "_time", "_msg", "namespace", "app", "level", "kubernetes.pod_name", "kubernetes.container_name", "kubernetes.host"`
	if gotQuery != wantQuery {
		t.Fatalf("query = %q\nwant    %q", gotQuery, wantQuery)
	}

	source.Kind = "loki"
	if _, err := ts.server.sourceFor(context.Background(), cluster, source); err == nil ||
		!strings.Contains(err.Error(), "unsupported log source kind") {
		t.Fatalf("unknown kind error = %v", err)
	}
}

func providerToolNames(tools []provider.Tool) string {
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	return strings.Join(names, ",")
}
