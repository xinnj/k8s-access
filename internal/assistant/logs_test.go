package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
	"github.com/xinnj/k8s-access/internal/logsearch"
)

func validLogSearchInput() logSearchInput {
	return logSearchInput{
		Purpose: "Find payment errors",
		Mode:    "sample",
		Text:    "payment timeout",
		App:     "order-service",
		Level:   "error",
		Start:   "2026-12-10T10:00:00Z",
		End:     "2026-12-10T10:40:00Z",
	}
}

func TestLogToolInputValidation(t *testing.T) {
	now := time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		input   func() logSearchInput
		wantErr bool
		check   func(*testing.T, logsearch.Query)
	}{
		{
			name:  "valid sample",
			input: validLogSearchInput,
			check: func(t *testing.T, q logsearch.Query) {
				if q.Mode != logsearch.ModeSample {
					t.Fatalf("mode = %q", q.Mode)
				}
				if q.Text != "payment timeout" || q.App != "order-service" || q.Level != "ERROR" {
					t.Fatalf("query = %+v", q)
				}
				if q.Limit != 20 {
					t.Fatalf("limit = %d, want the 20 default", q.Limit)
				}
				if !q.Start.Equal(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)) ||
					!q.End.Equal(time.Date(2026, 12, 10, 10, 40, 0, 0, time.UTC)) {
					t.Fatalf("window = %v..%v", q.Start, q.End)
				}
			},
		},
		{
			name: "app wildcard means all apps",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.App = "  *  "
				return in
			},
			check: func(t *testing.T, q logsearch.Query) {
				if q.App != "" {
					t.Fatalf("app = %q, want empty for all apps", q.App)
				}
			},
		},
		{
			name: "text and phrase are trimmed and namespaces normalized",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Text = "  payment timeout  "
				in.Phrase = "  after 30s "
				in.Namespaces = []string{" my ", "checkout", "my"}
				in.Limit = intPtr(25)
				return in
			},
			check: func(t *testing.T, q logsearch.Query) {
				if q.Text != "payment timeout" || q.Phrase != "after 30s" {
					t.Fatalf("text/phrase = %q/%q", q.Text, q.Phrase)
				}
				if strings.Join(q.Namespaces, ",") != "my,checkout,my" {
					t.Fatalf("namespaces = %v", q.Namespaces)
				}
				if q.Limit != 25 {
					t.Fatalf("limit = %d", q.Limit)
				}
			},
		},
		{
			name: "valid count defaults group_by to app",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Mode = "count"
				in.Level = "Warn"
				in.Start = "2026-11-11T00:00:00Z"
				in.End = "2026-12-11T00:00:00Z"
				return in
			},
			check: func(t *testing.T, q logsearch.Query) {
				if q.Mode != logsearch.ModeCount || q.GroupBy != logsearch.GroupApp {
					t.Fatalf("mode/group_by = %q/%q", q.Mode, q.GroupBy)
				}
				if q.Level != "WARN" {
					t.Fatalf("level = %q, want normalized WARN", q.Level)
				}
			},
		},
		{
			name: "valid count keeps an explicit group_by",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Mode = "count"
				in.GroupBy = "time"
				return in
			},
			check: func(t *testing.T, q logsearch.Query) {
				if q.GroupBy != logsearch.GroupTime {
					t.Fatalf("group_by = %q", q.GroupBy)
				}
			},
		},
		{
			name: "empty namespace array is omitted",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Namespaces = []string{}
				return in
			},
			check: func(t *testing.T, q logsearch.Query) {
				if len(q.Namespaces) != 0 {
					t.Fatalf("namespaces = %v, want nil", q.Namespaces)
				}
			},
		},
		{
			name: "unknown mode",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Mode = "histogram"
				return in
			},
			wantErr: true,
		},
		{
			name: "end equal to start",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.End = in.Start
				return in
			},
			wantErr: true,
		},
		{
			name: "end before start",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Start = "2026-12-10T11:00:00Z"
				return in
			},
			wantErr: true,
		},
		{
			name: "sample window over 7 days",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Start = "2026-12-01T00:00:00Z"
				in.End = "2026-12-08T00:00:01Z"
				return in
			},
			wantErr: true,
		},
		{
			name: "count window over 30 days",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Mode = "count"
				in.Start = "2026-11-01T00:00:00Z"
				in.End = "2026-12-02T00:00:01Z"
				return in
			},
			wantErr: true,
		},
		{
			name: "text over 500 runes",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Text = strings.Repeat("x", 501)
				return in
			},
			wantErr: true,
		},
		{
			name: "phrase over 500 runes",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Phrase = strings.Repeat("y", 501)
				return in
			},
			wantErr: true,
		},
		{
			name: "unknown level",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Level = "WARNING"
				return in
			},
			wantErr: true,
		},
		{
			name: "limit is capped at 50",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Limit = intPtr(100)
				return in
			},
			check: func(t *testing.T, q logsearch.Query) {
				if q.Limit != 50 {
					t.Fatalf("limit = %d, want 50", q.Limit)
				}
			},
		},
		{
			name: "limit below 1 is rejected",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Limit = intPtr(0)
				return in
			},
			wantErr: true,
		},
		{
			name: "group_by in sample mode is rejected",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.GroupBy = "level"
				return in
			},
			wantErr: true,
		},
		{
			name: "unknown group_by in count mode",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Mode = "count"
				in.GroupBy = "pod"
				return in
			},
			wantErr: true,
		},
		{
			name: "start without a timezone",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Start = "2026-12-10T10:00:00"
				return in
			},
			wantErr: true,
		},
		{
			name: "empty namespace value",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Namespaces = []string{"my", "  "}
				return in
			},
			wantErr: true,
		},
		{
			name: "more than 20 namespaces",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Namespaces = make([]string, 21)
				for i := range in.Namespaces {
					in.Namespaces[i] = fmt.Sprintf("ns-%d", i)
				}
				return in
			},
			wantErr: true,
		},
		{
			name: "missing purpose",
			input: func() logSearchInput {
				in := validLogSearchInput()
				in.Purpose = "  "
				return in
			},
			wantErr: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			q, err := validateLogToolInput(test.input(), now)
			if test.wantErr {
				if err == nil {
					t.Fatalf("validateLogToolInput(%+v) = no error, want an error", test.input())
				}
				return
			}
			if err != nil {
				t.Fatalf("validateLogToolInput: %v", err)
			}
			if test.check != nil {
				test.check(t, q)
			}
		})
	}
}

