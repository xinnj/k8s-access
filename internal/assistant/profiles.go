package assistant

import (
	"sort"
	"strings"
)

// ProfileCapabilities is what one access profile permits at the Kubernetes permission
// level. It mirrors the profile ClusterRole rules in internal/bootstrap/rules.go, which
// stay the source of truth: a rules change must be reflected here and is caught by
// TestProfileCapabilitiesMatchBootstrapRules.
type ProfileCapabilities struct {
	CanRead        bool // get/list/watch
	CanWrite       bool // create/update/patch/delete
	CanExec        bool // pods/exec and pods/attach
	CanListSecrets bool // list Secrets (no get)
	ClusterAdmin   bool // all resources and verbs, all namespaces
}

// CapabilitiesOf maps a profile name to its Kubernetes capabilities. An unknown profile
// has no capabilities.
func CapabilitiesOf(profile string) ProfileCapabilities {
	switch strings.TrimSpace(profile) {
	case "read":
		return ProfileCapabilities{CanRead: true}
	case "write":
		return ProfileCapabilities{CanRead: true, CanWrite: true, CanListSecrets: true}
	case "execute":
		return ProfileCapabilities{CanRead: true, CanExec: true, CanListSecrets: true}
	case "cluster-admin":
		return ProfileCapabilities{CanRead: true, CanWrite: true, CanExec: true, CanListSecrets: true, ClusterAdmin: true}
	default:
		return ProfileCapabilities{}
	}
}

// GrantActions collapses a user's grants on one cluster into what they may do, using
// Kubernetes capability terms rather than profile names. The prompt shows these lines;
// the model never needs the profile concept.
type GrantActions struct {
	ReadNamespaces    []string // sorted namespace names; empty means none
	ReadAll           bool
	WriteNamespaces   []string
	WriteAll          bool
	ExecNamespaces    []string // exec/attach
	ExecAll           bool
	ListSecretsAll    bool // any grant that can list Secrets in every namespace
	ListSecretsScoped []string
	ClusterAdmin      bool
}

// ActionsFor collapses grants into GrantActions. A namespace list containing "*" or a
// cluster-admin grant means all namespaces.
func ActionsFor(grants []GrantContext) GrantActions {
	var actions GrantActions
	read := map[string]bool{}
	write := map[string]bool{}
	exec := map[string]bool{}
	secrets := map[string]bool{}
	add := func(set map[string]bool, namespaces []string) bool {
		all := false
		for _, ns := range namespaces {
			ns = strings.TrimSpace(ns)
			if ns == "" {
				continue
			}
			if ns == "*" {
				all = true
				continue
			}
			set[ns] = true
		}
		return all
	}
	for _, grant := range grants {
		cap := CapabilitiesOf(grant.Profile)
		if cap.ClusterAdmin {
			actions.ClusterAdmin = true
			return actions
		}
		if cap.CanRead {
			if add(read, grant.Namespaces) {
				actions.ReadAll = true
			}
		}
		if cap.CanWrite {
			if add(write, grant.Namespaces) {
				actions.WriteAll = true
			}
		}
		if cap.CanExec {
			if add(exec, grant.Namespaces) {
				actions.ExecAll = true
			}
		}
		if cap.CanListSecrets {
			if add(secrets, grant.Namespaces) {
				actions.ListSecretsAll = true
			}
		}
	}
	actions.ReadNamespaces = sortedKeys(read)
	actions.WriteNamespaces = sortedKeys(write)
	actions.ExecNamespaces = sortedKeys(exec)
	actions.ListSecretsScoped = sortedKeys(secrets)
	return actions
}

func sortedKeys(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// PromptLines renders the actions as 1-4 short lines for the system prompt. Only lines
// that apply are written; profile names never appear.
func (a GrantActions) PromptLines() []string {
	if a.ClusterAdmin {
		return []string{"- Full access to the cluster (all resources, verbs and namespaces)"}
	}
	var lines []string
	if scope := namespaceScope(a.ReadAll, a.ReadNamespaces); scope != "" {
		lines = append(lines, "- Read (get, list, watch) in "+scope)
	}
	if scope := namespaceScope(a.WriteAll, a.WriteNamespaces); scope != "" {
		lines = append(lines, "- Read and write (create, update, patch, delete) in "+scope)
	}
	if scope := namespaceScope(a.ExecAll, a.ExecNamespaces); scope != "" {
		lines = append(lines, "- Run commands inside pods (exec, attach) in "+scope+"; each one waits for the user's approval")
	}
	if a.ListSecretsAll {
		lines = append(lines, "- Read or list Secrets (their values are never shown to you)")
	} else if len(a.ListSecretsScoped) > 0 {
		lines = append(lines, "- Read or list Secrets (their values are never shown to you) in namespaces: "+strings.Join(a.ListSecretsScoped, ", "))
	}
	return lines
}

// namespaceScope renders "all namespaces" or "namespaces: a, b"; empty when the action
// is not granted anywhere.
func namespaceScope(all bool, namespaces []string) string {
	if all {
		return "all namespaces"
	}
	if len(namespaces) == 0 {
		return ""
	}
	return "namespaces: " + strings.Join(namespaces, ", ")
}
