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
