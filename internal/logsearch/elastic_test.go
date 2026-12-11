package logsearch_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/logsearch"
)

// wireRequest is one request the adapter sent, decoded for assertions.
type wireRequest struct {
	path string
	body map[string]any
}

// wireLog records the requests a test server receives.
type wireLog struct {
	mu       sync.Mutex
	requests []wireRequest
}

func (l *wireLog) record(r *http.Request) {
	request := wireRequest{path: r.URL.Path}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&request.body)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.requests = append(l.requests, request)
}

func (l *wireLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.requests)
}

func (l *wireLog) request(t *testing.T, index int) wireRequest {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if index < 0 || index >= len(l.requests) {
		t.Fatalf("request %d not recorded; recorded %d request(s)", index, len(l.requests))
	}
	return l.requests[index]
}

func writeJSON(w http.ResponseWriter, value any) {
	_ = json.NewEncoder(w).Encode(value)
}

func defaultConfig(server *httptest.Server) logsearch.ElasticConfig {
	return logsearch.ElasticConfig{
		BaseURL:      server.URL,
		IndexPattern: "logstash-*",
		Fields:       logsearch.DefaultFieldMap(),
		Client:       server.Client(),
	}
}

func newElastic(t *testing.T, cfg logsearch.ElasticConfig) *logsearch.Elastic {
	t.Helper()
	elastic, err := logsearch.NewElastic(cfg)
	if err != nil {
		t.Fatalf("NewElastic: %v", err)
	}
	return elastic
}

func sampleQuery() logsearch.Query {
	return logsearch.Query{
		Mode:       logsearch.ModeSample,
		Text:       "payment timeout",
		Namespaces: []string{"my"},
		Start:      time.Unix(100, 0),
		End:        time.Unix(200, 0),
		Limit:      20,
	}
}

// at walks an object path in a decoded JSON document.
func at(t *testing.T, value any, path ...string) any {
	t.Helper()
	for _, key := range path {
		object, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("at %v: %q is %T, want an object", path, key, value)
		}
		value, ok = object[key]
		if !ok {
			t.Fatalf("at %v: key %q is missing", path, key)
		}
	}
	return value
}

func objectAt(t *testing.T, value any, path ...string) map[string]any {
	t.Helper()
	node := at(t, value, path...)
	object, ok := node.(map[string]any)
	if !ok {
		t.Fatalf("object at %v is %T, want an object", path, node)
	}
	return object
}

func arrayAt(t *testing.T, value any, path ...string) []any {
	t.Helper()
	node := at(t, value, path...)
	array, ok := node.([]any)
	if !ok {
		t.Fatalf("array at %v is %T, want an array", path, node)
	}
	return array
}

func checkEqual(t *testing.T, got, want any, what string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %#v, want %#v", what, got, want)
	}
}

