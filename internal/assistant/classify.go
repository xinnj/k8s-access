package assistant

import (
	"errors"
	"fmt"
	"strings"
)

// Kind classifies a command's effect on the cluster.
type Kind int

const (
	KindReadOnly Kind = iota
	KindMutation
)

var (
	ErrShellSyntax     = errors.New("shell syntax is not allowed")
	ErrRejectedFlag    = errors.New("flag is not allowed")
	ErrRejectedCommand = errors.New("command is not allowed")
)

// Verdict is the classifier's decision for one command.
type Verdict struct {
	Kind      Kind
	Sensitive bool // output contains Secret material; never sent to the model
	Reason    string
}

// ParsedCommand is a validated argv.
type ParsedCommand struct {
	Tool    string
	Args    []string
	Verdict Verdict
}

// forbiddenFlags may not appear anywhere in the argv: they would let the command act as
// a different identity or reach a different server than the chat token allows.
var forbiddenFlags = []string{
	"--kubeconfig", "--server", "-s", "--token", "--as", "--as-group", "--username",
	"--user", "--password", "--context", "--cluster", "--certificate-authority",
	"--insecure-skip-tls-verify", "--kube-",
}

var kubectlReadOnly = map[string]bool{
	"get": true, "describe": true, "logs": true, "events": true, "top": true,
	"explain": true, "api-resources": true, "version": true, "cluster-info": true,
	"can-i": true, "wait": true, "diff": true,
}

var helmReadOnly = map[string]bool{
	"list": true, "status": true, "history": true, "show": true, "version": true,
	"template": true, "lint": true, "search": true, "dependency": true,
}

// rejectedCommands are refused outright. exec/attach/edit/cp/port-forward need a
// terminal or a byte stream; config rewrites local identity state.
var rejectedCommands = map[string]bool{
	"exec": true, "attach": true, "edit": true, "cp": true, "port-forward": true,
	"config": true,
}

// ParseCommand validates and classifies a command line. The returned error is one of
// ErrShellSyntax, ErrRejectedFlag or ErrRejectedCommand. A parse error is a rejection
// and the caller must not execute the command.
func ParseCommand(command string) (*ParsedCommand, error) {
	if containsShellSyntax(command) {
		return nil, ErrShellSyntax
	}
	tokens, err := tokenize(command)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, fmt.Errorf("%w: empty command", ErrRejectedCommand)
	}

	tool := tokens[0]
	args := tokens[1:]
	if tool != "kubectl" && tool != "helm" {
		return nil, fmt.Errorf("%w: %q", ErrRejectedCommand, tool)
	}
	for _, arg := range args {
		if isForbiddenFlag(arg) {
			return nil, fmt.Errorf("%w: %q", ErrRejectedFlag, arg)
		}
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("%w: missing verb", ErrRejectedCommand)
	}

	verb := args[0]
	if rejectedCommands[verb] {
		return nil, fmt.Errorf("%w: %q", ErrRejectedCommand, verb)
	}

	var verdict Verdict
	switch tool {
	case "kubectl":
		verdict = kubectlVerdict(verb, args[1:])
	case "helm":
		var err error
		verdict, err = helmVerdict(verb, args[1:])
		if err != nil {
			return nil, err
		}
	}
	return &ParsedCommand{Tool: tool, Args: args, Verdict: verdict}, nil
}

// containsShellSyntax reports whether the raw string uses metacharacters. Quote-aware
// tokenization runs only after this check, so a quoted metacharacter is still rejected:
// the safer default.
func containsShellSyntax(command string) bool {
	for _, char := range command {
		switch char {
		case '|', '&', ';', '>', '<', '`', '$', '(', ')', '\\', '\n', '\r':
			return true
		}
	}
	return false
}

func isForbiddenFlag(arg string) bool {
	for _, flag := range forbiddenFlags {
		if arg == flag || strings.HasPrefix(arg, flag+"=") {
			return true
		}
		if strings.HasSuffix(flag, "-") && strings.HasPrefix(arg, flag) {
			return true
		}
	}
	// kubectl uses pflag, which accepts a concatenated shorthand value: -shttps://host.
	// A bare "-s" or "-s=..." is already covered above.
	if strings.HasPrefix(arg, "-s") && !strings.HasPrefix(arg, "--") {
		return true
	}
	return false
}

