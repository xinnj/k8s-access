package logsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	searchTimeout    = 10 * time.Second
	checkTimeout     = 5 * time.Second
	maxResponseBytes = 2 << 20
	maxMessageBytes  = 1024
	maxSampleLimit   = 50
	maxTrackedHits   = 10000
	defaultLimit     = 20
	histogramBuckets = 60
	productElastic   = "elasticsearch"
)

// ErrUnavailable reports that the log store could not answer. Wrapped errors
// never contain the base URL, credentials, or the store's error body.
var ErrUnavailable = errors.New("log store unavailable")

var indexPatternPattern = regexp.MustCompile(`^[A-Za-z0-9_.*,@-]+$`)

// ElasticConfig supplies everything the adapter needs to reach one log store.
// The caller owns the transport and authentication: in api_proxy mode Client is
// provisioner-authenticated and BaseURL is the kube-apiserver service proxy; in
// direct mode Client carries the store's credentials and BaseURL is the store's
// own URL. Fields must be complete; DefaultFieldMap and ParseFieldMap return
// complete maps.
type ElasticConfig struct {
	BaseURL      string
	IndexPattern string
	Fields       FieldMap
	Client       *http.Client
}

// Elastic searches an Elasticsearch or OpenSearch cluster.
type Elastic struct {
	baseURL      string
	indexPattern string
	fields       FieldMap
	client       *http.Client
}

// NewElastic validates the configuration and returns an adapter. It never adds
// authentication headers and never chooses a transport.
func NewElastic(cfg ElasticConfig) (*Elastic, error) {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("log search: base URL must be an http or https URL with a host")
	}
	if !indexPatternPattern.MatchString(cfg.IndexPattern) {
		return nil, fmt.Errorf("log search: invalid index pattern %q", cfg.IndexPattern)
	}
	if err := validateFieldMap(cfg.Fields); err != nil {
		return nil, err
	}
	if cfg.Client == nil {
		return nil, errors.New("log search: HTTP client is required")
	}
	return &Elastic{
		baseURL:      baseURL,
		indexPattern: cfg.IndexPattern,
		fields:       cfg.Fields,
		client:       cfg.Client,
	}, nil
}

func validateFieldMap(fields FieldMap) error {
	checks := []struct {
		key   string
		value string
	}{
		{"time", fields.Time},
		{"message", fields.Message},
		{"namespace", fields.Namespace},
		{"namespace_keyword", fields.NamespaceKeyword},
		{"app", fields.App},
		{"app_keyword", fields.AppKeyword},
		{"level", fields.Level},
		{"pod", fields.Pod},
		{"container", fields.Container},
		{"host", fields.Host},
	}
	for _, check := range checks {
		if check.value == "" {
			return fmt.Errorf("log search: field map key %q is empty", check.key)
		}
		if !fieldNamePattern.MatchString(check.value) {
			return fmt.Errorf("log search: field map key %q has an invalid field name %q", check.key, check.value)
		}
	}
	return nil
}

// Search runs one query through the supplied client.
func (e *Elastic) Search(ctx context.Context, q Query) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	var (
		result Result
		err    error
	)
	switch q.Mode {
	case ModeSample:
		result, err = e.searchSample(ctx, q)
	case ModeCount:
		result, err = e.searchCount(ctx, q)
	default:
		return Result{}, fmt.Errorf("log search: unknown mode %q", q.Mode)
	}
	if err != nil {
		return Result{}, err
	}
	if result.Total == 0 {
		result.Coverage = e.coverage(ctx, q)
	} else {
		result.Coverage = CoverageMatched
	}
	return result, nil
}

func (e *Elastic) searchSample(ctx context.Context, q Query) (Result, error) {
	body := e.queryBody(q)
	body["size"] = sampleSize(q.Limit)
	body["_source"] = e.sourceFields()
	body["sort"] = []any{map[string]any{e.fields.Time: "desc"}}

	var response searchResponse
	if err := e.request(ctx, http.MethodPost, e.searchPath(), body, &response); err != nil {
		return Result{}, err
	}

	result := Result{
		Mode:  ModeSample,
		Total: response.Hits.Total.Value,
		Exact: response.Hits.Total.Relation == "eq",
	}
	truncated := false
	for _, raw := range response.Hits.Hits {
		source := decodeSource(raw.Source)
		hit := Hit{
			Time:      parseSourceTime(source, e.fields.Time),
			Namespace: sourceString(source, e.fields.Namespace),
			App:       sourceString(source, e.fields.App),
			Level:     sourceString(source, e.fields.Level),
			Pod:       sourceString(source, e.fields.Pod),
			Container: sourceString(source, e.fields.Container),
			Host:      sourceString(source, e.fields.Host),
			Message:   sourceString(source, e.fields.Message),
		}
		if len(hit.Message) > maxMessageBytes {
			hit.Message = truncateMessage(hit.Message)
			truncated = true
		}
		result.Hits = append(result.Hits, hit)
	}
	if result.Total > int64(len(result.Hits)) {
		truncated = true
	}
	result.Truncated = truncated
	return result, nil
}

