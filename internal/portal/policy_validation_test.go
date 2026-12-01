package portal

import (
	"strings"
	"testing"
)

func TestValidateNamespace(t *testing.T) {
	valid := []string{
		"default",
		"ai",
		"a-b",
		"a1",
		"*",
		" ai ",
		"a" + strings.Repeat("b", 62),
	}
	for _, value := range valid {
		if err := validateNamespace(value); err != nil {
			t.Errorf("validateNamespace(%q) = %v, want nil", value, err)
		}
	}

	invalid := []string{
		"AI",
		"a_b",
		"-a",
		"a-",
		"a.b",
		"",
		" AI ",
		strings.Repeat("a", 64),
	}
	for _, value := range invalid {
		if err := validateNamespace(value); err == nil {
			t.Errorf("validateNamespace(%q) = nil, want error", value)
		}
	}

	if err := validateNamespace("AI"); err == nil || !strings.Contains(err.Error(), `invalid namespace "AI"`) {
		t.Errorf("error = %v, want it to name the namespace", err)
	}
}
