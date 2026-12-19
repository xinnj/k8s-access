package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/xinnj/k8s-access/internal/assistant/provider"
)

func loadSkillTurn(id, input string) provider.Response {
	return provider.Response{
		StopReason: "tool_use",
		Content: []provider.Block{{
			Type: "tool_call", ToolCallID: id, ToolName: SkillToolName, Input: json.RawMessage(input),
		}},
	}
}

func answerTurn(text string) provider.Response {
	return provider.Response{Content: []provider.Block{{Type: "text", Text: text}}}
}

func initialMessages() []provider.Message {
	return []provider.Message{{
		Role: "user", Content: []provider.Block{{Type: "text", Text: "help"}},
	}}
}

func lastToolResults(req provider.Request) []provider.Block {
	if len(req.Messages) == 0 {
		return nil
	}
	var results []provider.Block
	for _, block := range req.Messages[len(req.Messages)-1].Content {
		if block.Type == "tool_result" {
			results = append(results, block)
		}
	}
	return results
}

func hasTool(req provider.Request, name string) bool {
	for _, tool := range req.Tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func runSkillTest(t *testing.T, responses []provider.Response, tool *SkillTool, executor Executor, confirmer Confirmer, sink ToolSink) (*fakeProvider, []Event) {
	t.Helper()
	fake := &fakeProvider{responses: responses}
	var events []Event
	_, err := RunAgent(context.Background(), AgentConfig{
		Provider:  fake,
		System:    "system",
		Messages:  initialMessages(),
		Executor:  executor,
		Confirmer: confirmer,
		Tools:     sink,
		Skills:    tool,
		Emit:      func(event Event) { events = append(events, event) },
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	return fake, events
}

func TestRunAgentLoadsSkillAndSupportingFile(t *testing.T) {
	var readSkill, readFile string
	tool := &SkillTool{
		Skills: []SkillDoc{{
			Name: "checkout", Description: "Troubleshoot checkout.",
			Body: "# Steps", Files: []string{"references/runbook.md"},
		}},
		ReadFile: func(_ context.Context, skill, file string) (string, error) {
			readSkill, readFile = skill, file
			return "runbook body", nil
		},
	}
	fake, events := runSkillTest(t, []provider.Response{
		loadSkillTurn("c1", `{"name":"checkout"}`),
		loadSkillTurn("c2", `{"name":"checkout","file":"references/runbook.md"}`),
		answerTurn("done"),
	}, tool, nil, nil, nil)

	if len(fake.requests) != 3 {
		t.Fatalf("provider calls = %d, want 3", len(fake.requests))
	}
	if !hasTool(fake.requests[0], SkillToolName) {
		t.Fatal("load_skill was not offered in the tool list")
	}
	for _, req := range fake.requests {
		for _, offered := range req.Tools {
			if offered.Name != SkillToolName {
				continue
			}
			if !strings.Contains(string(offered.InputSchema), `"required": ["name"]`) &&
				!strings.Contains(string(offered.InputSchema), `"required":["name"]`) {
				t.Fatalf("load_skill schema missing required name: %s", offered.InputSchema)
			}
		}
	}
	first := lastToolResults(fake.requests[1])
	if len(first) != 1 || first[0].IsError {
		t.Fatalf("first tool results = %+v", first)
	}
	if !strings.Contains(first[0].Text, "# Steps") ||
		!strings.Contains(first[0].Text, "Supporting files (call load_skill with file set to one of these paths): references/runbook.md") {
		t.Fatalf("first tool result = %q", first[0].Text)
	}
	second := lastToolResults(fake.requests[2])
	if len(second) != 1 || second[0].IsError || second[0].Text != "runbook body" {
		t.Fatalf("second tool results = %+v", second)
	}
	if readSkill != "checkout" || readFile != "references/runbook.md" {
		t.Fatalf("ReadFile args = %q/%q", readSkill, readFile)
	}

	var loaded []Event
	for _, event := range events {
		if event.Type == "skill_loaded" {
			loaded = append(loaded, event)
		}
	}
	if len(loaded) != 2 {
		t.Fatalf("skill_loaded events = %+v", loaded)
	}
	if loaded[0].Skill != "checkout" || loaded[0].SkillFile != "" || loaded[0].ToolCallID != "c1" {
		t.Fatalf("first event = %+v", loaded[0])
	}
	if loaded[1].Skill != "checkout" || loaded[1].SkillFile != "references/runbook.md" || loaded[1].ToolCallID != "c2" {
		t.Fatalf("second event = %+v", loaded[1])
	}
}

func TestRunAgentLoadSkillErrors(t *testing.T) {
	executor := &fakeExecutor{}
	tool := &SkillTool{
		Skills: []SkillDoc{
			{Name: "checkout", Description: "d", Body: "# Body", Files: []string{"references/runbook.md"}},
			{Name: "bare", Description: "d", Body: "# Bare"},
		},
		ReadFile: func(context.Context, string, string) (string, error) { return "text", nil },
	}
	fake, events := runSkillTest(t, []provider.Response{
		loadSkillTurn("c1", `{"name":"nope"}`),
		loadSkillTurn("c2", `{"name":"checkout","file":"nope.md"}`),
		loadSkillTurn("c3", `{"name":"bare","file":"nope.md"}`),
		loadSkillTurn("c4", `{"name":"checkout","file":"SKILL.md"}`),
		answerTurn("done"),
	}, tool, executor, nil, nil)
	if len(executor.requests) != 0 {
		t.Fatal("load_skill calls reached the command executor")
	}
	first := lastToolResults(fake.requests[1])
	second := lastToolResults(fake.requests[2])
	third := lastToolResults(fake.requests[3])
	fourth := lastToolResults(fake.requests[4])
	if len(first) != 1 || !first[0].IsError || !strings.Contains(first[0].Text, "unknown skill: nope") ||
		!strings.Contains(first[0].Text, "checkout") {
		t.Fatalf("unknown skill result = %+v", first)
	}
	if len(second) != 1 || !second[0].IsError || !strings.Contains(second[0].Text, "no file nope.md in skill checkout") ||
		!strings.Contains(second[0].Text, "references/runbook.md") {
		t.Fatalf("unknown file result = %+v", second)
	}
	if len(third) != 1 || !third[0].IsError || !strings.Contains(third[0].Text, "This skill has no supporting files.") {
		t.Fatalf("no-files result = %+v", third)
	}
	if len(fourth) != 1 || fourth[0].IsError || !strings.Contains(fourth[0].Text, "# Body") {
		t.Fatalf("SKILL.md file result = %+v", fourth)
	}
	var loaded []Event
	for _, event := range events {
		if event.Type == "skill_loaded" {
			loaded = append(loaded, event)
		}
	}
	if len(loaded) != 1 || loaded[0].ToolCallID != "c4" || loaded[0].SkillFile != "" {
		t.Fatalf("skill_loaded events = %+v, want only the SKILL.md load", loaded)
	}

	t.Run("unavailable", func(t *testing.T) {
		executor := &fakeExecutor{}
		fake, events := runSkillTest(t, []provider.Response{
			loadSkillTurn("c1", `{"name":"checkout"}`),
			answerTurn("done"),
		}, nil, executor, nil, nil)
		if len(executor.requests) != 0 {
			t.Fatal("load_skill without skills reached the command executor")
		}
		results := lastToolResults(fake.requests[1])
		if len(results) != 1 || !results[0].IsError ||
			results[0].Text != "skills are not available for this conversation" {
			t.Fatalf("unavailable result = %+v", results)
		}
		for _, event := range events {
			if event.Type == "skill_loaded" {
				t.Fatalf("unavailable load emitted an event: %+v", event)
			}
		}
	})
}

func TestRunAgentLoadSkillLimits(t *testing.T) {
	t.Run("call cap", func(t *testing.T) {
		tool := &SkillTool{
			Skills:   []SkillDoc{{Name: "checkout", Description: "d", Body: "# Body"}},
			ReadFile: func(context.Context, string, string) (string, error) { return "x", nil },
			MaxLoads: 2,
		}
		fake, _ := runSkillTest(t, []provider.Response{
			loadSkillTurn("c1", `{"name":"checkout"}`),
			loadSkillTurn("c2", `{"name":"checkout"}`),
			loadSkillTurn("c3", `{"name":"checkout"}`),
			answerTurn("done"),
		}, tool, nil, nil, nil)
		first := lastToolResults(fake.requests[1])
		second := lastToolResults(fake.requests[2])
		third := lastToolResults(fake.requests[3])
		if len(first) != 1 || first[0].IsError || len(second) != 1 || second[0].IsError {
			t.Fatalf("first two calls = %+v / %+v", first, second)
		}
		if len(third) != 1 || !third[0].IsError ||
			!strings.Contains(third[0].Text, "skill load limit reached for this run (2 calls)") {
			t.Fatalf("third call = %+v", third)
		}
	})

	t.Run("file truncation and total budget", func(t *testing.T) {
		large := strings.Repeat("a", 40*1024)
		tool := &SkillTool{
			Skills:   []SkillDoc{{Name: "big", Description: "d", Body: "# Body", Files: []string{"large.md"}}},
			ReadFile: func(context.Context, string, string) (string, error) { return large, nil },
		}
		fake, _ := runSkillTest(t, []provider.Response{
			loadSkillTurn("c1", `{"name":"big","file":"large.md"}`),
			loadSkillTurn("c2", `{"name":"big","file":"large.md"}`),
			loadSkillTurn("c3", `{"name":"big","file":"large.md"}`),
			answerTurn("done"),
		}, tool, nil, nil, nil)
		first := lastToolResults(fake.requests[1])[0]
		second := lastToolResults(fake.requests[2])[0]
		third := lastToolResults(fake.requests[3])[0]
		if first.IsError || !strings.HasSuffix(first.Text, "[file truncated at 32 KB]\n") {
			t.Fatalf("first result not truncated at 32 KiB: %q", first.Text[len(first.Text)-40:])
		}
		if len(first.Text) != 32*1024+len(skillTruncatedMarker) {
			t.Fatalf("first result length = %d", len(first.Text))
		}
		if second.IsError || !strings.HasSuffix(second.Text, "[file truncated at 32 KB]\n") {
			t.Fatalf("second result = %q", second.Text[len(second.Text)-40:])
		}
		if !third.IsError || third.Text != "skill content limit reached for this run (64 KB)" {
			t.Fatalf("third result = %+v", third)
		}
	})

	t.Run("partial remaining budget", func(t *testing.T) {
		payload := strings.Repeat("b", 20*1024)
		tool := &SkillTool{
			Skills:        []SkillDoc{{Name: "big", Description: "d", Body: "# Body", Files: []string{"f.md"}}},
			ReadFile:      func(context.Context, string, string) (string, error) { return payload, nil },
			MaxTotalBytes: 32 * 1024,
		}
		fake, _ := runSkillTest(t, []provider.Response{
			loadSkillTurn("c1", `{"name":"big","file":"f.md"}`),
			loadSkillTurn("c2", `{"name":"big","file":"f.md"}`),
			answerTurn("done"),
		}, tool, nil, nil, nil)
		first := lastToolResults(fake.requests[1])[0]
		second := lastToolResults(fake.requests[2])[0]
		wantBody := 12 * 1024
		if first.IsError || len(first.Text) != 20*1024 {
			t.Fatalf("first result len = %d err=%v", len(first.Text), first.IsError)
		}
		if second.IsError || !strings.HasPrefix(second.Text, strings.Repeat("b", wantBody)) ||
			!strings.HasSuffix(second.Text, "[file truncated: skill content limit reached]\n") ||
			len(second.Text) != wantBody+len(skillBudgetMarker) {
			t.Fatalf("second result = %q (len %d)", second.Text, len(second.Text))
		}
	})

	t.Run("utf8 boundary", func(t *testing.T) {
		// Each rune is two bytes; 32 KiB is even, so use a primary body odd length to force
		// a split boundary via a custom MaxFileBytes.
		payload := strings.Repeat("é", 100) // 200 bytes
		tool := &SkillTool{
			Skills:       []SkillDoc{{Name: "u", Description: "d", Body: "# Body", Files: []string{"f.md"}}},
			ReadFile:     func(context.Context, string, string) (string, error) { return payload, nil },
			MaxFileBytes: 21,
		}
		fake, _ := runSkillTest(t, []provider.Response{
			loadSkillTurn("c1", `{"name":"u","file":"f.md"}`),
			answerTurn("done"),
		}, tool, nil, nil, nil)
		results := lastToolResults(fake.requests[1])
		text := strings.TrimSuffix(results[0].Text, skillTruncatedMarker)
		if len(text) != 20 || !utf8.ValidString(text) {
			t.Fatalf("truncated text len=%d valid=%v", len(text), utf8.ValidString(text))
		}
	})
}

func TestRunAgentLoadSkillIsNotACommand(t *testing.T) {
	executor := &fakeExecutor{}
	confirmer := &fakeConfirmer{approved: true}
	tool := &SkillTool{
		Skills:   []SkillDoc{{Name: "checkout", Description: "d", Body: "# Body"}},
		ReadFile: func(context.Context, string, string) (string, error) { return "x", nil },
	}
	runSkillTest(t, []provider.Response{
		loadSkillTurn("c1", `{"name":"checkout"}`),
		answerTurn("done"),
	}, tool, executor, confirmer, nil)
	if len(executor.requests) != 0 {
		t.Fatalf("executor calls = %d, want 0", len(executor.requests))
	}
	if len(confirmer.calls) != 0 {
		t.Fatalf("confirmer calls = %d, want 0", len(confirmer.calls))
	}
}
