package logsearch_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xinnj/k8s-access/internal/logsearch"
)

type recordedVLRequest struct {
	method string
	path   string
	form   url.Values
}

type vlWire struct {
	mu       sync.Mutex
	requests []recordedVLRequest
}

func (w *vlWire) record(r *http.Request) {
	_ = r.ParseForm()
	form := url.Values{}
	for key, values := range r.Form {
		form[key] = append([]string(nil), values...)
	}
	request := recordedVLRequest{method: r.Method, path: r.URL.Path, form: form}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.requests = append(w.requests, request)
}

func (w *vlWire) len() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.requests)
}

func (w *vlWire) at(t *testing.T, index int) recordedVLRequest {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if index < 0 || index >= len(w.requests) {
		t.Fatalf("request %d not recorded; recorded %d request(s)", index, len(w.requests))
	}
	return w.requests[index]
}

func vlDefaults() logsearch.FieldMap {
	return logsearch.DefaultFieldMapForKind(logsearch.KindVictoriaLogs)
}

func newVL(t *testing.T, fields logsearch.FieldMap, handler http.HandlerFunc) (*logsearch.VictoriaLogs, *vlWire) {
	t.Helper()
	wire := &vlWire{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire.record(r)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	source, err := logsearch.NewVictoriaLogs(logsearch.VictoriaLogsConfig{
		BaseURL: server.URL,
		Fields:  fields,
		Client:  server.Client(),
	})
	if err != nil {
		t.Fatalf("NewVictoriaLogs: %v", err)
	}
	return source, wire
}

func writePromCount(w http.ResponseWriter, count string) {
	_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"count"},"value":[1797410,%q]}]}}`, count)
}

func writePromGroups(w http.ResponseWriter, field string, groups ...struct {
	key   string
	count string
}) {
	parts := make([]string, 0, len(groups))
	for _, group := range groups {
		parts = append(parts, fmt.Sprintf(
			`{"metric":{"__name__":"count",%q:%q},"value":[1797410,%q]}`, field, group.key, group.count))
	}
	_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, strings.Join(parts, ","))
}

func TestVictoriaLogsSampleQuery(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/select/logsql/query":
			fmt.Fprintln(w, `{"_time":"2026-12-10T01:02:03.5Z","_msg":"first message","namespace":"my","app":"gitea","level":"error","kubernetes.pod_name":"gitea-1","kubernetes.container_name":"gitea","kubernetes.host":"node-1"}`)
			fmt.Fprintln(w, `{"_time":"2026-12-10T01:00:00Z","_msg":"second message","namespace":"my","app":"gitea"}`)
		case "/select/logsql/stats_query":
			writePromCount(w, "5")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}
	source, wire := newVL(t, vlDefaults(), handler)
	start := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	result, err := source.Search(context.Background(), logsearch.Query{
		Mode:       logsearch.ModeSample,
		Text:       "payment timeout",
		Phrase:     "connection refused",
		Namespaces: []string{"my", "logging"},
		App:        "gitea",
		Level:      "ERROR",
		Start:      start,
		End:        end,
		Limit:      2,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	if got := wire.len(); got != 2 {
		t.Fatalf("requests = %d, want 2 (query + total count)", got)
	}
	queryRequest := wire.at(t, 0)
	if queryRequest.method != http.MethodPost || queryRequest.path != "/select/logsql/query" {
		t.Fatalf("first request = %s %s, want POST /select/logsql/query", queryRequest.method, queryRequest.path)
	}
	wantFilter := `"namespace":in("my", "logging") AND "app":="gitea" AND "level":i("error") AND "_msg":contains_common_case("Payment") AND "_msg":contains_common_case("Timeout") AND "_msg":contains_common_case("Connection refused")`
	wantQuery := wantFilter + ` | fields "_time", "_msg", "namespace", "app", "level", "kubernetes.pod_name", "kubernetes.container_name", "kubernetes.host"`
	if got := queryRequest.form.Get("query"); got != wantQuery {
		t.Fatalf("query = %q\nwant      %q", got, wantQuery)
	}
	if got := queryRequest.form.Get("start"); got != "2026-12-10T01:00:00Z" {
		t.Fatalf("start = %q", got)
	}
	if got := queryRequest.form.Get("end"); got != "2026-12-10T02:00:00Z" {
		t.Fatalf("end = %q", got)
	}
	if got := queryRequest.form.Get("limit"); got != "2" {
		t.Fatalf("limit = %q", got)
	}

	countRequest := wire.at(t, 1)
	if countRequest.method != http.MethodPost || countRequest.path != "/select/logsql/stats_query" {
		t.Fatalf("second request = %s %s, want POST /select/logsql/stats_query", countRequest.method, countRequest.path)
	}
	if got, want := countRequest.form.Get("query"), wantFilter+" | stats count() as count"; got != want {
		t.Fatalf("count query = %q\nwant            %q", got, want)
	}
	if got := countRequest.form.Get("start"); got != "2026-12-10T01:00:00Z" {
		t.Fatalf("count start = %q", got)
	}
	if got := countRequest.form.Get("end"); got != "2026-12-10T02:00:00Z" {
		t.Fatalf("count end = %q", got)
	}

	if result.Mode != logsearch.ModeSample || result.Total != 5 || !result.Exact || !result.Truncated {
		t.Fatalf("result = %+v, want sample total 5 exact truncated", result)
	}
	if result.Coverage != logsearch.CoverageMatched {
		t.Fatalf("coverage = %q, want matched", result.Coverage)
	}
	if len(result.Hits) != 2 {
		t.Fatalf("hits = %d, want 2", len(result.Hits))
	}
	first := result.Hits[0]
	if !first.Time.Equal(time.Date(2026, 12, 10, 1, 2, 3, 500_000_000, time.UTC)) ||
		first.Namespace != "my" || first.App != "gitea" || first.Level != "error" ||
		first.Pod != "gitea-1" || first.Container != "gitea" || first.Host != "node-1" ||
		first.Message != "first message" {
		t.Fatalf("first hit = %+v", first)
	}
	if result.Hits[1].Message != "second message" || result.Hits[1].Pod != "" {
		t.Fatalf("second hit = %+v", result.Hits[1])
	}
}

func TestVictoriaLogsQuotesValuesAndUsesFieldMapOverrides(t *testing.T) {
	fields, err := logsearch.ParseFieldMapForKind(logsearch.KindVictoriaLogs, json.RawMessage(
		`{"time":"ts","message":"message","namespace":"ns","app":"svc","level":"severity"}`))
	if err != nil {
		t.Fatalf("ParseFieldMapForKind: %v", err)
	}
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/select/logsql/query":
			// no matches
		case "/select/logsql/stats_query":
			writePromCount(w, "0")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}
	source, wire := newVL(t, fields, handler)
	result, err := source.Search(context.Background(), logsearch.Query{
		Mode:       logsearch.ModeSample,
		Namespaces: []string{`n"s`},
		App:        `a"b\c`,
		Level:      "WARN",
		Text:       `foo "bar\baz"`,
		Phrase:     `x"y\z`,
		Start:      time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
		End:        time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if result.Total != 0 || result.Coverage != logsearch.CoverageNoLogs {
		t.Fatalf("result = %+v, want zero total and no_logs coverage", result)
	}

	wantQuery := `"ns":in("n\"s") AND "svc":="a\"b\\c" AND "severity":i("warn") AND "message":contains_common_case("Foo") AND "message":contains_common_case("\"bar\\baz\"") AND "message":contains_common_case("X\"y\\z") | fields "ts", "message", "ns", "svc", "severity", "kubernetes.pod_name", "kubernetes.container_name", "kubernetes.host"`
	if got := wire.at(t, 0).form.Get("query"); got != wantQuery {
		t.Fatalf("query = %q\nwant      %q", got, wantQuery)
	}
	// The coverage probe keeps only the namespace scope, using the overridden field.
	wantProbe := `"ns":in("n\"s") | stats count() as count`
	if got := wire.at(t, 2).form.Get("query"); got != wantProbe {
		t.Fatalf("coverage query = %q, want %q", got, wantProbe)
	}
}

