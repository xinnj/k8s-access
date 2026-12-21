package logsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	vlQueryPath = "/select/logsql/query"
	vlStatsPath = "/select/logsql/stats_query"
	vlHitsPath  = "/select/logsql/hits"
)

const (
	// vlSearchTimeout bounds one VictoriaLogs search. It stays below the
	// kube-apiserver service proxy's 30 s cut-off (design D107).
	vlSearchTimeout = 25 * time.Second
	// maxCommonCaseUppercase is the most uppercase letters VictoriaLogs accepts
	// in one contains_common_case argument; more exceed its combination limit.
	maxCommonCaseUppercase = 10
)

var (
	vlShortVersionPattern = regexp.MustCompile(`(?m)^vm_app_version\{[^}]*short_version="([^"]+)"`)
	vlVersionPattern      = regexp.MustCompile(`(?m)^vm_app_version\{[^}]*version="([^"]+)"`)
)

// VictoriaLogsConfig supplies everything the adapter needs to reach one
// VictoriaLogs instance. The caller owns the transport and authentication, exactly
// as for ElasticConfig.
type VictoriaLogsConfig struct {
	BaseURL string
	Fields  FieldMap
	Client  *http.Client
}

// VictoriaLogs searches a VictoriaLogs instance through its LogsQL HTTP API.
type VictoriaLogs struct {
	baseURL string
	fields  FieldMap
	client  *http.Client
}

// NewVictoriaLogs validates the configuration and returns an adapter. It never
// adds authentication headers and never chooses a transport.
func NewVictoriaLogs(cfg VictoriaLogsConfig) (*VictoriaLogs, error) {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("log search: base URL must be an http or https URL with a host")
	}
	if err := validateFieldMap(cfg.Fields); err != nil {
		return nil, err
	}
	if cfg.Client == nil {
		return nil, errors.New("log search: HTTP client is required")
	}
	return &VictoriaLogs{
		baseURL: baseURL,
		fields:  cfg.Fields,
		client:  cfg.Client,
	}, nil
}

// Search runs one query through the supplied client.
func (v *VictoriaLogs) Search(ctx context.Context, q Query) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, vlSearchTimeout)
	defer cancel()

	var (
		result Result
		err    error
	)
	switch q.Mode {
	case ModeSample:
		result, err = v.searchSample(ctx, q)
	case ModeCount:
		result, err = v.searchCount(ctx, q)
	default:
		return Result{}, fmt.Errorf("log search: unknown mode %q", q.Mode)
	}
	if err != nil {
		return Result{}, err
	}
	if result.Total == 0 {
		result.Coverage = v.coverage(ctx, q)
	} else {
		result.Coverage = CoverageMatched
	}
	return result, nil
}

func (v *VictoriaLogs) searchSample(ctx context.Context, q Query) (Result, error) {
	limit := sampleSize(q.Limit)
	query := v.filter(q) + " | fields " + v.sampleFields()
	form := url.Values{}
	form.Set("query", query)
	form.Set("start", formatVLTime(q.Start))
	form.Set("end", formatVLTime(q.End))
	form.Set("limit", strconv.Itoa(limit))
	body, err := v.post(ctx, vlQueryPath, form)
	if err != nil {
		return Result{}, err
	}

	result := Result{Mode: ModeSample, Exact: true}
	truncated := false
	decoder := json.NewDecoder(bytes.NewReader(body))
	for len(result.Hits) < limit {
		var row map[string]any
		err := decoder.Decode(&row)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Result{}, fmt.Errorf("%w: invalid response: %v", ErrUnavailable, err)
		}
		hit := Hit{
			Time:      parseSourceTime(row, v.fields.Time),
			Namespace: sourceString(row, v.fields.Namespace),
			App:       sourceString(row, v.fields.App),
			Level:     sourceString(row, v.fields.Level),
			Pod:       sourceString(row, v.fields.Pod),
			Container: sourceString(row, v.fields.Container),
			Host:      sourceString(row, v.fields.Host),
			Message:   sourceString(row, v.fields.Message),
		}
		if len(hit.Message) > maxMessageBytes {
			hit.Message = truncateMessage(hit.Message)
			truncated = true
		}
		result.Hits = append(result.Hits, hit)
	}

	total, err := v.totalCount(ctx, v.filter(q), q.Start, q.End)
	if err != nil {
		return Result{}, err
	}
	result.Total = total
	if total > int64(len(result.Hits)) {
		truncated = true
	}
	result.Truncated = truncated
	return result, nil
}