func TestElasticSampleQuery(t *testing.T) {
	var log wireLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		io.WriteString(w, `{"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_source":{"@timestamp":"2026-12-10T10:32:01Z","namespace":"my","app":"order","log":"payment timeout"}}]}}`)
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	result, err := elastic.Search(context.Background(), sampleQuery())
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	request := log.request(t, 0)
	checkEqual(t, request.path, "/logstash-*/_search", "request path")
	body := request.body
	checkEqual(t, at(t, body, "size"), float64(20), "size")
	checkEqual(t, at(t, body, "track_total_hits"), float64(10000), "track_total_hits")
	checkEqual(t, at(t, body, "_source"), []any{
		"@timestamp", "namespace", "app", "level", "log",
		"kubernetes.pod_name", "kubernetes.container_name", "kubernetes.host",
	}, "_source")
	checkEqual(t, objectAt(t, arrayAt(t, body, "sort")[0])["@timestamp"], "desc", "sort")

	filters := arrayAt(t, body, "query", "bool", "filter")
	if len(filters) != 2 {
		t.Fatalf("bool.filter has %d clause(s), want 2", len(filters))
	}
	checkEqual(t, at(t, filters[0], "range", "@timestamp", "gte"), "1970-01-01T00:01:40Z", "range.gte")
	checkEqual(t, at(t, filters[0], "range", "@timestamp", "lte"), "1970-01-01T00:03:20Z", "range.lte")
	checkEqual(t, at(t, filters[1], "terms", "namespace.keyword"), []any{"my"}, "namespace terms")

	must := arrayAt(t, body, "query", "bool", "must")
	checkEqual(t, at(t, must[0], "match", "log", "query"), "payment timeout", "match query")
	checkEqual(t, at(t, must[0], "match", "log", "operator"), "and", "match operator")

	checkEqual(t, result.Mode, logsearch.ModeSample, "result mode")
	checkEqual(t, result.Total, int64(1), "total")
	if !result.Exact {
		t.Fatalf("Exact = false, want true")
	}
	if len(result.Hits) != 1 {
		t.Fatalf("len(Hits) = %d, want 1", len(result.Hits))
	}
	hit := result.Hits[0]
	checkEqual(t, hit.Namespace, "my", "hit namespace")
	checkEqual(t, hit.App, "order", "hit app")
	checkEqual(t, hit.Message, "payment timeout", "hit message")
	if !hit.Time.Equal(time.Date(2026, 12, 10, 10, 32, 1, 0, time.UTC)) {
		t.Fatalf("hit time = %v, want 2026-12-10T10:32:01Z", hit.Time)
	}
	checkEqual(t, result.Coverage, logsearch.CoverageMatched, "coverage")
	if result.Truncated {
		t.Fatalf("Truncated = true, want false")
	}
}

func TestElasticSampleDefaults(t *testing.T) {
	var log wireLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		writeJSON(w, map[string]any{
			"hits": map[string]any{
				"total": map[string]any{"value": 1, "relation": "eq"},
				"hits":  []any{map[string]any{"_source": map[string]any{}}},
			},
		})
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	if _, err := elastic.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeSample,
		App:   "order",
		Level: "ERROR",
		Start: time.Unix(0, 0),
		End:   time.Unix(60, 0),
	}); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if log.count() != 1 {
		t.Fatalf("requests = %d, want 1", log.count())
	}
	body := log.request(t, 0).body
	checkEqual(t, at(t, body, "size"), float64(20), "default size")
	filters := arrayAt(t, body, "query", "bool", "filter")
	if len(filters) != 3 {
		t.Fatalf("bool.filter has %d clause(s), want 3 (range, app, level)", len(filters))
	}
	checkEqual(t, at(t, filters[1], "term", "app.keyword"), "order", "app term")
	checkEqual(t, at(t, filters[2], "term", "level"), "ERROR", "level term")
	if _, ok := objectAt(t, body, "query", "bool")["must"]; ok {
		t.Fatalf("bool.must is present without text or phrase")
	}
}