func TestLogToolScopeIntersection(t *testing.T) {
	tests := []struct {
		name      string
		requested []string
		allowed   []string
		all       bool
		want      []string
		wantErr   bool
	}{
		{name: "nil requested keeps the whole allowed set", allowed: []string{"my"}, want: []string{"my"}},
		{name: "allowed namespace passes", requested: []string{"my"}, allowed: []string{"my"}, want: []string{"my"}},
		{
			name: "subset passes through in requested order", requested: []string{"checkout", "my"},
			allowed: []string{"my", "checkout"}, want: []string{"checkout", "my"},
		},
		{
			name: "duplicates collapse", requested: []string{"my", "my"},
			allowed: []string{"my", "checkout"}, want: []string{"my"},
		},
		{name: "outsider is an error", requested: []string{"other"}, allowed: []string{"my"}, wantErr: true},
		{
			name: "one outsider fails the whole call", requested: []string{"my", "other"},
			allowed: []string{"my"}, wantErr: true,
		},
		{name: "empty allowed set is an error", requested: []string{"my"}, wantErr: true},
		{name: "all namespaces with no request stays nil", all: true},
		{
			name: "all namespaces keeps the requested list", requested: []string{"b", "a", "b"},
			all: true, want: []string{"b", "a"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := intersectNamespaces(test.requested, test.allowed, test.all)
			if test.wantErr {
				if err == nil {
					t.Fatalf("intersectNamespaces(%v, %v, %v) = %v, want an error",
						test.requested, test.allowed, test.all, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("intersectNamespaces: %v", err)
			}
			if strings.Join(got, ",") != strings.Join(test.want, ",") {
				t.Fatalf("intersectNamespaces = %v, want %v", got, test.want)
			}
		})
	}
}

func TestFormatLogResultAndCaps(t *testing.T) {
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	end := start.Add(40 * time.Minute)
	sampleQuery := logsearch.Query{
		Mode: logsearch.ModeSample, Namespaces: []string{"my"}, App: "order-service",
		Level: "ERROR", Phrase: "payment timeout", Start: start, End: end, Limit: 20,
	}

	t.Run("sample header and multiline hit", func(t *testing.T) {
		result := logsearch.Result{
			Mode: logsearch.ModeSample, Total: 1, Exact: true,
			Hits: []logsearch.Hit{{
				Time:      time.Date(2026, 12, 10, 10, 32, 1, 123000000, time.UTC),
				Namespace: "my", Pod: "order-service-7f9c-x2k4", App: "order-service", Level: "ERROR",
				Message: "payment timeout after 30s\nfirst stack frame\nsecond stack frame",
			}},
			Coverage: logsearch.CoverageMatched,
		}
		out := formatLogResult(sampleQuery, result)
		for _, want := range []string{
			"Log search:", "namespaces=my", "app=order-service", "level=ERROR",
			`phrase="payment timeout"`,
			"2026-12-10T10:00:00Z..2026-12-10T10:40:00Z",
			"Total: 1 (exact)",
			"2026-12-10T10:32:01.123Z my order-service-7f9c-x2k4 order-service ERROR payment timeout after 30s",
			"\n    first stack frame",
			"\n    second stack frame",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("formatted result missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("count header and buckets", func(t *testing.T) {
		query := logsearch.Query{
			Mode: logsearch.ModeCount, Namespaces: []string{"my"}, GroupBy: logsearch.GroupApp,
			Start: start, End: end,
		}
		result := logsearch.Result{
			Mode: logsearch.ModeCount, Total: 523, Exact: true,
			Buckets:  []logsearch.Bucket{{Key: "ERROR", Count: 400}, {Key: "WARN", Count: 123}},
			Coverage: logsearch.CoverageMatched,
		}
		out := formatLogResult(query, result)
		for _, want := range []string{
			"Log counts:", "namespaces=my", "Total: 523 (exact)", "ERROR 400", "WARN 123",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("formatted result missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("total above the tracking cap is a lower bound", func(t *testing.T) {
		out := formatLogResult(sampleQuery, logsearch.Result{
			Mode: logsearch.ModeSample, Total: 10000, Exact: false, Coverage: logsearch.CoverageMatched,
		})
		if !strings.Contains(out, "Total: 10000+ (lower bound)") {
			t.Fatalf("formatted result does not report a lower bound:\n%s", out)
		}
	})

	t.Run("truncated sample names the shown count", func(t *testing.T) {
		hits := make([]logsearch.Hit, 20)
		for i := range hits {
			hits[i] = logsearch.Hit{Time: start.Add(time.Duration(i) * time.Second), Namespace: "my", Message: "line"}
		}
		out := formatLogResult(sampleQuery, logsearch.Result{
			Mode: logsearch.ModeSample, Total: 1234, Exact: true, Hits: hits,
			Truncated: true, Coverage: logsearch.CoverageMatched,
		})
		if !strings.Contains(out, "20 of 1234 lines shown") {
			t.Fatalf("formatted result does not name the shown count:\n%s", out)
		}
	})

	t.Run("coverage hints on zero hits", func(t *testing.T) {
		noMatch := formatLogResult(sampleQuery, logsearch.Result{
			Mode: logsearch.ModeSample, Total: 0, Exact: true, Coverage: logsearch.CoverageNoMatch,
		})
		if !strings.Contains(noMatch, "logs exist for this scope") {
			t.Fatalf("no-match hint missing:\n%s", noMatch)
		}
		if !strings.Contains(noMatch, "structured level field") || !strings.Contains(noMatch, "use text") {
			t.Fatalf("no-match hint does not explain the level filter:\n%s", noMatch)
		}
		noLogs := formatLogResult(sampleQuery, logsearch.Result{
			Mode: logsearch.ModeSample, Total: 0, Exact: true, Coverage: logsearch.CoverageNoLogs,
		})
		if !strings.Contains(noLogs, "no logs for this scope") || !strings.Contains(noLogs, "may not be collected") {
			t.Fatalf("no-logs hint missing:\n%s", noLogs)
		}
	})

	t.Run("output stops at 64 KB", func(t *testing.T) {
		message := strings.Repeat("x", 1024)
		hits := make([]logsearch.Hit, 200)
		for i := range hits {
			hits[i] = logsearch.Hit{
				Time: start.Add(time.Duration(i) * time.Second), Namespace: "my",
				Pod: "order-abcde", App: "order", Level: "INFO", Message: message,
			}
		}
		out := formatLogResult(sampleQuery, logsearch.Result{
			Mode: logsearch.ModeSample, Total: 5000, Exact: true, Hits: hits,
			Truncated: true, Coverage: logsearch.CoverageMatched,
		})
		if len(out) > 64*1024 {
			t.Fatalf("formatted output = %d bytes, want at most 64 KB", len(out))
		}
		if !strings.Contains(out, "truncated") {
			t.Fatalf("64 KB output does not carry a truncation marker")
		}
		if !utf8.ValidString(out) {
			t.Fatal("formatted output is not valid UTF-8")
		}
	})
}

type fakeLogSearcher struct {
	calls  []logsearch.Query
	result logsearch.Result
	err    error
	// cancel, when set, cancels the run context as the search returns.
	cancel context.CancelFunc
}

func (f *fakeLogSearcher) Search(_ context.Context, q logsearch.Query) (logsearch.Result, error) {
	f.calls = append(f.calls, q)
	if f.cancel != nil {
		f.cancel()
	}
	return f.result, f.err
}

type fakeLogFinish struct {
	id     string
	status string
	result logsearch.Result
	output string
	reason string
	ctxErr error
}

type fakeLogSink struct {
	records   []logsearch.Query
	summaries []string
	finishes  []fakeLogFinish
}

func (f *fakeLogSink) Record(_ context.Context, call provider.Block, q logsearch.Query, summary string) (string, error) {
	f.records = append(f.records, q)
	f.summaries = append(f.summaries, summary)
	return fmt.Sprintf("ls-%d", len(f.records)), nil
}

func (f *fakeLogSink) Finish(ctx context.Context, id, status string, q logsearch.Query, result logsearch.Result, output, reason string) error {
	f.finishes = append(f.finishes, fakeLogFinish{
		id: id, status: status, result: result, output: output, reason: reason, ctxErr: ctx.Err(),
	})
	return nil
}

func logSearchToolCall(id, input string) provider.Block {
	return provider.Block{Type: "tool_call", ToolCallID: id, ToolName: "search_logs", Input: json.RawMessage(input)}
}

func logSearchCallInput(namespaces ...string) string {
	input := map[string]any{
		"purpose": "Find payment errors",
		"mode":    "sample",
		"text":    "payment timeout",
		"start":   "2026-12-10T10:00:00Z",
		"end":     "2026-12-10T10:40:00Z",
	}
	if len(namespaces) > 0 {
		input["namespaces"] = namespaces
	}
	encoded, _ := json.Marshal(input)
	return string(encoded)
}

func eventsOfType(events []Event, eventType string) []Event {
	var found []Event
	for _, event := range events {
		if event.Type == eventType {
			found = append(found, event)
		}
	}
	return found
}

func lastToolResult(t *testing.T, request provider.Request) provider.Block {
	t.Helper()
	last := request.Messages[len(request.Messages)-1]
	for _, block := range last.Content {
		if block.Type == "tool_result" {
			return block
		}
	}
	t.Fatalf("request has no tool_result: %+v", request.Messages)
	return provider.Block{}
}

func toolNames(tools []provider.Tool) string {
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return strings.Join(names, ",")
}

func intPtr(value int) *int { return &value }

func TestAgentRunsLogSearchTool(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			{Type: "text", Text: "Searching the logs"},
			logSearchToolCall("c1", logSearchCallInput("my")),
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "The payment service timed out."}}},
	}}
	searcher := &fakeLogSearcher{result: logsearch.Result{
		Mode: logsearch.ModeSample, Total: 2, Exact: true,
		Hits: []logsearch.Hit{{
			Time:      time.Date(2026, 12, 10, 10, 32, 1, 0, time.UTC),
			Namespace: "my", Pod: "order-service-7f9c-x2k4", App: "order-service",
			Level: "ERROR", Message: "payment timeout after 30s",
		}},
		Coverage: logsearch.CoverageMatched,
	}}
	sink := &fakeLogSink{}
	executorFake := &fakeExecutor{}
	var events []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: executorFake, Confirmer: &fakeConfirmer{approved: true},
		Tools: &fakeSink{},
		Logs: &LogTool{
			Searcher: searcher, Sink: sink,
			AllowedNamespaces: []string{"my"}, Now: time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC),
			UserTimeZone: "Asia/Shanghai",
		},
		Emit:     func(e Event) { events = append(events, e) },
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "why did payments fail?"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}

	if names := toolNames(providerFake.requests[0].Tools); names != "run_command,search_logs" {
		t.Fatalf("tools = %q, want run_command and search_logs", names)
	}
	if len(searcher.calls) != 1 {
		t.Fatalf("searcher calls = %d, want 1", len(searcher.calls))
	}
	if got := searcher.calls[0].Namespaces; len(got) != 1 || got[0] != "my" {
		t.Fatalf("searched namespaces = %v, want [my]", got)
	}
	if len(executorFake.requests) != 0 {
		t.Fatalf("executor ran %d commands, want 0", len(executorFake.requests))
	}

	started := eventsOfType(events, "log_search_started")
	if len(started) != 1 {
		t.Fatalf("log_search_started events = %d, want 1: %+v", len(started), events)
	}
	if started[0].ToolCallID != "c1" || started[0].LogSearchID != "ls-1" ||
		started[0].Purpose != "Find payment errors" {
		t.Fatalf("started event = %+v", started[0])
	}
	if !strings.Contains(started[0].Summary, "namespaces=my") {
		t.Fatalf("started summary = %q", started[0].Summary)
	}

	finished := eventsOfType(events, "log_search_finished")
	if len(finished) != 1 {
		t.Fatalf("log_search_finished events = %d, want 1: %+v", len(finished), events)
	}
	if finished[0].ToolCallID != "c1" || finished[0].LogSearchID != "ls-1" ||
		finished[0].Status != "finished" || finished[0].TotalHits != 2 || finished[0].Truncated {
		t.Fatalf("finished event = %+v", finished[0])
	}
	if !strings.Contains(finished[0].Output, "payment timeout after 30s") {
		t.Fatalf("finished output = %q", finished[0].Output)
	}

	if len(sink.records) != 1 || len(sink.finishes) != 1 {
		t.Fatalf("sink records = %d, finishes = %d, want 1 and 1", len(sink.records), len(sink.finishes))
	}
	if sink.finishes[0].id != "ls-1" || sink.finishes[0].status != "finished" ||
		sink.finishes[0].ctxErr != nil {
		t.Fatalf("sink finish = %+v", sink.finishes[0])
	}
	if !strings.Contains(sink.summaries[0], "namespaces=my") {
		t.Fatalf("sink summary = %q", sink.summaries[0])
	}

	result := lastToolResult(t, providerFake.requests[1])
	if result.IsError {
		t.Fatalf("tool result is an error: %q", result.Text)
	}
	if !strings.Contains(result.Text, "payment timeout after 30s") {
		t.Fatalf("tool result = %q, want the log line", result.Text)
	}
}

