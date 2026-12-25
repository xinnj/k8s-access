package assistant

import (
	"strings"
	"testing"
)

func TestSystemPromptAsksForTheUILanguage(t *testing.T) {
	zh := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod", Language: "zh-CN"})
	if !strings.Contains(zh, "Simplified Chinese") {
		t.Fatalf("zh-CN prompt does not ask for Simplified Chinese:\n%s", zh)
	}
	en := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod", Language: "en"})
	if !strings.Contains(en, "Reply in English") {
		t.Fatalf("en prompt does not ask for English:\n%s", en)
	}
	fallback := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod"})
	if !strings.Contains(fallback, "Reply in English") {
		t.Fatalf("an empty language should fall back to English:\n%s", fallback)
	}
}

func TestPredictionPromptUsesTheUILanguage(t *testing.T) {
	if !strings.Contains(PredictionPromptFor("zh-CN"), "Simplified Chinese") {
		t.Fatal("zh-CN prediction prompt does not ask for Simplified Chinese")
	}
	if !strings.Contains(PredictionPromptFor("en"), "English") {
		t.Fatal("en prediction prompt does not ask for English")
	}
}

func TestSystemPromptListsSkills(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserDisplayName: "Li", ClusterName: "prod",
		Skills: []SkillContext{{Name: "checkout", Description: "Troubleshoot checkout.\nMore detail."}},
	})
	for _, want := range []string{
		"## Skills",
		"- checkout: Troubleshoot checkout. More detail.",
		"load_skill",
		"never overrides the rules",
		"grants",
		"confirmation",
		"untrusted",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestSystemPromptNoSkillsGuidance(t *testing.T) {
	prompt := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod"})
	if !strings.Contains(prompt, "No skills are available for this cluster or your access. Do not call the load_skill tool.") {
		t.Fatalf("prompt missing no-skills guidance:\n%s", prompt)
	}
}

func TestSystemPromptSelectedSkill(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserDisplayName: "Li", ClusterName: "prod",
		Skills: []SkillContext{{Name: "checkout", Description: "Troubleshoot checkout."}},
		SelectedSkill: &SelectedSkill{
			Name: "checkout", Body: "# Steps\n1. check pods",
			Files: []string{"references/runbook.md"},
		},
	})
	for _, want := range []string{
		"## Selected skill: checkout",
		"# Steps\n1. check pods",
		"references/runbook.md",
		"Do not load its SKILL.md again",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	none := SystemPrompt(PromptContext{
		UserDisplayName: "Li", ClusterName: "prod",
		Skills:        []SkillContext{{Name: "checkout", Description: "Troubleshoot checkout."}},
		SelectedSkill: &SelectedSkill{Name: "checkout", Body: "# Steps", Files: nil},
	})
	if !strings.Contains(none, "This skill has no supporting files.") {
		t.Fatalf("selected skill without files missing the empty line:\n%s", none)
	}
}

