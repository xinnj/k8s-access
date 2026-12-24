package assistant

import (
	"strings"
	"testing"

	"github.com/xinnj/k8s-access/internal/bootstrap"
)

// The capability table must match the backend ClusterRole rules, which are the source
// of truth. A rules change that is not mirrored here breaks this test.
func TestProfileCapabilitiesMatchBootstrapRules(t *testing.T) {
	ruleHas := func(role, resource, verb string) bool {
		for _, rule := range bootstrap.ProfileRules["k8s-access:"+role] {
			hasResource := false
			for _, r := range rule.Resources {
				if r == resource || r == "*" {
					hasResource = true
				}
			}
			if !hasResource {
				continue
			}
			for _, v := range rule.Verbs {
				if v == verb || v == "*" {
					return true
				}
			}
		}
		return false
	}
	for _, role := range []string{"read", "write", "execute", "cluster-admin"} {
		cap := CapabilitiesOf(role)
		if got, want := cap.CanExec, ruleHas(role, "pods/exec", "create") && ruleHas(role, "pods/attach", "create"); got != want {
			t.Errorf("%s CanExec = %v, want %v", role, got, want)
		}
		if got, want := cap.CanWrite, ruleHas(role, "pods", "patch"); got != want {
			t.Errorf("%s CanWrite = %v, want %v", role, got, want)
		}
		if got, want := cap.CanRead, ruleHas(role, "pods", "get"); got != want {
			t.Errorf("%s CanRead = %v, want %v", role, got, want)
		}
		if got, want := cap.CanListSecrets, ruleHas(role, "secrets", "list"); got != want {
			t.Errorf("%s CanListSecrets = %v, want %v", role, got, want)
		}
		if got, want := cap.ClusterAdmin, role == "cluster-admin"; got != want {
			t.Errorf("%s ClusterAdmin = %v, want %v", role, got, want)
		}
	}
}

func TestCapabilitiesOfUnknownProfile(t *testing.T) {
	if got := CapabilitiesOf("mystery"); got != (ProfileCapabilities{}) {
		t.Fatalf("unknown profile = %+v, want zero", got)
	}
}

func TestActionsForCollapsesGrants(t *testing.T) {
	lines := ActionsFor([]GrantContext{
		{Group: "ops", Profile: "read", Namespaces: []string{"payment"}},
		{Group: "ops", Profile: "write", Namespaces: []string{"canary"}},
		{Group: "ops", Profile: "execute", Namespaces: []string{"canary"}},
	}).PromptLines()
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"Read", "payment", "canary",
		"write", "create", "update", "delete",
		"pods", "exec", "attach",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("prompt lines missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "profile") {
		t.Errorf("prompt lines must not mention profiles:\n%s", joined)
	}
}

func TestActionsForClusterAdmin(t *testing.T) {
	lines := ActionsFor([]GrantContext{{Group: "admins", Profile: "cluster-admin", Namespaces: []string{"*"}}}).PromptLines()
	if len(lines) != 1 {
		t.Fatalf("cluster-admin lines = %d, want 1: %v", len(lines), lines)
	}
	if !strings.Contains(lines[0], "Full access") {
		t.Fatalf("cluster-admin line = %q", lines[0])
	}
}

func TestActionsForReadOnlyHasNoWriteOrExec(t *testing.T) {
	lines := ActionsFor([]GrantContext{{Group: "dev", Profile: "read", Namespaces: []string{"payment"}}}).PromptLines()
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Read") {
		t.Fatalf("read grant missing read line:\n%s", joined)
	}
	for _, absent := range []string{"create", "exec", "attach", "patch"} {
		if strings.Contains(joined, absent) {
			t.Errorf("read-only lines mention %q:\n%s", absent, joined)
		}
	}
}

func TestActionsForWildcardReadsAll(t *testing.T) {
	lines := ActionsFor([]GrantContext{{Group: "ops", Profile: "execute", Namespaces: []string{"*"}}}).PromptLines()
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "all namespaces") {
		t.Fatalf("wildcard grant should say all namespaces:\n%s", joined)
	}
	if strings.Contains(joined, "*") {
		t.Fatalf("wildcard grant should not print the * placeholder:\n%s", joined)
	}
}

func TestActionsForEmpty(t *testing.T) {
	if lines := ActionsFor(nil).PromptLines(); len(lines) != 0 {
		t.Fatalf("no grants lines = %v, want none", lines)
	}
}

func TestActionsForSecretLineDoesNotSayNamesOnly(t *testing.T) {
	lines := ActionsFor([]GrantContext{{Group: "dev", Profile: "write", Namespaces: []string{"app"}}}).PromptLines()
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Secrets") {
		t.Fatalf("write grant missing the Secrets line:\n%s", joined)
	}
	if strings.Contains(joined, "names only") {
		t.Fatalf("write can get Secret values (withheld from the model); do not say names only:\n%s", joined)
	}
}
