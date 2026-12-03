package assistant

import "testing"

func TestRedactModelCopy(t *testing.T) {
	readOnly := Verdict{Kind: KindReadOnly}
	if got := ModelCopy("logs", readOnly, "analysis"); got != "logs" {
		t.Fatalf("analysis copy = %q", got)
	}
	if got := ModelCopy("logs", readOnly, "display"); got != "" {
		t.Fatalf("display copy = %q, want empty", got)
	}
	sensitive := Verdict{Kind: KindReadOnly, Sensitive: true}
	if got := ModelCopy("password: hunter2", sensitive, "analysis"); got != "" {
		t.Fatalf("sensitive copy = %q, want empty", got)
	}
}

func TestRedactHelmValues(t *testing.T) {
	parsed, err := ParseCommand("helm get values web")
	if err != nil || !parsed.Verdict.Sensitive {
		t.Fatalf("helm get values verdict = %+v, err = %v", parsed, err)
	}
	if ModelCopy("dbPassword: x", parsed.Verdict, "analysis") != "" {
		t.Fatal("helm values must be withheld")
	}
}