func TestVictoriaLogsTextFilterUsesCommonCase(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"lowercase token is title-cased", "timeout", `"_msg":contains_common_case("Timeout")`},
		{"uppercase token is kept", "ERROR", `"_msg":contains_common_case("ERROR")`},
		{"camel case token is title-cased", "confNumber", `"_msg":contains_common_case("ConfNumber")`},
		{"digit token is unchanged", "13501132558", `"_msg":contains_common_case("13501132558")`},
		{"ten uppercase letters stay", "ABCDEFGHIJ", `"_msg":contains_common_case("ABCDEFGHIJ")`},
		{"eleven uppercase letters fall back to a lowercase title form", "ABCDEFGHIJK", `"_msg":contains_common_case("Abcdefghijk")`},
		{"phrase is title-cased", "connection refused", `"_msg":contains_common_case("Connection refused")`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/select/logsql/stats_query" {
					writePromCount(w, "0")
				}
			}
			source, wire := newVL(t, vlDefaults(), handler)
			q := logsearch.Query{
				Mode:  logsearch.ModeSample,
				Start: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
				End:   time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
			}
			if strings.Contains(tc.name, "phrase") {
				q.Phrase = tc.text
			} else {
				q.Text = tc.text
			}
			if _, err := source.Search(context.Background(), q); err != nil {
				t.Fatalf("Search: %v", err)
			}
			got := wire.at(t, 0).form.Get("query")
			if !strings.HasPrefix(got, tc.want+" | fields ") {
				t.Fatalf("query = %q\nwant prefix %q", got, tc.want)
			}
		})
	}
}