func TestElasticCountQuery(t *testing.T) {
	var log wireLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		io.WriteString(w, `{"hits":{"total":{"value":3,"relation":"eq"},"hits":[]},"aggregations":{"group":{"buckets":[{"key":"order","doc_count":2},{"key":"payment","doc_count":1}]}}}`)
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	result, err := elastic.Search(context.Background(), logsearch.Query{
		Mode:       logsearch.ModeCount,
		GroupBy:    logsearch.GroupApp,
		Namespaces: []string{"my"},
		Start:      time.Unix(100, 0),
		End:        time.Unix(200, 0),
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	body := log.request(t, 0).body
	checkEqual(t, at(t, body, "size"), float64(0), "size")
	checkEqual(t, at(t, body, "aggs", "group", "terms", "field"), "app.keyword", "terms field")
	checkEqual(t, at(t, body, "aggs", "group", "terms", "size"), float64(20), "terms size")
	if _, ok := body["_source"]; ok {
		t.Fatalf("count request carries _source")
	}

	checkEqual(t, result.Mode, logsearch.ModeCount, "result mode")
	checkEqual(t, result.Total, int64(3), "total")
	if !result.Exact {
		t.Fatalf("Exact = false, want true")
	}
	checkEqual(t, result.Coverage, logsearch.CoverageMatched, "coverage")
	if len(result.Buckets) != 2 {
		t.Fatalf("len(Buckets) = %d, want 2", len(result.Buckets))
	}
	checkEqual(t, result.Buckets[0].Key, "order", "bucket 0 key")
	checkEqual(t, result.Buckets[0].Count, int64(2), "bucket 0 count")
	checkEqual(t, result.Buckets[1].Key, "payment", "bucket 1 key")
	checkEqual(t, result.Buckets[1].Count, int64(1), "bucket 1 count")
}

func TestElasticLevelGrouping(t *testing.T) {
	var log wireLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		writeJSON(w, map[string]any{
			"hits":         map[string]any{"total": map[string]any{"value": 1, "relation": "eq"}, "hits": []any{}},
			"aggregations": map[string]any{"group": map[string]any{"buckets": []any{map[string]any{"key": "ERROR", "doc_count": 1}}}},
		})
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	result, err := elastic.Search(context.Background(), logsearch.Query{
		Mode:    logsearch.ModeCount,
		GroupBy: logsearch.GroupLevel,
		Start:   time.Unix(0, 0),
		End:     time.Unix(60, 0),
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	body := log.request(t, 0).body
	checkEqual(t, at(t, body, "aggs", "group", "terms", "field"), "level", "terms field")
	checkEqual(t, at(t, body, "aggs", "group", "terms", "size"), float64(10), "terms size")
	if len(result.Buckets) != 1 || result.Buckets[0].Key != "ERROR" {
		t.Fatalf("buckets = %#v, want one ERROR bucket", result.Buckets)
	}
}

func TestElasticCountDefaultsToApp(t *testing.T) {
	var log wireLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		writeJSON(w, map[string]any{
			"hits":         map[string]any{"total": map[string]any{"value": 1, "relation": "eq"}, "hits": []any{}},
			"aggregations": map[string]any{"group": map[string]any{"buckets": []any{}}},
		})
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	if _, err := elastic.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeCount,
		Start: time.Unix(0, 0),
		End:   time.Unix(60, 0),
	}); err != nil {
		t.Fatalf("Search: %v", err)
	}
	body := log.request(t, 0).body
	checkEqual(t, at(t, body, "aggs", "group", "terms", "field"), "app.keyword", "default terms field")
}

func TestElasticTimeHistogram(t *testing.T) {
	var log wireLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		io.WriteString(w, `{"hits":{"total":{"value":4,"relation":"eq"},"hits":[]},"aggregations":{"group":{"buckets":[{"key":1765363321000,"doc_count":3},{"key":1765363381000,"doc_count":1}]}}}`)
	}))
	defer server.Close()

	start := time.Unix(1765363200, 0)
	elastic := newElastic(t, defaultConfig(server))
	result, err := elastic.Search(context.Background(), logsearch.Query{
		Mode:    logsearch.ModeCount,
		GroupBy: logsearch.GroupTime,
		Start:   start,
		End:     start.Add(30 * time.Minute),
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	body := log.request(t, 0).body
	checkEqual(t, at(t, body, "aggs", "group", "date_histogram", "field"), "@timestamp", "histogram field")
	checkEqual(t, at(t, body, "aggs", "group", "date_histogram", "fixed_interval"), "1m", "histogram interval")
	checkEqual(t, at(t, body, "aggs", "group", "date_histogram", "min_doc_count"), float64(0), "histogram min_doc_count")

	if len(result.Buckets) != 2 {
		t.Fatalf("len(Buckets) = %d, want 2", len(result.Buckets))
	}
	if got := result.Buckets[0].Time.UnixMilli(); got != 1765363321000 {
		t.Fatalf("bucket 0 time = %d ms, want 1765363321000 ms", got)
	}
	checkEqual(t, result.Buckets[0].Key, "", "histogram bucket key")
	checkEqual(t, result.Buckets[0].Count, int64(3), "bucket 0 count")

	intervals := []struct {
		name   string
		window time.Duration
		want   string
	}{
		{"30m", 30 * time.Minute, "1m"},
		{"2h", 2 * time.Hour, "5m"},
		{"3d", 72 * time.Hour, "6h"},
		{"30d", 30 * 24 * time.Hour, "1d"},
	}
	for _, tc := range intervals {
		t.Run(tc.name, func(t *testing.T) {
			var inner wireLog
			innerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				inner.record(r)
				io.WriteString(w, `{"hits":{"total":{"value":1,"relation":"eq"},"hits":[]},"aggregations":{"group":{"buckets":[]}}}`)
			}))
			defer innerServer.Close()

			innerElastic := newElastic(t, defaultConfig(innerServer))
			if _, err := innerElastic.Search(context.Background(), logsearch.Query{
				Mode:    logsearch.ModeCount,
				GroupBy: logsearch.GroupTime,
				Start:   time.Unix(0, 0),
				End:     time.Unix(0, 0).Add(tc.window),
			}); err != nil {
				t.Fatalf("Search: %v", err)
			}
			body := inner.request(t, 0).body
			checkEqual(t, at(t, body, "aggs", "group", "date_histogram", "fixed_interval"), tc.want, "histogram interval")
		})
	}
}

