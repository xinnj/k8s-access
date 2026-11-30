package bootstrap_test

import (
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/bootstrap"
)

func TestNormalizeServerURL(t *testing.T) {
	valid := map[string]string{
		"https://api.example:6443":    "https://api.example:6443",
		" https://api.example:6443/ ": "https://api.example:6443",
		"HTTPS://api.example":         "https://api.example",
		"https://[2001:db8::1]:6443":  "https://[2001:db8::1]:6443",
		"https://10.184.101.51:6443":  "https://10.184.101.51:6443",
	}
	for input, want := range valid {
		got, err := bootstrap.NormalizeServerURL(input)
		if err != nil {
			t.Errorf("NormalizeServerURL(%q): %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeServerURL(%q) = %q, want %q", input, got, want)
		}
	}

	invalid := []string{
		"",
		"api.example:6443",
		"http://api.example:6443",
		"https://",
		"https://:6443",
		"https://user:pass@api.example:6443",
		"https://api.example:6443/prefix",
		"https://api.example:6443?debug=1",
		"https://api.example:6443?",
		"https://api.example:6443#fragment",
	}
	for _, input := range invalid {
		if _, err := bootstrap.NormalizeServerURL(input); err == nil {
			t.Errorf("NormalizeServerURL accepted %q", input)
		}
	}
}

func TestNormalizeTLSServerName(t *testing.T) {
	valid := map[string]string{
		"":              "",
		" api.example ": "api.example",
		"api.example":   "api.example",
		"10.184.101.51": "10.184.101.51",
		"2001:db8::1":   "2001:db8::1",
	}
	for input, want := range valid {
		got, err := bootstrap.NormalizeTLSServerName(input)
		if err != nil {
			t.Errorf("NormalizeTLSServerName(%q): %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeTLSServerName(%q) = %q, want %q", input, got, want)
		}
	}

	invalid := []string{
		"api example",
		"api.example/path",
		"api.example:6443",
		"api\t.example",
		strings.Repeat("a", 254),
	}
	for _, input := range invalid {
		if _, err := bootstrap.NormalizeTLSServerName(input); err == nil {
			t.Errorf("NormalizeTLSServerName accepted %q", input)
		}
	}
}
