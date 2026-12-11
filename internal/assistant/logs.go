package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/logsearch"
)

// LogSearcher searches one cluster's centralized logs. It is satisfied by
// logsearch.Source.
type LogSearcher interface {
	Search(ctx context.Context, q logsearch.Query) (logsearch.Result, error)
}

// LogSink stores a log search card before it runs and finishes it afterwards.
type LogSink interface {
	Record(ctx context.Context, call provider.Block, q logsearch.Query, summary string) (id string, err error)
	Finish(ctx context.Context, id, status string, q logsearch.Query, result logsearch.Result, output, reason string) error
}

// LogTool configures the search_logs tool for one agent run.
type LogTool struct {
	Searcher          LogSearcher
	Sink              LogSink
	AllowedNamespaces []string // the namespaces the user may search
	AllNamespaces     bool     // the user may search every collected namespace
	Now               time.Time
	UserTimeZone      string
	MaxSearches       int // default 6
}

const (
	logToolName           = "search_logs"
	defaultMaxLogSearches = 6
	maxLogSearchOutput    = 64 * 1024
	maxLogTextRunes       = 500
	maxLogNamespaces      = 20
	maxLogLimit           = 50
	defaultLogLimit       = 20
	sampleLogWindow       = 7 * 24 * time.Hour
	countLogWindow        = 30 * 24 * time.Hour
	logOutputCutMarker    = "\n[output truncated at 64 KB]\n"
	logInterruptedReason  = "interrupted by the user"
)

var logLevels = map[string]bool{"ERROR": true, "WARN": true, "INFO": true, "DEBUG": true}