func TestAgentOmitsLogToolWhenNil(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "hi"}}},
	}}
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{}, Tools: &fakeSink{}, Emit: func(Event) {},
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "hi"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if names := toolNames(providerFake.requests[0].Tools); names != "run_command" {
		t.Fatalf("tools = %q, want only run_command", names)
	}
}

func TestAgentCapsLogSearchesPerRun(t *testing.T) {
	var calls []provider.Block
	for i := 0; i < 7; i++ {
		calls = append(calls, logSearchToolCall(fmt.Sprintf("c%d", i+1), logSearchCallInput("my")))
	}
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: calls},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "done"}}},
	}}
	searcher := &fakeLogSearcher{result: logsearch.Result{
		Mode: logsearch.ModeSample, Total: 1, Exact: true,
		Hits:     []logsearch.Hit{{Namespace: "my", Message: "line"}},
		Coverage: logsearch.CoverageMatched,
	}}
	sink := &fakeLogSink{}
	var events []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{}, Tools: &fakeSink{},
		Logs:     &LogTool{Searcher: searcher, Sink: sink, AllowedNamespaces: []string{"my"}},
		Emit:     func(e Event) { events = append(events, e) },
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "search"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(searcher.calls) != 6 {
		t.Fatalf("searcher calls = %d, want the default cap of 6", len(searcher.calls))
	}
	if len(sink.records) != 6 {
		t.Fatalf("sink records = %d, want 6", len(sink.records))
	}
	if started := eventsOfType(events, "log_search_started"); len(started) != 6 {
		t.Fatalf("log_search_started events = %d, want 6", len(started))
	}
	if finished := eventsOfType(events, "log_search_finished"); len(finished) != 6 {
		t.Fatalf("log_search_finished events = %d, want 6", len(finished))
	}
	// The seventh tool result is the cap error; the others carry the excerpt.
	last := providerFake.requests[1].Messages[len(providerFake.requests[1].Messages)-1]
	results := last.Content
	if len(results) != 7 {
		t.Fatalf("tool results = %d, want 7", len(results))
	}
	if !results[6].IsError || !strings.Contains(strings.ToLower(results[6].Text), "limit") {
		t.Fatalf("seventh tool result = %+v, want a limit error", results[6])
	}
	for i := 0; i < 6; i++ {
		if results[i].IsError {
			t.Fatalf("tool result %d unexpectedly failed: %q", i, results[i].Text)
		}
	}
}