func (v *VictoriaLogs) searchCount(ctx context.Context, q Query) (Result, error) {
	groupBy := q.GroupBy
	if groupBy == "" {
		groupBy = GroupApp
	}
	if groupBy == GroupTime {
		return v.searchTimeHistogram(ctx, q)
	}
	field, limit, ok := v.groupField(groupBy)
	if !ok {
		return Result{}, fmt.Errorf("log search: unsupported group_by %q", groupBy)
	}

	filter := v.filter(q)
	query := filter + " | stats by (" + logsQLQuote(field) + ") count() as count | sort by (count) desc | limit " + strconv.Itoa(limit)
	samples, err := v.stats(ctx, query, q.Start, q.End)
	if err != nil {
		return Result{}, err
	}
	result := Result{Mode: ModeCount, Exact: true}
	for _, sample := range samples {
		if len(result.Buckets) >= limit {
			break
		}
		count, err := sample.count()
		if err != nil {
			return Result{}, err
		}
		result.Buckets = append(result.Buckets, Bucket{Key: sample.Metric[field], Count: count})
	}
	total, err := v.totalCount(ctx, filter, q.Start, q.End)
	if err != nil {
		return Result{}, err
	}
	result.Total = total
	return result, nil
}

func (v *VictoriaLogs) groupField(groupBy GroupBy) (string, int, bool) {
	switch groupBy {
	case GroupApp:
		return v.fields.App, 20, true
	case GroupLevel:
		return v.fields.Level, 10, true
	case GroupNamespace:
		return v.fields.Namespace, 20, true
	default:
		return "", 0, false
	}
}

func (v *VictoriaLogs) searchTimeHistogram(ctx context.Context, q Query) (Result, error) {
	form := url.Values{}
	form.Set("query", v.filter(q))
	form.Set("start", formatVLTime(q.Start))
	form.Set("end", formatVLTime(q.End))
	form.Set("step", histogramInterval(q.Start, q.End))
	body, err := v.post(ctx, vlHitsPath, form)
	if err != nil {
		return Result{}, err
	}
	var response hitsResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return Result{}, fmt.Errorf("%w: invalid response: %v", ErrUnavailable, err)
	}
	result := Result{Mode: ModeCount, Exact: true}
	if len(response.Hits) == 0 {
		return result, nil
	}
	group := response.Hits[0]
	result.Total = group.Total
	count := len(group.Values)
	if len(group.Timestamps) < count {
		count = len(group.Timestamps)
	}
	for i := 0; i < count; i++ {
		timestamp, err := time.Parse(time.RFC3339Nano, group.Timestamps[i])
		if err != nil {
			continue
		}
		result.Buckets = append(result.Buckets, Bucket{Time: timestamp, Count: group.Values[i]})
	}
	return result, nil
}

// coverage runs one extra count with only the time range and namespace scope so the
// caller can tell "no match" from "no logs". A failed probe is reported as unknown.
func (v *VictoriaLogs) coverage(ctx context.Context, q Query) Coverage {
	count, err := v.totalCount(ctx, v.scopeFilter(q), q.Start, q.End)
	if err != nil {
		return CoverageUnknown
	}
	if count > 0 {
		return CoverageNoMatch
	}
	return CoverageNoLogs
}

func (v *VictoriaLogs) totalCount(ctx context.Context, filter string, start, end time.Time) (int64, error) {
	samples, err := v.stats(ctx, filter+" | stats count() as count", start, end)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, sample := range samples {
		count, err := sample.count()
		if err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}

func (v *VictoriaLogs) stats(ctx context.Context, query string, start, end time.Time) ([]promSample, error) {
	form := url.Values{}
	form.Set("query", query)
	form.Set("start", formatVLTime(start))
	form.Set("end", formatVLTime(end))
	body, err := v.post(ctx, vlStatsPath, form)
	if err != nil {
		return nil, err
	}
	var response promResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("%w: invalid response: %v", ErrUnavailable, err)
	}
	if response.Status != "success" {
		return nil, fmt.Errorf("%w: invalid response", ErrUnavailable)
	}
	return response.Data.Result, nil
}

// filter builds the LogsQL filter for all query filters. Filters default to _msg in
// LogsQL, but every field is named explicitly so the field map governs them.
func (v *VictoriaLogs) filter(q Query) string {
	parts := make([]string, 0, 4)
	if namespaces := v.namespaceFilter(q); namespaces != "" {
		parts = append(parts, namespaces)
	}
	if q.App != "" {
		parts = append(parts, logsQLQuote(v.fields.App)+":="+logsQLQuote(q.App))
	}
	if q.Level != "" {
		parts = append(parts, logsQLQuote(v.fields.Level)+":i("+logsQLQuote(strings.ToLower(q.Level))+")")
	}
	for _, word := range strings.Fields(q.Text) {
		parts = append(parts, v.textFilter(word))
	}
	if q.Phrase != "" {
		parts = append(parts, v.textFilter(q.Phrase))
	}
	if len(parts) == 0 {
		return "*"
	}
	return strings.Join(parts, " AND ")
}