func (e *Elastic) searchCount(ctx context.Context, q Query) (Result, error) {
	groupBy := q.GroupBy
	if groupBy == "" {
		groupBy = GroupApp
	}
	aggregation := e.aggregation(groupBy, q.Start, q.End)
	if aggregation == nil {
		return Result{}, fmt.Errorf("log search: unsupported group_by %q", groupBy)
	}

	body := e.queryBody(q)
	body["size"] = 0
	body["aggs"] = map[string]any{"group": aggregation}

	var response searchResponse
	if err := e.request(ctx, http.MethodPost, e.searchPath(), body, &response); err != nil {
		return Result{}, err
	}

	result := Result{
		Mode:  ModeCount,
		Total: response.Hits.Total.Value,
		Exact: response.Hits.Total.Relation == "eq",
	}
	for _, bucket := range response.Aggregations.Group.Buckets {
		if groupBy == GroupTime {
			result.Buckets = append(result.Buckets, Bucket{
				Time:  time.UnixMilli(bucket.keyMillis()),
				Count: bucket.DocCount,
			})
			continue
		}
		result.Buckets = append(result.Buckets, Bucket{Key: bucket.keyString(), Count: bucket.DocCount})
	}
	return result, nil
}

// queryBody builds the shared bool query without mode-specific clauses.
func (e *Elastic) queryBody(q Query) map[string]any {
	boolQuery := map[string]any{"filter": e.filters(q)}
	var must []any
	if q.Text != "" {
		must = append(must, map[string]any{"match": map[string]any{
			e.fields.Message: map[string]any{"query": q.Text, "operator": "and"},
		}})
	}
	if q.Phrase != "" {
		must = append(must, map[string]any{"match_phrase": map[string]any{
			e.fields.Message: map[string]any{"query": q.Phrase},
		}})
	}
	if len(must) > 0 {
		boolQuery["must"] = must
	}
	return map[string]any{
		"track_total_hits": maxTrackedHits,
		"query":            map[string]any{"bool": boolQuery},
	}
}

// filters builds the always-AND bool.filter clauses.
func (e *Elastic) filters(q Query) []any {
	filters := e.scopeFilters(q)
	if q.App != "" {
		filters = append(filters, map[string]any{"term": map[string]any{e.fields.AppKeyword: q.App}})
	}
	if q.Level != "" {
		filters = append(filters, map[string]any{"term": map[string]any{e.fields.Level: q.Level}})
	}
	return filters
}

// scopeFilters keeps only the time range and the namespace scope. Coverage asks
// whether the scope has any logs at all, so app, level, text and phrase filters
// must not turn "these filters match nothing" into "this namespace is not
// collected".
func (e *Elastic) scopeFilters(q Query) []any {
	filters := []any{map[string]any{"range": map[string]any{
		e.fields.Time: map[string]any{
			"gte": q.Start.UTC().Format(time.RFC3339Nano),
			"lte": q.End.UTC().Format(time.RFC3339Nano),
		},
	}}}
	if len(q.Namespaces) > 0 {
		filters = append(filters, map[string]any{"terms": map[string]any{
			e.fields.NamespaceKeyword: q.Namespaces,
		}})
	}
	return filters
}

func (e *Elastic) aggregation(groupBy GroupBy, start, end time.Time) map[string]any {
	switch groupBy {
	case GroupApp:
		return map[string]any{"terms": map[string]any{"field": e.fields.AppKeyword, "size": 20}}
	case GroupLevel:
		return map[string]any{"terms": map[string]any{"field": e.fields.Level, "size": 10}}
	case GroupNamespace:
		return map[string]any{"terms": map[string]any{"field": e.fields.NamespaceKeyword, "size": 20}}
	case GroupTime:
		return map[string]any{"date_histogram": map[string]any{
			"field":          e.fields.Time,
			"fixed_interval": histogramInterval(start, end),
			"min_doc_count":  0,
		}}
	}
	return nil
}

// coverage runs one extra count without the text/phrase filter so the caller can
// tell "no match" from "no logs". A failed probe is reported as unknown.
func (e *Elastic) coverage(ctx context.Context, q Query) Coverage {
	body := map[string]any{
		"size":             0,
		"track_total_hits": maxTrackedHits,
		"query":            map[string]any{"bool": map[string]any{"filter": e.scopeFilters(q)}},
	}
	var response searchResponse
	if err := e.request(ctx, http.MethodPost, e.searchPath(), body, &response); err != nil {
		return CoverageUnknown
	}
	if response.Hits.Total.Value > 0 {
		return CoverageNoMatch
	}
	return CoverageNoLogs
}

func (e *Elastic) searchPath() string {
	return "/" + e.indexPattern + "/_search"
}

func (e *Elastic) sourceFields() []string {
	return []string{
		e.fields.Time,
		e.fields.Namespace,
		e.fields.App,
		e.fields.Level,
		e.fields.Message,
		e.fields.Pod,
		e.fields.Container,
		e.fields.Host,
	}
}