func TestAgentRefusesDisallowedNamespaceWithoutSearch(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			logSearchToolCall("c1", logSearchCallInput("other")),
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "I cannot search there."}}},
	}}
	searcher := &fakeLogSearcher{}
	sink := &fakeLogSink{}
	var events []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{}, Tools: &fakeSink{},
		Logs:     &LogTool{Searcher: searcher, Sink: sink, AllowedNamespaces: []string{"my"}},
		Emit:     func(e Event) { events = append(events, e) },
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "search other"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(searcher.calls) != 0 {
		t.Fatalf("searcher calls = %d, want 0", len(searcher.calls))
	}
	if len(sink.records) != 0 || len(sink.finishes) != 0 {
		t.Fatalf("sink records = %d, finishes = %d, want no row", len(sink.records), len(sink.finishes))
	}
	if len(eventsOfType(events, "log_search_started")) != 0 ||
		len(eventsOfType(events, "log_search_finished")) != 0 {
		t.Fatalf("namespace violation emitted log events: %+v", events)
	}
	result := lastToolResult(t, providerFake.requests[1])
	if !result.IsError || !strings.Contains(result.Text, "outside") {
		t.Fatalf("tool result = %+v, want a namespace error", result)
	}
}

func TestAgentInterruptedLogSearchDoesNotFail(t *testing.T) {
	// A Stop or a disconnected browser cancels the run context. The row and the
	// finished event must read interrupted, not failed (design §9.2).
	t.Run("searcher error with a canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		providerFake := &fakeProvider{responses: []provider.Response{
			{StopReason: "tool_use", Content: []provider.Block{
				logSearchToolCall("c1", logSearchCallInput("my")),
			}},
			{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "stopped"}}},
		}}
		searcher := &fakeLogSearcher{cancel: cancel, err: context.Canceled}
		sink := &fakeLogSink{}
		var events []Event
		if _, err := RunAgent(ctx, AgentConfig{
			Provider: providerFake, Executor: &fakeExecutor{}, Tools: &fakeSink{},
			Logs:     &LogTool{Searcher: searcher, Sink: sink, AllowedNamespaces: []string{"my"}},
			Emit:     func(e Event) { events = append(events, e) },
			Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "search"}}}},
		}); err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(sink.finishes) != 1 || sink.finishes[0].status != "interrupted" ||
			sink.finishes[0].ctxErr != nil {
			t.Fatalf("sink finishes = %+v, want one interrupted finish with a live context", sink.finishes)
		}
		finished := eventsOfType(events, "log_search_finished")
		if len(finished) != 1 || finished[0].Status != "interrupted" ||
			finished[0].Reason != "interrupted by the user" {
			t.Fatalf("log_search_finished = %+v, want interrupted with the user reason", finished)
		}
		result := lastToolResult(t, providerFake.requests[1])
		if !result.IsError || !strings.Contains(result.Text, "interrupted") {
			t.Fatalf("tool result = %+v, want an interruption error", result)
		}
	})

	t.Run("successful result with a canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		providerFake := &fakeProvider{responses: []provider.Response{
			{StopReason: "tool_use", Content: []provider.Block{
				logSearchToolCall("c1", logSearchCallInput("my")),
			}},
			{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "stopped"}}},
		}}
		searcher := &fakeLogSearcher{
			cancel: cancel,
			result: logsearch.Result{
				Mode: logsearch.ModeSample, Total: 1, Exact: true,
				Hits:     []logsearch.Hit{{Namespace: "my", Message: "payment timeout"}},
				Coverage: logsearch.CoverageMatched,
			},
		}
		sink := &fakeLogSink{}
		var events []Event
		if _, err := RunAgent(ctx, AgentConfig{
			Provider: providerFake, Executor: &fakeExecutor{}, Tools: &fakeSink{},
			Logs:     &LogTool{Searcher: searcher, Sink: sink, AllowedNamespaces: []string{"my"}},
			Emit:     func(e Event) { events = append(events, e) },
			Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "search"}}}},
		}); err != nil {
			t.Fatalf("RunAgent: %v", err)
		}
		if len(sink.finishes) != 1 || sink.finishes[0].status != "interrupted" ||
			sink.finishes[0].reason != "interrupted by the user" || sink.finishes[0].ctxErr != nil {
			t.Fatalf("sink finishes = %+v, want one interrupted finish with a live context", sink.finishes)
		}
		finished := eventsOfType(events, "log_search_finished")
		if len(finished) != 1 || finished[0].Status != "interrupted" {
			t.Fatalf("log_search_finished = %+v, want interrupted", finished)
		}
		if !strings.Contains(finished[0].Output, "payment timeout") {
			t.Fatalf("interrupted output = %q, want the excerpt", finished[0].Output)
		}
		if result := lastToolResult(t, providerFake.requests[1]); !result.IsError {
			t.Fatalf("tool result = %+v, want an interruption error", result)
		}
	})
}