func TestVictoriaLogsSampleLimitAndTruncation(t *testing.T) {
	long := strings.Repeat("x", 2000)
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/select/logsql/query":
			fmt.Fprintf(w, `{"_time":"2026-12-10T01:00:00Z","_msg":%q}`+"\n", long)
		case "/select/logsql/stats_query":
			writePromCount(w, "1")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}
	source, wire := newVL(t, vlDefaults(), handler)
	result, err := source.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeSample,
		Start: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got := wire.at(t, 0).form.Get("limit"); got != "20" {
		t.Fatalf("default limit = %q, want 20", got)
	}
	if len(result.Hits) != 1 || len(result.Hits[0].Message) != 1024 || !result.Truncated {
		t.Fatalf("hits = %d, message length = %d, truncated = %v; want one 1KB hit, truncated",
			len(result.Hits), len(result.Hits[0].Message), result.Truncated)
	}
	if result.Total != 1 || !result.Exact {
		t.Fatalf("total = %d exact = %v, want 1 exact", result.Total, result.Exact)
	}

	// A large requested limit is clamped to the platform maximum.
	source2, wire2 := newVL(t, vlDefaults(), handler)
	_, err = source2.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeSample,
		Start: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
		Limit: 99,
	})
	if err != nil {
		t.Fatalf("Search with max limit: %v", err)
	}
	if got := wire2.at(t, 0).form.Get("limit"); got != "50" {
		t.Fatalf("clamped limit = %q, want 50", got)
	}
}

func TestVictoriaLogsCountByApp(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/select/logsql/stats_query" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		if strings.Contains(r.Form.Get("query"), "stats by") {
			writePromGroups(w, "app",
				struct {
					key   string
					count string
				}{"gitea", "7"},
				struct {
					key   string
					count string
				}{"other", "3"},
			)
			return
		}
		writePromCount(w, "12")
	}
	source, wire := newVL(t, vlDefaults(), handler)
	start := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	result, err := source.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeCount,
		App:   "gitea",
		Start: start,
		End:   end,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got := wire.len(); got != 2 {
		t.Fatalf("requests = %d, want 2", got)
	}
	if got, want := wire.at(t, 0).form.Get("query"),
		`"app":="gitea" | stats by ("app") count() as count | sort by (count) desc | limit 20`; got != want {
		t.Fatalf("group query = %q\nwant          %q", got, want)
	}
	if got, want := wire.at(t, 1).form.Get("query"), `"app":="gitea" | stats count() as count`; got != want {
		t.Fatalf("total query = %q, want %q", got, want)
	}
	if result.Mode != logsearch.ModeCount || result.Total != 12 || !result.Exact || result.Coverage != logsearch.CoverageMatched {
		t.Fatalf("result = %+v", result)
	}
	wantBuckets := []logsearch.Bucket{{Key: "gitea", Count: 7}, {Key: "other", Count: 3}}
	if !reflect.DeepEqual(result.Buckets, wantBuckets) {
		t.Fatalf("buckets = %+v, want %+v", result.Buckets, wantBuckets)
	}
}