// request sends one request through the supplied client and decodes at most
// 2 MB of a 2xx response body.
func (e *Elastic) request(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%w: encode request", ErrUnavailable)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, e.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("%w: build request", ErrUnavailable)
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := e.client.Do(request)
	if err != nil {
		return requestError(err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
		return fmt.Errorf("%w: status %s", ErrUnavailable, response.Status)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("%w: invalid response: %v", ErrUnavailable, err)
	}
	return nil
}

// requestError classifies transport failures without including the URL.
func requestError(err error) error {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Errorf("%w: request timed out", ErrUnavailable)
	}
	return fmt.Errorf("%w: connection failed", ErrUnavailable)
}

// Check verifies connectivity and reports the product, version, health and the
// number of indices that match the configured pattern.
func (e *Elastic) Check(ctx context.Context) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	var root struct {
		Version struct {
			Number       string `json:"number"`
			Distribution string `json:"distribution"`
		} `json:"version"`
	}
	if err := e.request(ctx, http.MethodGet, "/", nil, &root); err != nil {
		return Info{}, err
	}
	info := Info{Product: productElastic, Version: root.Version.Number}
	if root.Version.Distribution != "" {
		info.Product = root.Version.Distribution
	}

	var health struct {
		Status string `json:"status"`
	}
	if err := e.request(ctx, http.MethodGet, "/_cluster/health", nil, &health); err != nil {
		return Info{}, err
	}
	info.Status = health.Status

	var indices []struct {
		Index string `json:"index"`
	}
	path := "/_cat/indices/" + url.PathEscape(e.indexPattern) + "?format=json&h=index"
	if err := e.request(ctx, http.MethodGet, path, nil, &indices); err != nil {
		return Info{}, err
	}
	info.Indices = len(indices)
	return info, nil
}

type searchResponse struct {
	Hits struct {
		Total struct {
			Value    int64  `json:"value"`
			Relation string `json:"relation"`
		} `json:"total"`
		Hits []struct {
			Source json.RawMessage `json:"_source"`
		} `json:"hits"`
	} `json:"hits"`
	Aggregations struct {
		Group struct {
			Buckets []aggregationBucket `json:"buckets"`
		} `json:"group"`
	} `json:"aggregations"`
}

type aggregationBucket struct {
	Key         json.RawMessage `json:"key"`
	KeyAsString string          `json:"key_as_string"`
	DocCount    int64           `json:"doc_count"`
}

func (b aggregationBucket) keyString() string {
	if b.KeyAsString != "" {
		return b.KeyAsString
	}
	var text string
	if err := json.Unmarshal(b.Key, &text); err == nil {
		return text
	}
	var number float64
	if err := json.Unmarshal(b.Key, &number); err == nil {
		return strconv.FormatFloat(number, 'f', -1, 64)
	}
	return ""
}

func (b aggregationBucket) keyMillis() int64 {
	var millis int64
	if err := json.Unmarshal(b.Key, &millis); err == nil {
		return millis
	}
	return 0
}

func decodeSource(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var source map[string]any
	if err := json.Unmarshal(raw, &source); err != nil {
		return nil
	}
	return source
}

func sourceString(source map[string]any, path string) string {
	if path == "" || source == nil {
		return ""
	}
	value, ok := lookupSource(source, path)
	if !ok {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return ""
	}
}

// lookupSource finds a field by its exact key or by a dotted path, because a
// _source document may nest kubernetes.pod_name as an object.
func lookupSource(source map[string]any, path string) (any, bool) {
	if value, ok := source[path]; ok {
		return value, true
	}
	parts := strings.Split(path, ".")
	var current any = source
	for _, part := range parts {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[part]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

func parseSourceTime(source map[string]any, path string) time.Time {
	text := sourceString(source, path)
	if text == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

// sampleSize applies the platform's 20-line default and 50-line cap as a
// last-line-of-defense; callers validate the requested limit too.
func sampleSize(limit int) int {
	if limit <= 0 {
		return defaultLimit
	}
	if limit > maxSampleLimit {
		return maxSampleLimit
	}
	return limit
}

// truncateMessage cuts a message to at most maxMessageBytes without splitting a
// multi-byte UTF-8 rune at the boundary.
func truncateMessage(message string) string {
	if len(message) <= maxMessageBytes {
		return message
	}
	cut := maxMessageBytes
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut]
}

var histogramIntervals = []struct {
	interval time.Duration
	label    string
}{
	{time.Minute, "1m"},
	{5 * time.Minute, "5m"},
	{15 * time.Minute, "15m"},
	{time.Hour, "1h"},
	{6 * time.Hour, "6h"},
	{24 * time.Hour, "1d"},
}

// histogramInterval chooses the smallest interval that yields at most 60
// buckets for the window.
func histogramInterval(start, end time.Time) string {
	window := end.Sub(start)
	if window <= 0 {
		return histogramIntervals[0].label
	}
	for _, candidate := range histogramIntervals {
		if window <= histogramBuckets*candidate.interval {
			return candidate.label
		}
	}
	return histogramIntervals[len(histogramIntervals)-1].label
}

var _ Source = (*Elastic)(nil)