func TestAgentLogSearchFailureReturnsGenericError(t *testing.T) {
	providerFake := &fakeProvider{responses: []provider.Response{
		{StopReason: "tool_use", Content: []provider.Block{
			logSearchToolCall("c1", logSearchCallInput("my")),
		}},
		{StopReason: "end_turn", Content: []provider.Block{{Type: "text", Text: "The log store is unavailable."}}},
	}}
	searcher := &fakeLogSearcher{err: fmt.Errorf("%w: dial tcp 10.0.0.1:9200", logsearch.ErrUnavailable)}
	sink := &fakeLogSink{}
	var events []Event
	if _, err := RunAgent(context.Background(), AgentConfig{
		Provider: providerFake, Executor: &fakeExecutor{}, Tools: &fakeSink{},
		Logs:     &LogTool{Searcher: searcher, Sink: sink, AllowedNamespaces: []string{"my"}},
		Emit:     func(e Event) { events = append(events, e) },
		Messages: []provider.Message{{Role: "user", Content: []provider.Block{{Type: "text", Text: "search"}}}},
	}); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	result := lastToolResult(t, providerFake.requests[1])
	if !result.IsError || !strings.Contains(result.Text, "log store unavailable") {
		t.Fatalf("tool result = %+v, want a generic unavailable error", result)
	}
	if strings.Contains(result.Text, "10.0.0.1") {
		t.Fatalf("tool result leaked the internal address: %q", result.Text)
	}
	if len(sink.finishes) != 1 || sink.finishes[0].status != "failed" ||
		sink.finishes[0].ctxErr != nil {
		t.Fatalf("sink finishes = %+v, want one failed finish", sink.finishes)
	}
	finished := eventsOfType(events, "log_search_finished")
	if len(finished) != 1 || finished[0].Status != "failed" {
		t.Fatalf("log_search_finished = %+v, want one failed event", finished)
	}
	if len(eventsOfType(events, "log_search_started")) != 1 {
		t.Fatalf("log_search_started missing: %+v", events)
	}
	// The run continues after the failed search.
	if len(providerFake.requests) != 2 {
		t.Fatalf("provider requests = %d, want 2 (the run continues)", len(providerFake.requests))
	}
	if len(eventsOfType(events, "run_finished")) != 1 {
		t.Fatalf("run did not finish: %+v", events)
	}
}