func TestVictoriaLogsCountByLevelAndNamespaceLimits(t *testing.T) {
	cases := []struct {
		name      string
		groupBy   logsearch.GroupBy
		field     string
		limit     int
		response  string
		wantKey   string
		wantCount int64
	}{
		{
			name: "level", groupBy: logsearch.GroupLevel, field: "level", limit: 10,
			response: `{"status":"success","data":{"resultType":"vector","result":[]}}`,
		},
		{
			name: "namespace", groupBy: logsearch.GroupNamespace, field: "namespace", limit: 20,
			response: `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"count","namespace":"my"},"value":[1,"2"]}]}}`,
			wantKey:  "my", wantCount: 2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.Form.Get("query"), "stats by") {
					_, _ = fmt.Fprint(w, tc.response)
					return
				}
				writePromCount(w, "0")
			}
			source, wire := newVL(t, vlDefaults(), handler)
			result, err := source.Search(context.Background(), logsearch.Query{
				Mode:    logsearch.ModeCount,
				GroupBy: tc.groupBy,
				Start:   time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
				End:     time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
			})
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			wantQuery := fmt.Sprintf(`| stats by ("%s") count() as count | sort by (count) desc | limit %d`, tc.field, tc.limit)
			gotQuery := wire.at(t, 0).form.Get("query")
			if !strings.HasSuffix(gotQuery, wantQuery) {
				t.Fatalf("group query = %q, want suffix %q", gotQuery, wantQuery)
			}
			if len(result.Buckets) > 0 && (result.Buckets[0].Key != tc.wantKey || result.Buckets[0].Count != tc.wantCount) {
				t.Fatalf("buckets = %+v", result.Buckets)
			}
		})
	}
}

func TestVictoriaLogsRejectsUnknownGroupBy(t *testing.T) {
	var calls atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}
	source, _ := newVL(t, vlDefaults(), handler)
	_, err := source.Search(context.Background(), logsearch.Query{
		Mode:    logsearch.ModeCount,
		GroupBy: logsearch.GroupBy("bogus"),
		Start:   time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
		End:     time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported group_by") {
		t.Fatalf("err = %v, want unsupported group_by", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("server called %d times, want 0", calls.Load())
	}
}

func TestVictoriaLogsTimeHistogram(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/select/logsql/hits" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		_, _ = fmt.Fprint(w, `{"hits":[{"fields":{},"timestamps":["2026-12-10T01:00:00Z","2026-12-10T01:05:00Z"],"values":[3,0],"total":3}]}`)
	}
	source, wire := newVL(t, vlDefaults(), handler)
	result, err := source.Search(context.Background(), logsearch.Query{
		Mode:    logsearch.ModeCount,
		GroupBy: logsearch.GroupTime,
		App:     "gitea",
		Start:   time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
		End:     time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got := wire.len(); got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	request := wire.at(t, 0)
	if request.method != http.MethodPost || request.path != "/select/logsql/hits" {
		t.Fatalf("request = %s %s", request.method, request.path)
	}
	if got := request.form.Get("query"); got != `"app":="gitea"` {
		t.Fatalf("query = %q", got)
	}
	if got := request.form.Get("step"); got != "5m" {
		t.Fatalf("step = %q, want 5m", got)
	}
	if result.Total != 3 || !result.Exact || result.Coverage != logsearch.CoverageMatched {
		t.Fatalf("result = %+v", result)
	}
	wantBuckets := []logsearch.Bucket{
		{Time: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC), Count: 3},
		{Time: time.Date(2026, 12, 10, 1, 5, 0, 0, time.UTC), Count: 0},
	}
	if !reflect.DeepEqual(result.Buckets, wantBuckets) {
		t.Fatalf("buckets = %+v, want %+v", result.Buckets, wantBuckets)
	}
}

func TestVictoriaLogsCoverageOnZeroHits(t *testing.T) {
	start := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	query := logsearch.Query{
		Mode:       logsearch.ModeSample,
		Namespaces: []string{"my"},
		App:        "gitea",
		Level:      "ERROR",
		Text:       "timeout",
		Phrase:     "connection refused",
		Start:      start,
		End:        end,
	}

	t.Run("no match", func(t *testing.T) {
		var statsCalls atomic.Int32
		handler := func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/select/logsql/query":
				// empty body: no hits
			case "/select/logsql/stats_query":
				if statsCalls.Add(1) == 1 {
					writePromCount(w, "0")
					return
				}
				writePromCount(w, "3")
			}
		}
		source, wire := newVL(t, vlDefaults(), handler)
		result, err := source.Search(context.Background(), query)
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if result.Total != 0 || result.Coverage != logsearch.CoverageNoMatch {
			t.Fatalf("result = %+v, want coverage no_match", result)
		}
		if got := wire.len(); got != 3 {
			t.Fatalf("requests = %d, want 3", got)
		}
		wantProbe := `"namespace":in("my") | stats count() as count`
		if got := wire.at(t, 2).form.Get("query"); got != wantProbe {
			t.Fatalf("coverage query = %q, want %q", got, wantProbe)
		}
	})

	t.Run("no logs", func(t *testing.T) {
		handler := func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/select/logsql/query", "/select/logsql/stats_query":
				if r.URL.Path == "/select/logsql/stats_query" {
					writePromCount(w, "0")
				}
			}
		}
		source, _ := newVL(t, vlDefaults(), handler)
		result, err := source.Search(context.Background(), query)
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if result.Total != 0 || result.Coverage != logsearch.CoverageNoLogs {
			t.Fatalf("result = %+v, want coverage no_logs", result)
		}
	})

	t.Run("probe failure is unknown", func(t *testing.T) {
		var statsCalls atomic.Int32
		handler := func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/select/logsql/query":
			case "/select/logsql/stats_query":
				if statsCalls.Add(1) == 1 {
					writePromCount(w, "0")
					return
				}
				http.Error(w, "probe failed", http.StatusServiceUnavailable)
			}
		}
		source, _ := newVL(t, vlDefaults(), handler)
		result, err := source.Search(context.Background(), query)
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if result.Total != 0 || result.Coverage != logsearch.CoverageUnknown {
			t.Fatalf("result = %+v, want coverage unknown", result)
		}
	})
}