func TestElasticRejectsUnknownGroupBy(t *testing.T) {
	var log wireLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	if _, err := elastic.Search(context.Background(), logsearch.Query{
		Mode:    logsearch.ModeCount,
		GroupBy: logsearch.GroupBy("pod"),
		Start:   time.Unix(0, 0),
		End:     time.Unix(60, 0),
	}); err == nil {
		t.Fatalf("Search accepted group_by=pod")
	}
	if log.count() != 0 {
		t.Fatalf("requests = %d, want 0", log.count())
	}
}

func TestElasticPhraseFilter(t *testing.T) {
	t.Run("phrase only", func(t *testing.T) {
		var log wireLog
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.record(r)
			io.WriteString(w, `{"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_source":{"log":"payment timeout"}}]}}`)
		}))
		defer server.Close()

		elastic := newElastic(t, defaultConfig(server))
		if _, err := elastic.Search(context.Background(), logsearch.Query{
			Mode:   logsearch.ModeSample,
			Phrase: "payment timeout",
			Start:  time.Unix(0, 0),
			End:    time.Unix(60, 0),
			Limit:  5,
		}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		must := arrayAt(t, log.request(t, 0).body, "query", "bool", "must")
		if len(must) != 1 {
			t.Fatalf("len(must) = %d, want 1", len(must))
		}
		checkEqual(t, at(t, must[0], "match_phrase", "log", "query"), "payment timeout", "match_phrase query")
		if _, ok := objectAt(t, must[0])["match"]; ok {
			t.Fatalf("phrase-only query also sends a match clause")
		}
	})

	t.Run("text and phrase", func(t *testing.T) {
		var log wireLog
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			log.record(r)
			io.WriteString(w, `{"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_source":{"log":"payment timeout"}}]}}`)
		}))
		defer server.Close()

		elastic := newElastic(t, defaultConfig(server))
		if _, err := elastic.Search(context.Background(), logsearch.Query{
			Mode:   logsearch.ModeSample,
			Text:   "payment",
			Phrase: "payment timeout",
			Start:  time.Unix(0, 0),
			End:    time.Unix(60, 0),
		}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		must := arrayAt(t, log.request(t, 0).body, "query", "bool", "must")
		if len(must) != 2 {
			t.Fatalf("len(must) = %d, want 2", len(must))
		}
		checkEqual(t, at(t, must[0], "match", "log", "query"), "payment", "match query")
		checkEqual(t, at(t, must[1], "match_phrase", "log", "query"), "payment timeout", "match_phrase query")
	})
}