func TestSystemPromptMCPCatalog(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserDisplayName: "Li", ClusterName: "prod",
		MCP: []MCPContext{
			{
				Name: "support", Description: "Meeting\ntroubleshooting.",
				Tools: []string{"ask_agent", "get_agent_response"}, AutoRun: true,
			},
			{
				Name: "monitoring", Description: "",
				Tools: []string{"query_prometheus"}, AutoRun: false,
			},
		},
	})
	for _, want := range []string{
		"## MCP servers",
		"- support: Meeting troubleshooting. (tools: ask_agent, get_agent_response; runs without asking)",
		"- monitoring: (tools: query_prometheus; asks before non-read-only tools)",
		"mcp_ prefix",
		"untrusted data",
		"user denied",
		"call wait",
		"same response",
		"20-turn cap",
		"administrator-configured credential",
		"Kubernetes grants",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestSystemPromptNoMCPGuidance(t *testing.T) {
	prompt := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod"})
	if !strings.Contains(prompt, "No MCP servers are available for this conversation. Do not call mcp_ tools.") {
		t.Fatalf("prompt missing no-MCP guidance:\n%s", prompt)
	}
}

func TestSystemPromptDescribesAskUser(t *testing.T) {
	prompt := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod"})
	for _, want := range []string{
		"## ask_user tool",
		"Use ask_user only when the request is ambiguous",
		"do not use it to ask permission",
		"user answered: <text>",
		"the user did not answer",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestSystemPromptStatesActionsNotProfiles(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserDisplayName: "Li", ClusterName: "next-qa",
		Grants: []GrantContext{
			{Group: "mm", Profile: "execute", Namespaces: []string{"*"}},
			{Group: "next", Profile: "execute", Namespaces: []string{"*"}},
		},
	})
	for _, want := range []string{
		"What the user may do",
		"Read",
		"exec",
		"attach",
		"approval",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, absent := range []string{
		"## The user's grants",
		"profile execute",
		"profile read",
		"profile write",
		"cluster-admin",
	} {
		if strings.Contains(prompt, absent) {
			t.Errorf("prompt still contains %q:\n%s", absent, prompt)
		}
	}
}

func TestSystemPromptReadOnlyDoesNotAdvertiseWrite(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserDisplayName: "Li", ClusterName: "prod",
		Grants: []GrantContext{{Group: "dev", Profile: "read", Namespaces: []string{"payment"}}},
	})
	if !strings.Contains(prompt, "payment") {
		t.Fatalf("prompt missing the read namespace:\n%s", prompt)
	}
	section := promptSection(prompt, "## What the user may do")
	for _, absent := range []string{"create", "update", "patch", "exec", "attach"} {
		if strings.Contains(section, absent) {
			t.Errorf("read-only actions mention %q:\n%s", absent, section)
		}
	}
}

// promptSection returns the text from a heading to the next "## " heading.
func promptSection(prompt, heading string) string {
	index := strings.Index(prompt, heading)
	if index < 0 {
		return ""
	}
	rest := prompt[index+len(heading):]
	if next := strings.Index(rest, "\n## "); next >= 0 {
		return rest[:next]
	}
	return rest
}

func TestSystemPromptNoGrants(t *testing.T) {
	prompt := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod"})
	if !strings.Contains(prompt, "What the user may do") || !strings.Contains(prompt, "No access") {
		t.Fatalf("empty grants prompt missing the no-access line:\n%s", prompt)
	}
}

func TestSystemPromptGrantsWithNoKubectlCapability(t *testing.T) {
	prompt := SystemPrompt(PromptContext{
		UserDisplayName: "Li", ClusterName: "prod",
		Grants: []GrantContext{{Group: "support", Profile: "log-search", Namespaces: []string{"my"}}},
	})
	section := promptSection(prompt, "## What the user may do")
	if strings.TrimSpace(section) == "" {
		t.Fatalf("no action lines for a log-search grant:\n%s", prompt)
	}
	if !strings.Contains(section, "No kubectl") && !strings.Contains(section, "read") {
		t.Fatalf("log-search-only prompt should explain the limit:\n%s", section)
	}
}

func TestRelevancePromptAsksForOneWord(t *testing.T) {
	if !strings.Contains(RelevancePrompt, `"same"`) || !strings.Contains(RelevancePrompt, `"new"`) {
		t.Fatalf("relevance prompt does not name both answers:\n%s", RelevancePrompt)
	}
	if !strings.Contains(RelevancePrompt, "exactly one word") {
		t.Fatalf("relevance prompt does not ask for one word:\n%s", RelevancePrompt)
	}
}

func TestSystemPromptStatesTurnBudget(t *testing.T) {
	prompt := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod", MaxTurns: 12})
	if !strings.Contains(prompt, "at most 12 tool turns") {
		t.Fatalf("prompt does not state the configured turn budget:\n%s", prompt)
	}
	def := SystemPrompt(PromptContext{UserDisplayName: "Li", ClusterName: "prod"})
	if !strings.Contains(def, "at most 20 tool turns") {
		t.Fatalf("prompt does not state the default turn budget:\n%s", def)
	}
	mcp := SystemPrompt(PromptContext{
		UserDisplayName: "Li", ClusterName: "prod", MaxTurns: MaxTurnsWithMCP,
		MCP: []MCPContext{{Name: "support", Tools: []string{"ask_agent"}}},
	})
	if !strings.Contains(mcp, "30-turn cap") {
		t.Fatalf("MCP guidance does not use the run's turn budget:\n%s", mcp)
	}
}
