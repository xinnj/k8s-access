// Package logsearch searches centralized logs through a vendor-neutral Source
// interface and an adapter per log-store kind.
package logsearch

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

// Kinds identify the log-store implementation selected by the log source.
const (
	KindElasticsearch = "elasticsearch"
	KindVictoriaLogs  = "victorialogs"
)

// Mode selects how a search summarizes matching logs.
type Mode string

const (
	// ModeSample returns matching log lines.
	ModeSample Mode = "sample"
	// ModeCount returns totals grouped by one dimension.
	ModeCount Mode = "count"
)

// GroupBy selects the aggregation dimension for a count search.
type GroupBy string

const (
	// GroupApp aggregates by application name.
	GroupApp GroupBy = "app"
	// GroupLevel aggregates by log level.
	GroupLevel GroupBy = "level"
	// GroupNamespace aggregates by Kubernetes namespace.
	GroupNamespace GroupBy = "namespace"
	// GroupTime aggregates into time buckets.
	GroupTime GroupBy = "time"
)

// Coverage reports whether logs exist for the queried scope when a search
// matched nothing.
type Coverage string

const (
	// CoverageUnknown means the adapter could not determine coverage.
	CoverageUnknown Coverage = "unknown"
	// CoverageMatched means the search returned at least one hit.
	CoverageMatched Coverage = "matched"
	// CoverageNoMatch means logs exist in the scope but none matched the query.
	CoverageNoMatch Coverage = "no_match"
	// CoverageNoLogs means the scope has no logs in the window at all.
	CoverageNoLogs Coverage = "no_logs"
)

// Query describes one log search. The caller scopes namespaces and caps inputs
// before calling a Source. The JSON keys match the search_logs tool schema, so a
// stored query reads the same as the call the model made (design §10.3).
type Query struct {
	Mode       Mode      `json:"mode"`
	Text       string    `json:"text,omitempty"`
	Phrase     string    `json:"phrase,omitempty"`
	Namespaces []string  `json:"namespaces,omitempty"`
	App        string    `json:"app,omitempty"`
	Level      string    `json:"level,omitempty"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	GroupBy    GroupBy   `json:"group_by,omitempty"`
	Limit      int       `json:"limit,omitempty"`
}

// Hit is one log line.
type Hit struct {
	Time      time.Time
	Namespace string
	App       string
	Level     string
	Pod       string
	Container string
	Host      string
	Message   string
}

// Bucket is one count aggregation bucket. Key is set for terms aggregations and
// Time is set for time histograms.
type Bucket struct {
	Key   string
	Time  time.Time
	Count int64
}

// Result is the outcome of a search.
type Result struct {
	Mode      Mode
	Total     int64
	Exact     bool
	Hits      []Hit
	Buckets   []Bucket
	Truncated bool
	Coverage  Coverage
}

// Info describes a log store.
type Info struct {
	Product string // "elasticsearch", "opensearch" or "victorialogs"
	Version string
	Status  string
	Indices int // Elasticsearch/OpenSearch only; 0 for other kinds
}

// Source searches one log store.
type Source interface {
	Search(ctx context.Context, q Query) (Result, error)
	Check(ctx context.Context) (Info, error)
}

// FieldMap names the document fields the adapter reads. Keyword fields are
// separate because mappings differ: some clusters index text with a .keyword
// subfield and others use keyword directly.
type FieldMap struct {
	Time             string `json:"time"`
	Message          string `json:"message"`
	Namespace        string `json:"namespace"`
	NamespaceKeyword string `json:"namespace_keyword"`
	App              string `json:"app"`
	AppKeyword       string `json:"app_keyword"`
	Level            string `json:"level"`
	Pod              string `json:"pod"`
	Container        string `json:"container"`
	Host             string `json:"host"`
}

// DefaultFieldMap returns the field names used by the platform's
// Elasticsearch/OpenSearch collectors.
func DefaultFieldMap() FieldMap {
	return FieldMap{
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
}

// DefaultFieldMapForKind returns the default field map for one log-store kind.
// Empty and unknown kinds fall back to the Elasticsearch defaults. Keyword fields
// mirror their non-keyword names for VictoriaLogs because the shared FieldMap
// validates every key; the VictoriaLogs adapter ignores keyword fields.
func DefaultFieldMapForKind(kind string) FieldMap {
	if kind == KindVictoriaLogs {
		return FieldMap{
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
	}
	return DefaultFieldMap()
}

var fieldNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.@-]+$`)

// ParseFieldMap overlays non-empty overrides onto DefaultFieldMap (Elasticsearch
// defaults). The raw JSON object uses the keys shown on FieldMap's tags. Unknown
// keys and values that do not look like a field name are rejected so a field name
// can never carry query syntax.
func ParseFieldMap(raw json.RawMessage) (FieldMap, error) {
	return parseFieldMap(DefaultFieldMap(), raw)
}

// ParseFieldMapForKind overlays non-empty overrides onto the defaults for kind.
func ParseFieldMapForKind(kind string, raw json.RawMessage) (FieldMap, error) {
	return parseFieldMap(DefaultFieldMapForKind(kind), raw)
}

func parseFieldMap(fields FieldMap, raw json.RawMessage) (FieldMap, error) {
	if len(raw) == 0 {
		return fields, nil
	}
	var overrides map[string]string
	if err := json.Unmarshal(raw, &overrides); err != nil {
		return FieldMap{}, fmt.Errorf("field map: %w", err)
	}
	for key, value := range overrides {
		if value == "" {
			continue
		}
		if !fieldNamePattern.MatchString(value) {
			return FieldMap{}, fmt.Errorf("field map %q: invalid field name %q", key, value)
		}
		switch key {
		case "time":
			fields.Time = value
		case "message":
			fields.Message = value
		case "namespace":
			fields.Namespace = value
		case "namespace_keyword":
			fields.NamespaceKeyword = value
		case "app":
			fields.App = value
		case "app_keyword":
			fields.AppKeyword = value
		case "level":
			fields.Level = value
		case "pod":
			fields.Pod = value
		case "container":
			fields.Container = value
		case "host":
			fields.Host = value
		default:
			return FieldMap{}, fmt.Errorf("field map: unknown key %q", key)
		}
	}
	return fields, nil
}