func TestElasticCoverageOnZeroHits(t *testing.T) {
	cases := []struct {
		name        string
		secondTotal int
		want        logsearch.Coverage
	}{
		{"logs exist but none match", 3, logsearch.CoverageNoMatch},
		{"no logs at all", 0, logsearch.CoverageNoLogs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log wireLog
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.record(r)
				if calls.Add(1) == 1 {
					io.WriteString(w, `{"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`)
					return
				}
				writeJSON(w, map[string]any{"hits": map[string]any{
					"total": map[string]any{"value": tc.secondTotal, "relation": "eq"},
					"hits":  []any{},
				}})
			}))
			defer server.Close()

			// The query carries app and level filters: coverage asks whether the
			// scope has any logs at all, so those filters must not hide real logs.
			query := sampleQuery()
			query.App = "order-service"
			query.Level = "ERROR"
			elastic := newElastic(t, defaultConfig(server))
			result, err := elastic.Search(context.Background(), query)
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			checkEqual(t, result.Total, int64(0), "total")
			if len(result.Hits) != 0 {
				t.Fatalf("len(Hits) = %d, want 0", len(result.Hits))
			}
			checkEqual(t, result.Coverage, tc.want, "coverage")
			if log.count() != 2 {
				t.Fatalf("requests = %d, want 2", log.count())
			}

			second := log.request(t, 1)
			checkEqual(t, second.path, "/logstash-*/_search", "coverage path")
			checkEqual(t, at(t, second.body, "size"), float64(0), "coverage size")
			checkEqual(t, at(t, second.body, "track_total_hits"), float64(10000), "coverage track_total_hits")
			if _, ok := objectAt(t, second.body, "query", "bool")["must"]; ok {
				t.Fatalf("coverage query still has bool.must")
			}
			filters := arrayAt(t, second.body, "query", "bool", "filter")
			if len(filters) != 2 {
				t.Fatalf("coverage bool.filter has %d clause(s), want 2", len(filters))
			}
			if _, ok := second.body["aggs"]; ok {
				t.Fatalf("coverage query carries aggs")
			}
		})
	}
}

func TestElasticCoverageUnknownOnFailedProbe(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			io.WriteString(w, `{"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`)
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	result, err := elastic.Search(context.Background(), sampleQuery())
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	checkEqual(t, result.Coverage, logsearch.CoverageUnknown, "coverage")
}

func TestElasticCapsLongMessages(t *testing.T) {
	message := strings.Repeat("a", 10*1024)
	var log wireLog
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		writeJSON(w, map[string]any{
			"hits": map[string]any{
				"total": map[string]any{"value": 1, "relation": "eq"},
				"hits": []any{map[string]any{"_source": map[string]any{
					"@timestamp": "2026-12-10T10:32:01Z",
					"log":        message,
				}}},
			},
		})
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	result, err := elastic.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeSample,
		Start: time.Unix(0, 0),
		End:   time.Unix(60, 0),
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(result.Hits) != 1 {
		t.Fatalf("len(Hits) = %d, want 1", len(result.Hits))
	}
	checkEqual(t, len(result.Hits[0].Message), 1024, "message length")
	if !result.Truncated {
		t.Fatalf("Truncated = false, want true")
	}
}

func TestElasticClampsSampleLimit(t *testing.T) {
	hits := make([]any, 50)
	for i := range hits {
		hits[i] = map[string]any{"_source": map[string]any{"log": "line"}}
	}
	cases := []struct {
		name     string
		limit    int
		wantSize float64
	}{
		{"over the cap", 500, 50},
		{"at the cap", 50, 50},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log wireLog
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.record(r)
				writeJSON(w, map[string]any{"hits": map[string]any{
					"total": map[string]any{"value": 500, "relation": "gte"},
					"hits":  hits,
				}})
			}))
			defer server.Close()

			elastic := newElastic(t, defaultConfig(server))
			result, err := elastic.Search(context.Background(), logsearch.Query{
				Mode:  logsearch.ModeSample,
				Start: time.Unix(0, 0),
				End:   time.Unix(60, 0),
				Limit: tc.limit,
			})
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			checkEqual(t, at(t, log.request(t, 0).body, "size"), tc.wantSize, "size")
			if len(result.Hits) > 50 {
				t.Fatalf("len(Hits) = %d, want at most 50", len(result.Hits))
			}
			if !result.Truncated {
				t.Fatalf("Truncated = false, want true for a gte total")
			}
		})
	}
}