// textFilter builds the case-insensitive filter for one text token or phrase.
// contains_common_case can use the word index and is much faster than i(...)
// on a large message field. It matches the given phrase, its upper- and
// lower-case forms, and every variant made by lowercasing its uppercase
// letters, so title-casing the first letter covers title, upper and lower
// case. An argument with too many uppercase letters exceeds VictoriaLogs's
// combination limit, so such tokens use a title-cased lower-case form instead
// (a single uppercase letter).
func (v *VictoriaLogs) textFilter(value string) string {
	arg := titleCaseFirst(value)
	if uppercaseCount(arg) > maxCommonCaseUppercase {
		arg = titleCaseFirst(strings.ToLower(value))
	}
	return logsQLQuote(v.fields.Message) + ":contains_common_case(" + logsQLQuote(arg) + ")"
}

// titleCaseFirst uppercases the first rune and leaves the rest unchanged.
func titleCaseFirst(value string) string {
	runes := []rune(value)
	if len(runes) == 0 {
		return value
	}
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func uppercaseCount(value string) int {
	count := 0
	for _, r := range value {
		if unicode.IsUpper(r) {
			count++
		}
	}
	return count
}

func (v *VictoriaLogs) scopeFilter(q Query) string {
	if namespaces := v.namespaceFilter(q); namespaces != "" {
		return namespaces
	}
	return "*"
}

func (v *VictoriaLogs) namespaceFilter(q Query) string {
	if len(q.Namespaces) == 0 {
		return ""
	}
	values := make([]string, len(q.Namespaces))
	for i, namespace := range q.Namespaces {
		values[i] = logsQLQuote(namespace)
	}
	return logsQLQuote(v.fields.Namespace) + ":in(" + strings.Join(values, ", ") + ")"
}

func (v *VictoriaLogs) sampleFields() string {
	seen := make(map[string]bool, 8)
	fields := make([]string, 0, 8)
	for _, name := range []string{
		v.fields.Time, v.fields.Message, v.fields.Namespace, v.fields.App,
		v.fields.Level, v.fields.Pod, v.fields.Container, v.fields.Host,
	} {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		fields = append(fields, logsQLQuote(name))
	}
	return strings.Join(fields, ", ")
}

// logsQLQuote encodes a double-quoted LogsQL string literal. Every field name and
// value is quoted so third-party input can never carry query syntax.
func logsQLQuote(value string) string {
	var b strings.Builder
	b.Grow(len(value) + 2)
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func formatVLTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func (v *VictoriaLogs) post(ctx context.Context, path string, form url.Values) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, v.baseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("%w: build request", ErrUnavailable)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	return v.do(request)
}

func (v *VictoriaLogs) get(ctx context.Context, path string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, v.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build request", ErrUnavailable)
	}
	return v.do(request)
}

func (v *VictoriaLogs) do(request *http.Request) ([]byte, error) {
	response, err := v.client.Do(request)
	if err != nil {
		return nil, requestError(err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
		return nil, fmt.Errorf("%w: status %s", ErrUnavailable, response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("%w: read response", ErrUnavailable)
	}
	return body, nil
}

// Check verifies connectivity and reports the product, version and health.
func (v *VictoriaLogs) Check(ctx context.Context) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	health, err := v.get(ctx, "/health")
	if err != nil {
		return Info{}, err
	}
	if strings.TrimSpace(string(health)) != "OK" {
		return Info{}, fmt.Errorf("%w: invalid response", ErrUnavailable)
	}
	metrics, err := v.get(ctx, "/metrics")
	if err != nil {
		return Info{}, err
	}
	version := ""
	if match := vlShortVersionPattern.FindSubmatch(metrics); len(match) == 2 {
		version = string(match[1])
	} else if match := vlVersionPattern.FindSubmatch(metrics); len(match) == 2 {
		version = string(match[1])
	}
	if version == "" {
		return Info{}, fmt.Errorf("%w: invalid response: missing version", ErrUnavailable)
	}
	return Info{Product: KindVictoriaLogs, Version: version, Status: "ok"}, nil
}

type promResponse struct {
	Status string `json:"status"`
	Data   struct {
		Result []promSample `json:"result"`
	} `json:"data"`
}

type promSample struct {
	Metric map[string]string `json:"metric"`
	Value  []json.RawMessage `json:"value"`
}

func (s promSample) count() (int64, error) {
	if len(s.Value) < 2 {
		return 0, fmt.Errorf("%w: invalid response", ErrUnavailable)
	}
	var text string
	if err := json.Unmarshal(s.Value[1], &text); err == nil {
		count, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w: invalid response", ErrUnavailable)
		}
		return count, nil
	}
	var number float64
	if err := json.Unmarshal(s.Value[1], &number); err != nil {
		return 0, fmt.Errorf("%w: invalid response", ErrUnavailable)
	}
	return int64(number), nil
}

type hitsResponse struct {
	Hits []struct {
		Timestamps []string `json:"timestamps"`
		Values     []int64  `json:"values"`
		Total      int64    `json:"total"`
	} `json:"hits"`
}

var _ Source = (*VictoriaLogs)(nil)
