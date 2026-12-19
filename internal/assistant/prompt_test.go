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