func TestElasticTruncatesAtRuneBoundary(t *testing.T) {
	cases := []struct {
		name    string
		message string
		want    string
	}{
		{
			name:    "two-byte rune straddles the cap",
			message: strings.Repeat("a", 1023) + "é" + "tail",
			want:    strings.Repeat("a", 1023),
		},
		{
			name:    "three-byte rune straddles the cap",
			message: strings.Repeat("a", 1022) + "€" + "tail",
			want:    strings.Repeat("a", 1022),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log wireLog
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.record(r)
				writeJSON(w, map[string]any{"hits": map[string]any{
					"total": map[string]any{"value": 1, "relation": "eq"},
					"hits":  []any{map[string]any{"_source": map[string]any{"log": tc.message}}},
				}})
			}))
			defer server.Close()

			elastic := newElastic(t, defaultConfig(server))
			result, err := elastic.Search(context.Background(), logsearch.Query{
				Mode:  logsearch.ModeSample,
				Start: time.Unix(0, 0),
				End:   time.Unix(60, 0),
			})
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			if len(result.Hits) != 1 {
				t.Fatalf("len(Hits) = %d, want 1", len(result.Hits))
			}
			got := result.Hits[0].Message
			checkEqual(t, got, tc.want, "message")
			if len(got) > 1024 {
				t.Fatalf("len(message) = %d, want at most 1024 bytes", len(got))
			}
			if !utf8.ValidString(got) {
				t.Fatalf("message is not valid UTF-8: %q", got)
			}
			if !result.Truncated {
				t.Fatalf("Truncated = false, want true")
			}
		})
	}
}

func TestElasticMarksTruncatedWhenMoreHitsExist(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"hits": map[string]any{
				"total": map[string]any{"value": 9, "relation": "eq"},
				"hits":  []any{map[string]any{"_source": map[string]any{"log": "one"}}},
			},
		})
	}))
	defer server.Close()

	elastic := newElastic(t, defaultConfig(server))
	result, err := elastic.Search(context.Background(), logsearch.Query{
		Mode:  logsearch.ModeSample,
		Start: time.Unix(0, 0),
		End:   time.Unix(60, 0),
		Limit: 1,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !result.Truncated {
		t.Fatalf("Truncated = false, want true when total 9 and only 1 hit returned")
	}
}

type authAddingTransport struct {
	adapterAuthorization string
}

func (t *authAddingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// Record what the adapter itself set before the caller's transport adds auth.
	t.adapterAuthorization = r.Header.Get("Authorization")
	r.Header.Set("Authorization", "ApiKey secret")
	return http.DefaultTransport.RoundTrip(r)
}

func TestElasticUsesSuppliedBaseAndClient(t *testing.T) {
	transport := &authAddingTransport{}
	var handlerAuthorization, handlerPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerAuthorization = r.Header.Get("Authorization")
		handlerPath = r.URL.Path
		io.WriteString(w, `{"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_source":{}}]}}`)
	}))
	defer server.Close()

	cfg := defaultConfig(server)
	cfg.Client = &http.Client{Transport: transport}
	elastic := newElastic(t, cfg)
	if _, err := elastic.Search(context.Background(), sampleQuery()); err != nil {
		t.Fatalf("Search: %v", err)
	}

	checkEqual(t, transport.adapterAuthorization, "", "adapter Authorization header")
	checkEqual(t, handlerAuthorization, "ApiKey secret", "handler Authorization header")
	checkEqual(t, handlerPath, "/logstash-*/_search", "request path")
}