func TestVictoriaLogsUnavailable(t *testing.T) {
	t.Run("non-2xx hides url and body", func(t *testing.T) {
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, "secret-body-marker")
		}
		source, _ := newVL(t, vlDefaults(), handler)
		_, err := source.Search(context.Background(), logsearch.Query{
			Mode:  logsearch.ModeSample,
			Start: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
			End:   time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
		})
		if !errors.Is(err, logsearch.ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
		if strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "secret-body-marker") {
			t.Fatalf("error leaks response details: %v", err)
		}
	})

	t.Run("malformed query response", func(t *testing.T) {
		handler := func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, "not json")
		}
		source, _ := newVL(t, vlDefaults(), handler)
		_, err := source.Search(context.Background(), logsearch.Query{
			Mode:  logsearch.ModeSample,
			Start: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
			End:   time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
		})
		if !errors.Is(err, logsearch.ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})

	t.Run("failed stats status", func(t *testing.T) {
		handler := func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/select/logsql/query":
			case "/select/logsql/stats_query":
				_, _ = fmt.Fprint(w, `{"status":"error"}`)
			}
		}
		source, _ := newVL(t, vlDefaults(), handler)
		_, err := source.Search(context.Background(), logsearch.Query{
			Mode:  logsearch.ModeSample,
			Start: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
			End:   time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
		})
		if !errors.Is(err, logsearch.ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(500 * time.Millisecond):
			}
		}))
		defer server.Close()
		source, err := logsearch.NewVictoriaLogs(logsearch.VictoriaLogsConfig{
			BaseURL: server.URL, Fields: vlDefaults(), Client: server.Client(),
		})
		if err != nil {
			t.Fatalf("NewVictoriaLogs: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err = source.Search(ctx, logsearch.Query{
			Mode:  logsearch.ModeSample,
			Start: time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC),
			End:   time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC),
		})
		if !errors.Is(err, logsearch.ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
		if !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("error = %v, want a timeout", err)
		}
	})
}

func TestVictoriaLogsCheck(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		handler := func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/health":
				_, _ = fmt.Fprint(w, "OK\n")
			case "/metrics":
				fmt.Fprintln(w, `# HELP vm_app_version app version`)
				fmt.Fprintln(w, `vm_app_version{version="victoria-logs-20261211-030038-tags-v1.56.0", short_version="v1.56.0"} 1`)
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		}
		source, wire := newVL(t, vlDefaults(), handler)
		info, err := source.Check(context.Background())
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		want := logsearch.Info{Product: logsearch.KindVictoriaLogs, Version: "v1.56.0", Status: "ok"}
		if info != want {
			t.Fatalf("info = %+v, want %+v", info, want)
		}
		if got := wire.len(); got != 2 {
			t.Fatalf("requests = %d, want 2", got)
		}
		if req := wire.at(t, 0); req.method != http.MethodGet || req.path != "/health" {
			t.Fatalf("first request = %s %s", req.method, req.path)
		}
		if req := wire.at(t, 1); req.method != http.MethodGet || req.path != "/metrics" {
			t.Fatalf("second request = %s %s", req.method, req.path)
		}
	})

	t.Run("version falls back to version label", func(t *testing.T) {
		handler := func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				_, _ = fmt.Fprint(w, "OK")
				return
			}
			fmt.Fprintln(w, `vm_app_version{version="victoria-logs-v9.9.9"} 1`)
		}
		source, _ := newVL(t, vlDefaults(), handler)
		info, err := source.Check(context.Background())
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		if info.Version != "victoria-logs-v9.9.9" {
			t.Fatalf("version = %q", info.Version)
		}
	})

	failures := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "health body not OK",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, "degraded")
			},
		},
		{
			name: "health status error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "down", http.StatusInternalServerError)
			},
		},
		{
			name: "metrics status error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					_, _ = fmt.Fprint(w, "OK")
					return
				}
				http.Error(w, "down", http.StatusInternalServerError)
			},
		},
		{
			name: "metrics missing version",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					_, _ = fmt.Fprint(w, "OK")
					return
				}
				fmt.Fprintln(w, `some_metric 1`)
			},
		},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			source, _ := newVL(t, vlDefaults(), tc.handler)
			if _, err := source.Check(context.Background()); !errors.Is(err, logsearch.ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
		})
	}
}