func kubectlVerdict(verb string, rest []string) Verdict {
	if verb == "rollout" {
		if len(rest) == 0 {
			return Verdict{Kind: KindMutation, Reason: "rollout without a subcommand"}
		}
		switch rest[0] {
		case "status", "history":
			return Verdict{Kind: KindReadOnly, Reason: "read-only rollout subcommand"}
		default:
			return Verdict{Kind: KindMutation, Reason: "mutating rollout subcommand"}
		}
	}
	if verb == "auth" {
		if len(rest) > 0 && (rest[0] == "can-i" || rest[0] == "whoami") {
			return Verdict{Kind: KindReadOnly, Reason: "read-only auth subcommand"}
		}
		return Verdict{Kind: KindMutation, Reason: "mutating auth subcommand"}
	}
	if !kubectlReadOnly[verb] {
		return Verdict{Kind: KindMutation, Reason: "unknown verb"}
	}
	if verb == "get" && rawPathMayReadSecrets(rest) {
		return Verdict{Kind: KindReadOnly, Sensitive: true, Reason: "raw API read"}
	}
	if (verb == "get" || verb == "describe") && resourceIsSecret(rest) {
		return Verdict{Kind: KindReadOnly, Sensitive: true, Reason: "reads Secret data"}
	}
	return Verdict{Kind: KindReadOnly}
}

func helmVerdict(verb string, rest []string) (Verdict, error) {
	if verb == "get" {
		if len(rest) > 0 && rest[0] == "values" {
			return Verdict{Kind: KindReadOnly, Sensitive: true, Reason: "reads Helm values"}, nil
		}
		return Verdict{}, fmt.Errorf("%w: helm get %s", ErrRejectedCommand, strings.Join(rest, " "))
	}
	if !helmReadOnly[verb] {
		return Verdict{Kind: KindMutation, Reason: "unknown verb"}, nil
	}
	return Verdict{Kind: KindReadOnly}, nil
}

// rawPathMayReadSecrets reports whether the argv uses --raw. A raw path can address any
// resource, including Secrets, so raw reads are always sensitive.
func rawPathMayReadSecrets(rest []string) bool {
	for i, arg := range rest {
		if arg == "--raw" {
			return true
		}
		if strings.HasPrefix(arg, "--raw=") {
			return true
		}
		if arg == "raw" && i == 0 {
			return true
		}
	}
	return false
}

// resourceIsSecret reports whether the first non-flag token names Secrets.
func resourceIsSecret(rest []string) bool {
	skipNext := false
	for _, arg := range rest {
		if skipNext {
			skipNext = false
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if !strings.Contains(arg, "=") && flagTakesValue(arg) {
				skipNext = true
			}
			continue
		}
		resource := arg
		if i := strings.Index(resource, "/"); i > 0 {
			resource = resource[:i]
		}
		for _, part := range strings.Split(resource, ",") {
			if part == "secret" || part == "secrets" {
				return true
			}
		}
		return false
	}
	return false
}

func flagTakesValue(flag string) bool {
	switch flag {
	case "-n", "--namespace", "-l", "--selector", "-o", "--output", "-c", "--container",
		"--since", "--tail", "--field-selector", "--context", "--kubeconfig":
		return true
	}
	return false
}

// tokenize splits a command line into words, honouring single quotes, double quotes and
// backslash escapes. It never expands variables or globs.
func tokenize(command string) ([]string, error) {
	var (
		tokens  []string
		current strings.Builder
		quote   rune
		started bool
	)
	for _, char := range command {
		switch {
		case char == '\'' && quote == 0:
			quote = '\''
			started = true
		case char == '"' && quote == 0:
			quote = '"'
			started = true
		case char == quote:
			quote = 0
		case (char == ' ' || char == '\t') && quote == 0:
			if started {
				tokens = append(tokens, current.String())
				current.Reset()
				started = false
			}
		default:
			current.WriteRune(char)
			started = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("%w: unterminated quote", ErrShellSyntax)
	}
	if started {
		tokens = append(tokens, current.String())
	}
	return tokens, nil
}