func TestElasticRejectsBadConfig(t *testing.T) {
	validFields := logsearch.DefaultFieldMap()
	badFields := logsearch.DefaultFieldMap()
	badFields.Message = "bad field"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	cases := []struct {
		name   string
		mutate func(*logsearch.ElasticConfig)
	}{
		{"empty base URL", func(c *logsearch.ElasticConfig) { c.BaseURL = "" }},
		{"non-http scheme", func(c *logsearch.ElasticConfig) { c.BaseURL = "ftp://example.com" }},
		{"missing host", func(c *logsearch.ElasticConfig) { c.BaseURL = "http://" }},
		{"bad index pattern", func(c *logsearch.ElasticConfig) { c.IndexPattern = "log stash" }},
		{"bad field name", func(c *logsearch.ElasticConfig) { c.Fields = badFields }},
		{"incomplete field map", func(c *logsearch.ElasticConfig) { c.Fields = logsearch.FieldMap{} }},
		{"nil client", func(c *logsearch.ElasticConfig) { c.Client = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := logsearch.ElasticConfig{
				BaseURL:      server.URL,
				IndexPattern: "logstash-*",
				Fields:       validFields,
				Client:       server.Client(),
			}
			tc.mutate(&cfg)
			elastic, err := logsearch.NewElastic(cfg)
			if err == nil {
				t.Fatalf("NewElastic accepted a bad config")
			}
			if elastic != nil {
				t.Fatalf("NewElastic returned an adapter together with an error")
			}
		})
	}
}

func checkUnavailable(t *testing.T, err error, baseURL string) {
	t.Helper()
	if err == nil {
		t.Fatalf("Search succeeded, want an error")
	}
	if !errors.Is(err, logsearch.ErrUnavailable) {
		t.Fatalf("error %v does not wrap ErrUnavailable", err)
	}
	if strings.Contains(err.Error(), baseURL) {
		t.Fatalf("error %v includes the base URL %q", err, baseURL)
	}
}