// logToolDefinition returns the search_logs tool schema (design §6.1).
func logToolDefinition() provider.Tool {
	return provider.Tool{
		Name: logToolName,
		Description: "Search the application logs collected for this cluster. " +
			"Use for historical, cross-pod, or symptom-based questions. " +
			"Use kubectl logs instead for a named pod, live output, a previous container, " +
			"or a namespace the log store does not collect.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"purpose": {"type": "string", "description": "One sentence shown to the user before the search, in the conversation's language."},
				"mode": {"type": "string", "enum": ["sample", "count"], "description": "sample returns matching lines; count returns totals grouped by app, level, namespace, or time."},
				"text": {"type": "string", "description": "Words that must all appear in the message. Plain text, no query syntax."},
				"phrase": {"type": "string", "description": "An exact phrase to find in the message."},
				"namespaces": {"type": "array", "items": {"type": "string"}, "description": "Optional namespaces; omit for all namespaces you can access."},
				"app": {"type": "string", "description": "Optional application name; omit it for all apps (\"*\" also means all apps)."},
				"level": {"type": "string", "enum": ["ERROR", "WARN", "INFO", "DEBUG"], "description": "Structured log level. Use it only when the source documents have a separate level field; if the level is part of the message text, use text instead."},
				"start": {"type": "string", "description": "Start time, RFC3339 with timezone."},
				"end": {"type": "string", "description": "End time, RFC3339 with timezone."},
				"group_by": {"type": "string", "enum": ["app", "level", "namespace", "time"], "description": "Count mode only."},
				"limit": {"type": "integer", "description": "Sample lines to return, 1–50; default 20."}
			},
			"required": ["purpose", "mode", "start", "end"],
			"additionalProperties": false
		}`),
	}
}

type logSearchInput struct {
	Purpose    string   `json:"purpose"`
	Mode       string   `json:"mode"`
	Text       string   `json:"text"`
	Phrase     string   `json:"phrase"`
	Namespaces []string `json:"namespaces"`
	App        string   `json:"app"`
	Level      string   `json:"level"`
	Start      string   `json:"start"`
	End        string   `json:"end"`
	GroupBy    string   `json:"group_by"`
	Limit      *int     `json:"limit"`
}

// validateLogToolInput applies the caps in design §6.2. A missing timezone is an
// error: the model must convert local and relative times to RFC3339 itself.
func validateLogToolInput(input logSearchInput, now time.Time) (logsearch.Query, error) {
	var q logsearch.Query
	switch strings.ToLower(strings.TrimSpace(input.Mode)) {
	case string(logsearch.ModeSample):
		q.Mode = logsearch.ModeSample
	case string(logsearch.ModeCount):
		q.Mode = logsearch.ModeCount
	default:
		return q, fmt.Errorf("mode must be sample or count")
	}

	start, err := time.Parse(time.RFC3339, strings.TrimSpace(input.Start))
	if err != nil {
		return q, fmt.Errorf("start must be RFC3339 with a timezone: %v", err)
	}
	end, err := time.Parse(time.RFC3339, strings.TrimSpace(input.End))
	if err != nil {
		return q, fmt.Errorf("end must be RFC3339 with a timezone: %v", err)
	}
	if !end.After(start) {
		return q, fmt.Errorf("end must be after start")
	}
	window := end.Sub(start)
	if q.Mode == logsearch.ModeSample && window > sampleLogWindow {
		return q, fmt.Errorf("sample searches cover at most 7 days; narrow the window")
	}
	if q.Mode == logsearch.ModeCount && window > countLogWindow {
		return q, fmt.Errorf("count searches cover at most 30 days; narrow the window")
	}

	text := strings.TrimSpace(input.Text)
	if utf8.RuneCountInString(text) > maxLogTextRunes {
		return q, fmt.Errorf("text is limited to %d characters", maxLogTextRunes)
	}
	phrase := strings.TrimSpace(input.Phrase)
	if utf8.RuneCountInString(phrase) > maxLogTextRunes {
		return q, fmt.Errorf("phrase is limited to %d characters", maxLogTextRunes)
	}

	namespaces, err := normalizeLogNamespaces(input.Namespaces)
	if err != nil {
		return q, err
	}

	level := strings.ToUpper(strings.TrimSpace(input.Level))
	if level != "" && !logLevels[level] {
		return q, fmt.Errorf("level must be one of ERROR, WARN, INFO, DEBUG")
	}

	limit := defaultLogLimit
	if input.Limit != nil {
		limit = *input.Limit
		if limit < 1 {
			return q, fmt.Errorf("limit must be between 1 and %d", maxLogLimit)
		}
		if limit > maxLogLimit {
			limit = maxLogLimit
		}
	}

	var groupBy logsearch.GroupBy
	switch q.Mode {
	case logsearch.ModeSample:
		if strings.TrimSpace(input.GroupBy) != "" {
			return q, fmt.Errorf("group_by is only allowed in count mode")
		}
	case logsearch.ModeCount:
		name := strings.ToLower(strings.TrimSpace(input.GroupBy))
		if name == "" {
			name = string(logsearch.GroupApp)
		}
		switch logsearch.GroupBy(name) {
		case logsearch.GroupApp, logsearch.GroupLevel, logsearch.GroupNamespace, logsearch.GroupTime:
			groupBy = logsearch.GroupBy(name)
		default:
			return q, fmt.Errorf("group_by must be app, level, namespace, or time")
		}
	}

	if strings.TrimSpace(input.Purpose) == "" {
		return q, fmt.Errorf("purpose is required")
	}

	app := strings.TrimSpace(input.App)
	// A Kubernetes application name cannot contain "*", so a lone wildcard always
	// means "all apps" rather than an app literally named "*".
	if app == "*" {
		app = ""
	}

	return logsearch.Query{
		Mode:       q.Mode,
		Text:       text,
		Phrase:     phrase,
		Namespaces: namespaces,
		App:        app,
		Level:      level,
		Start:      start,
		End:        end,
		GroupBy:    groupBy,
		Limit:      limit,
	}, nil
}

// normalizeLogNamespaces trims each requested namespace and rejects empty values.
// An empty array is treated as omitted.
func normalizeLogNamespaces(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	if len(values) > maxLogNamespaces {
		return nil, fmt.Errorf("at most %d namespaces may be requested", maxLogNamespaces)
	}
	namespaces := make([]string, 0, len(values))
	for _, value := range values {
		namespace := strings.TrimSpace(value)
		if namespace == "" {
			return nil, fmt.Errorf("namespaces must not contain empty values")
		}
		namespaces = append(namespaces, namespace)
	}
	return namespaces, nil
}

// intersectNamespaces limits the model's requested namespaces to the user's scope.
// Requesting a namespace outside the scope is an error, never a silent drop. With
// all, every collected namespace is in scope, so the request passes through or nil
// means all.
func intersectNamespaces(requested, allowed []string, all bool) ([]string, error) {
	requested = dedupeStrings(requested)
	if all {
		if len(requested) == 0 {
			return nil, nil
		}
		return requested, nil
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("no namespaces are in scope for log search")
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, namespace := range dedupeStrings(allowed) {
		allowedSet[namespace] = true
	}
	if len(requested) == 0 {
		return dedupeStrings(allowed), nil
	}
	for _, namespace := range requested {
		if !allowedSet[namespace] {
			return nil, fmt.Errorf("namespace %q is outside the namespaces you can search (%s)",
				namespace, strings.Join(dedupeStrings(allowed), ", "))
		}
	}
	return requested, nil
}

func dedupeStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

// logSearchSummary is the human-readable filter list shown on the card and stored
// with the row.
func logSearchSummary(q logsearch.Query) string {
	parts := []string{"namespaces=" + logNamespaceSummary(q.Namespaces)}
	if q.App != "" {
		parts = append(parts, "app="+q.App)
	}
	if q.Level != "" {
		parts = append(parts, "level="+q.Level)
	}
	if q.Text != "" {
		parts = append(parts, fmt.Sprintf("text=%q", q.Text))
	}
	if q.Phrase != "" {
		parts = append(parts, fmt.Sprintf("phrase=%q", q.Phrase))
	}
	if q.Mode == logsearch.ModeCount {
		parts = append(parts, "group_by="+string(q.GroupBy))
	}
	return strings.Join(parts, " ")
}

func logNamespaceSummary(namespaces []string) string {
	if len(namespaces) == 0 {
		return "all"
	}
	return strings.Join(namespaces, ",")
}

// formatLogResult renders a result for the card and the model. The stored text is
// capped at 64 KB; the caller sends an excerpt of it to the model.
func formatLogResult(q logsearch.Query, r logsearch.Result) string {
	var b strings.Builder
	limit := maxLogSearchOutput - len(logOutputCutMarker)
	full := false
	write := func(text string) {
		if full {
			return
		}
		if b.Len()+len(text) > limit {
			if remaining := limit - b.Len(); remaining > 0 {
				b.WriteString(runeSafePrefix(text, remaining))
			}
			b.WriteString(logOutputCutMarker)
			full = true
			return
		}
		b.WriteString(text)
	}

	title := "Log search: "
	if q.Mode == logsearch.ModeCount {
		title = "Log counts: "
	}
	write(title + logSearchSummary(q) + "\n")
	write(fmt.Sprintf("            %s..%s\n",
		q.Start.UTC().Format(time.RFC3339), q.End.UTC().Format(time.RFC3339)))
	if r.Exact {
		write(fmt.Sprintf("Total: %d (exact)\n", r.Total))
	} else {
		write(fmt.Sprintf("Total: %d+ (lower bound)\n", r.Total))
	}

	if q.Mode == logsearch.ModeCount {
		for _, bucket := range r.Buckets {
			write(fmt.Sprintf("%s %d\n", logBucketLabel(bucket), bucket.Count))
		}
	} else {
		for _, hit := range r.Hits {
			write(formatLogHit(hit))
		}
	}

	if r.Total == 0 {
		write(logCoverageHint(q, r.Coverage))
	} else if r.Truncated && q.Mode == logsearch.ModeSample {
		if int64(len(r.Hits)) < r.Total {
			write(fmt.Sprintf("[%d of %d lines shown; narrow the time range or add filters to see more]\n",
				len(r.Hits), r.Total))
		} else {
			write("[some lines were truncated at 1 KB]\n")
		}
	}
	return b.String()
}

// formatLogHit writes one sample line: a header of time, namespace, pod, app and
// level, then the message. A multi-line message keeps its newlines and is indented
// under the header instead of flattened.
func formatLogHit(hit logsearch.Hit) string {
	fields := make([]string, 0, 5)
	if !hit.Time.IsZero() {
		fields = append(fields, hit.Time.UTC().Format(time.RFC3339Nano))
	}
	for _, value := range []string{hit.Namespace, hit.Pod, hit.App, hit.Level} {
		if value != "" {
			fields = append(fields, value)
		}
	}
	lines := strings.Split(hit.Message, "\n")
	var b strings.Builder
	b.WriteString(strings.Join(fields, " "))
	if lines[0] != "" {
		if len(fields) > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(lines[0])
	}
	for _, line := range lines[1:] {
		b.WriteString("\n    ")
		b.WriteString(line)
	}
	b.WriteByte('\n')
	return b.String()
}

func logBucketLabel(bucket logsearch.Bucket) string {
	if bucket.Key != "" {
		return bucket.Key
	}
	if !bucket.Time.IsZero() {
		return bucket.Time.UTC().Format(time.RFC3339)
	}
	return "(unknown)"
}

func logCoverageHint(q logsearch.Query, coverage logsearch.Coverage) string {
	switch coverage {
	case logsearch.CoverageNoMatch:
		hint := "[no matching lines; logs exist for this scope in this window - try broader terms"
		if q.App != "" || q.Level != "" {
			hint += ", remove the app or level filter"
		}
		hint += ", or a longer window]\n"
		if q.Level != "" {
			hint += "[level is a structured level field; if this source keeps the level " +
				"inside the message, use text instead]\n"
		}
		return hint
	case logsearch.CoverageNoLogs:
		return "[no logs for this scope in this window; the namespace may not be collected - " +
			"use kubectl logs or widen the window]\n"
	default:
		return "[no matching lines; log coverage for this scope could not be determined]\n"
	}
}

// runeSafePrefix cuts text to at most n bytes without splitting a UTF-8 rune.
func runeSafePrefix(text string, n int) string {
	if len(text) <= n {
		return text
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// runLogSearch validates one search_logs call, stores the row, runs the search and
// returns the capped formatted result. Validation and scope failures create no row
// and emit no event.
func runLogSearch(ctx context.Context, cfg AgentConfig, call provider.Block, searches *int, emit func(Event)) provider.Block {
	if cfg.Logs == nil || cfg.Logs.Searcher == nil || cfg.Logs.Sink == nil {
		return toolResult(call.ToolCallID, "search_logs is not available in this run", true)
	}

	var input logSearchInput
	if err := json.Unmarshal(call.Input, &input); err != nil {
		return toolResult(call.ToolCallID, fmt.Sprintf("invalid search_logs input: %v", err), true)
	}
	q, err := validateLogToolInput(input, cfg.Logs.Now)
	if err != nil {
		return toolResult(call.ToolCallID, fmt.Sprintf("invalid search_logs input: %v", err), true)
	}
	q.Namespaces, err = intersectNamespaces(q.Namespaces, cfg.Logs.AllowedNamespaces, cfg.Logs.AllNamespaces)
	if err != nil {
		return toolResult(call.ToolCallID, fmt.Sprintf("rejected: %v", err), true)
	}

	maxSearches := cfg.Logs.MaxSearches
	if maxSearches <= 0 {
		maxSearches = defaultMaxLogSearches
	}
	if *searches >= maxSearches {
		return toolResult(call.ToolCallID,
			fmt.Sprintf("search limit reached: at most %d searches per run; use the results you already have",
				maxSearches), true)
	}
	(*searches)++

	summary := logSearchSummary(q)
	// Persisting the card must survive the Stop that cancels the search: a canceled
	// context would make the store's UPDATE fail and leave the row running. The
	// search itself keeps the original context.
	finishCtx := context.WithoutCancel(ctx)
	id, err := cfg.Logs.Sink.Record(ctx, call, q, summary)
	if err != nil {
		return toolResult(call.ToolCallID, fmt.Sprintf("could not record log search: %v", err), true)
	}
	emit(Event{
		Type: "log_search_started", ToolCallID: call.ToolCallID, LogSearchID: id,
		Purpose: strings.TrimSpace(input.Purpose), Summary: summary,
	})

	result, err := cfg.Logs.Searcher.Search(ctx, q)
	if err != nil {
		// A Stop or a disconnected browser cancels the run context; that is an
		// interruption, not a failure (design §9.2). The internal error text goes to
		// the sink (server-side); the model and the browser see only a short message.
		if ctx.Err() != nil {
			_ = cfg.Logs.Sink.Finish(finishCtx, id, "interrupted", q, logsearch.Result{}, "", logInterruptedReason)
			emit(Event{
				Type: "log_search_finished", ToolCallID: call.ToolCallID, LogSearchID: id,
				Status: "interrupted", Summary: summary, Reason: logInterruptedReason,
			})
			return toolResult(call.ToolCallID, "search interrupted", true)
		}
		_ = cfg.Logs.Sink.Finish(finishCtx, id, "failed", q, logsearch.Result{}, "", err.Error())
		emit(Event{
			Type: "log_search_finished", ToolCallID: call.ToolCallID, LogSearchID: id,
			Status: "failed", Summary: summary, Reason: "log store unavailable",
		})
		return toolResult(call.ToolCallID, "log store unavailable", true)
	}

	output := formatLogResult(q, result)
	status := "finished"
	reason := ""
	if ctx.Err() != nil {
		status = "interrupted"
		reason = logInterruptedReason
	}
	_ = cfg.Logs.Sink.Finish(finishCtx, id, status, q, result, output, reason)
	excerpt := Excerpt(output, 16*1024, 16*1024)
	emit(Event{
		Type: "log_search_finished", ToolCallID: call.ToolCallID, LogSearchID: id,
		Status: status, Summary: summary, TotalHits: result.Total,
		Truncated: result.Truncated, Output: excerpt, Reason: reason,
	})
	return toolResult(call.ToolCallID, excerpt, status != "finished")
}