func TestVictoriaLogsRejectsBadConfig(t *testing.T) {
	badFields := vlDefaults()
	badFields.Message = "bad field!"
	cases := []struct {
		name string
		cfg  logsearch.VictoriaLogsConfig
	}{
		{"bad scheme", logsearch.VictoriaLogsConfig{BaseURL: "ftp://store:9428", Fields: vlDefaults(), Client: http.DefaultClient}},
		{"no host", logsearch.VictoriaLogsConfig{BaseURL: "http://", Fields: vlDefaults(), Client: http.DefaultClient}},
		{"bad field map", logsearch.VictoriaLogsConfig{BaseURL: "http://store:9428", Fields: badFields, Client: http.DefaultClient}},
		{"nil client", logsearch.VictoriaLogsConfig{BaseURL: "http://store:9428", Fields: vlDefaults()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := logsearch.NewVictoriaLogs(tc.cfg); err == nil {
				t.Fatal("NewVictoriaLogs accepted an invalid config")
			}
		})
	}
}

func TestFieldMapForKind(t *testing.T) {
	if !reflect.DeepEqual(logsearch.DefaultFieldMapForKind(logsearch.KindElasticsearch), logsearch.DefaultFieldMap()) {
		t.Fatal("elasticsearch field map changed")
	}
	if !reflect.DeepEqual(logsearch.DefaultFieldMapForKind(""), logsearch.DefaultFieldMap()) {
		t.Fatal("empty kind must use the elasticsearch defaults")
	}
	if !reflect.DeepEqual(logsearch.DefaultFieldMapForKind("opensearch"), logsearch.DefaultFieldMap()) {
		t.Fatal("unknown kind must use the elasticsearch defaults")
	}
	wantVL := logsearch.FieldMap{
		Time:             "_time",
		Message:          "_msg",
		Namespace:        "namespace",
		NamespaceKeyword: "namespace",
		App:              "app",
		AppKeyword:       "app",
		Level:            "level",
		Pod:              "kubernetes.pod_name",
		Container:        "kubernetes.container_name",
		Host:             "kubernetes.host",
	}
	if got := logsearch.DefaultFieldMapForKind(logsearch.KindVictoriaLogs); got != wantVL {
		t.Fatalf("VictoriaLogs defaults = %+v, want %+v", got, wantVL)
	}
	overlaid, err := logsearch.ParseFieldMapForKind(logsearch.KindVictoriaLogs,
		json.RawMessage(`{"time":"ts","message":"body"}`))
	if err != nil {
		t.Fatalf("ParseFieldMapForKind: %v", err)
	}
	if overlaid.Time != "ts" || overlaid.Message != "body" || overlaid.Namespace != "namespace" {
		t.Fatalf("overlaid map = %+v", overlaid)
	}
	if _, err := logsearch.ParseFieldMapForKind(logsearch.KindVictoriaLogs,
		json.RawMessage(`{"nope":"x"}`)); err == nil {
		t.Fatal("unknown field-map key was accepted")
	}
	// The legacy parser still uses Elasticsearch defaults.
	legacy, err := logsearch.ParseFieldMap(nil)
	if err != nil || !reflect.DeepEqual(legacy, logsearch.DefaultFieldMap()) {
		t.Fatalf("ParseFieldMap(nil) = %+v, %v", legacy, err)
	}
}