func TestElasticUnavailable(t *testing.T) {
	t.Run("status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "internal secret detail", http.StatusInternalServerError)
		}))
		defer server.Close()

		elastic := newElastic(t, defaultConfig(server))
		_, err := elastic.Search(context.Background(), sampleQuery())
		checkUnavailable(t, err, server.URL)
		if strings.Contains(err.Error(), "internal secret detail") {
			t.Fatalf("error leaks the response body: %v", err)
		}
		if !strings.Contains(err.Error(), "500") {
			t.Fatalf("error does not mention the status code: %v", err)
		}
	})

	t.Run("connection refused", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		baseURL := server.URL
		server.Close()

		elastic := newElastic(t, logsearch.ElasticConfig{
			BaseURL:      baseURL,
			IndexPattern: "logstash-*",
			Fields:       logsearch.DefaultFieldMap(),
			Client:       &http.Client{},
		})
		_, err := elastic.Search(context.Background(), sampleQuery())
		checkUnavailable(t, err, baseURL)
	})

	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Never answer, but do not outlive Close when the client cancels.
			select {
			case <-r.Context().Done():
			case <-time.After(500 * time.Millisecond):
			}
		}))
		defer server.Close()

		elastic := newElastic(t, defaultConfig(server))
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := elastic.Search(ctx, sampleQuery())
		checkUnavailable(t, err, server.URL)
		if !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("error = %v, want a timeout", err)
		}
	})

	t.Run("malformed JSON", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"hits":`)
		}))
		defer server.Close()

		elastic := newElastic(t, defaultConfig(server))
		_, err := elastic.Search(context.Background(), sampleQuery())
		checkUnavailable(t, err, server.URL)
	})
}

func TestElasticCheck(t *testing.T) {
	cases := []struct {
		name         string
		distribution string
		version      string
		wantProduct  string
	}{
		{"elasticsearch", "", "8.15.0", "elasticsearch"},
		{"opensearch", "opensearch", "2.11.0", "opensearch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log wireLog
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.record(r)
				switch r.URL.Path {
				case "/":
					version := map[string]any{"number": tc.version}
					if tc.distribution != "" {
						version["distribution"] = tc.distribution
					}
					writeJSON(w, map[string]any{"version": version})
				case "/_cluster/health":
					io.WriteString(w, `{"status":"green"}`)
				case "/_cat/indices/logstash-*":
					if got := r.URL.Query().Get("format"); got != "json" {
						t.Errorf("format query = %q, want json", got)
					}
					if got := r.URL.Query().Get("h"); got != "index" {
						t.Errorf("h query = %q, want index", got)
					}
					io.WriteString(w, `[{"index":"logstash-2026.12.10"},{"index":"logstash-2026.12.11"},{"index":"logstash-2026.12.12"}]`)
				default:
					t.Errorf("unexpected path %q", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			elastic := newElastic(t, defaultConfig(server))
			info, err := elastic.Check(context.Background())
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			checkEqual(t, info.Product, tc.wantProduct, "product")
			checkEqual(t, info.Version, tc.version, "version")
			checkEqual(t, info.Status, "green", "status")
			checkEqual(t, info.Indices, 3, "indices")
			if log.count() != 3 {
				t.Fatalf("requests = %d, want 3", log.count())
			}
		})
	}
}

func TestDefaultFieldMap(t *testing.T) {
	want := logsearch.FieldMap{
		Time:             "@timestamp",
		Message:          "log",
		Namespace:        "namespace",
		NamespaceKeyword: "namespace.keyword",
		App:              "app",
		AppKeyword:       "app.keyword",
		Level:            "level",
		Pod:              "kubernetes.pod_name",
		Container:        "kubernetes.container_name",
		Host:             "kubernetes.host",
	}
	checkEqual(t, logsearch.DefaultFieldMap(), want, "DefaultFieldMap")
}

func TestParseFieldMap(t *testing.T) {
	defaults := logsearch.DefaultFieldMap()

	t.Run("nil uses defaults", func(t *testing.T) {
		fields, err := logsearch.ParseFieldMap(nil)
		if err != nil {
			t.Fatalf("ParseFieldMap: %v", err)
		}
		checkEqual(t, fields, defaults, "fields")
	})

	t.Run("empty object uses defaults", func(t *testing.T) {
		fields, err := logsearch.ParseFieldMap(json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("ParseFieldMap: %v", err)
		}
		checkEqual(t, fields, defaults, "fields")
	})

	t.Run("overlays non-empty values", func(t *testing.T) {
		fields, err := logsearch.ParseFieldMap(json.RawMessage(
			`{"time":"ts","message":"msg","namespace_keyword":"ns.kw","host":""}`))
		if err != nil {
			t.Fatalf("ParseFieldMap: %v", err)
		}
		want := defaults
		want.Time = "ts"
		want.Message = "msg"
		want.NamespaceKeyword = "ns.kw"
		checkEqual(t, fields, want, "fields")
	})

	t.Run("rejects invalid field name", func(t *testing.T) {
		if _, err := logsearch.ParseFieldMap(json.RawMessage(`{"time":"bad field"}`)); err == nil {
			t.Fatalf("ParseFieldMap accepted an invalid field name")
		}
	})

	t.Run("rejects unknown key", func(t *testing.T) {
		if _, err := logsearch.ParseFieldMap(json.RawMessage(`{"unknown":"field"}`)); err == nil {
			t.Fatalf("ParseFieldMap accepted an unknown key")
		}
	})

	t.Run("rejects non-string value", func(t *testing.T) {
		if _, err := logsearch.ParseFieldMap(json.RawMessage(`{"time":123}`)); err == nil {
			t.Fatalf("ParseFieldMap accepted a non-string value")
		}
	})

	t.Run("rejects malformed JSON", func(t *testing.T) {
		if _, err := logsearch.ParseFieldMap(json.RawMessage(`{"time":`)); err == nil {
			t.Fatalf("ParseFieldMap accepted malformed JSON")
		}
	})
}
