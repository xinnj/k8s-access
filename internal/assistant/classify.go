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
	// Follow is true when the command streams (logs -f, get -w). Follow commands are
	// display-only and use the long timeout, so detection must accept every pflag form.
	Follow bool
	// SimilarityKey identifies similar mutations for the allow-similar rule: same tool,
	// verb, resource and namespace. Empty for read-only commands and uncertain parses.
	SimilarityKey string
}

// classificationName is the stored name for a verdict kind; the client draws a live card
// from command_started before the stored tool run exists.
func classificationName(kind Kind) string {
	if kind == KindMutation {
		return "mutation"
	}
	return "read_only"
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

// kubectlMutating and helmMutating name the verbs the console knows change the cluster.
// A verb in neither list is still a mutation (it asks for confirmation) but says
// "unknown verb" so the card does not call a known mutation unknown.
var kubectlMutating = map[string]bool{
	"apply": true, "create": true, "delete": true, "patch": true, "replace": true,
	"scale": true, "label": true, "annotate": true, "set": true,
}

var helmMutating = map[string]bool{
	"install": true, "upgrade": true, "uninstall": true, "rollback": true, "test": true,
}

// mutationReason is the card's short reason for a known mutating verb.
const mutationReason = "changes the cluster"

// helmTemplateForbiddenFlags would let a read-only-classified template change the
// cluster or run another binary: server-side apply writes, --post-renderer executes
// an arbitrary path, and --output-dir writes files. Helm defaults --server-side to
// true, so it is rejected whenever it appears.
var helmTemplateForbiddenFlags = []string{
	"--post-renderer", "--post-renderer-args", "--server-side", "--force-conflicts",
	"--force-replace", "--output-dir",
}

// rejectedCommands are refused outright. exec/attach/edit/cp/port-forward need a
// terminal or a byte stream; config rewrites local identity state. exec and attach
// are conditionally allowed by CommandPolicy.AllowPodExec; the rest are always refused.
var rejectedCommands = map[string]bool{
	"edit": true, "cp": true, "port-forward": true, "config": true,
}

// podExecVerbs are the verbs CommandPolicy.AllowPodExec can unlock.
var podExecVerbs = map[string]string{
	"exec":   "runs a command inside a pod",
	"attach": "attaches to a running container",
}

// CommandPolicy narrows what a caller may run, on top of the built-in safety rules.
// The zero value keeps the default behavior: every console-unsafe verb is rejected.
type CommandPolicy struct {
	// AllowPodExec unlocks non-interactive kubectl exec and attach for the LLM path.
	// The caller computes it from the user's grants on the conversation's cluster: an
	// execute or cluster-admin grant includes pods/exec and pods/attach.
	AllowPodExec bool
}

// ParseCommand validates and classifies a command line. The returned error is one of
// ErrShellSyntax, ErrRejectedFlag or ErrRejectedCommand. A parse error is a rejection
// and the caller must not execute the command.
func ParseCommand(command string) (*ParsedCommand, error) {
	return ParseCommandWithPolicy(command, CommandPolicy{})
}

// ParseCommandWithPolicy is ParseCommand with the caller's grant-derived policy. The
// policy only widens the verb gate; shell, flag and identity checks are unchanged.
func ParseCommandWithPolicy(command string, policy CommandPolicy) (*ParsedCommand, error) {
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

	verbIndex, certain := locateVerb(args)
	if verbIndex < 0 {
		return nil, fmt.Errorf("%w: missing verb", ErrRejectedCommand)
	}
	verb := args[verbIndex]
	if rejectedCommands[verb] {
		return nil, fmt.Errorf("%w: %q", ErrRejectedCommand, verb)
	}
	if reason, ok := podExecVerbs[verb]; ok {
		if !policy.AllowPodExec {
			return nil, fmt.Errorf("%w: %q", ErrRejectedCommand, verb)
		}
		if tool != "kubectl" {
			return nil, fmt.Errorf("%w: %q", ErrRejectedCommand, verb)
		}
		if hasInteractiveFlag(args[verbIndex+1:]) {
			return nil, fmt.Errorf("%w: interactive %s is not available", ErrRejectedCommand, verb)
		}
		return &ParsedCommand{
			Tool: tool, Args: args,
			Verdict:       Verdict{Kind: KindMutation, Reason: reason},
			SimilarityKey: commandSimilarityKey(tool, args, verbIndex),
		}, nil
	}

	var verdict Verdict
	if !certain {
		// An unrecognised option before the verb may consume the next token as its value,
		// so that token is not certainly the verb. Guessing wrong could classify a
		// mutation as read-only; ask instead.
		verdict = Verdict{Kind: KindMutation, Reason: "unrecognised option before the command"}
	} else {
		switch tool {
		case "kubectl":
			verdict = kubectlVerdict(verb, args[verbIndex+1:])
		case "helm":
			var err error
			verdict, err = helmVerdict(verb, args[verbIndex+1:])
			if err != nil {
				return nil, err
			}
		}
	}
	return &ParsedCommand{Tool: tool, Args: args, Verdict: verdict, Follow: detectFollow(args), SimilarityKey: similarityKeyFor(verdict, certain, tool, args, verbIndex)}, nil
}

// similarityKeyFor returns the similarity key only for a certainly parsed mutation; a
// read-only command or an uncertain parse has no key, so no rule can match it.
func similarityKeyFor(verdict Verdict, certain bool, tool string, args []string, verbIndex int) string {
	if !certain || verdict.Kind != KindMutation {
		return ""
	}
	return commandSimilarityKey(tool, args, verbIndex)
}

// hasInteractiveFlag reports whether -i/--stdin or -t/--tty appears in the verb's
// arguments (pflag shorthand forms included). The executor never supplies stdin or a
// terminal, so exec/attach with either flag cannot work and is rejected up front.
func hasInteractiveFlag(rest []string) bool {
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--") {
			name := arg[2:]
			if index := strings.Index(name, "="); index >= 0 {
				name = name[:index]
			}
			if name == "stdin" || name == "tty" {
				return true
			}
			// Some long flags take a separate value: skip it so a value that happens to
			// follow cannot be read as another flag.
			if !strings.Contains(arg, "=") && (flagTakesValue(arg) || name == "filename") {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			// A shorthand that takes a value (exec/attach: -c container, -f filename)
			// consumes the rest of the token as its value, so stop scanning it.
			for _, char := range arg[1:] {
				if char == 'c' || char == 'f' {
					break
				}
				if char == 'i' || char == 't' {
					return true
				}
			}
		}
	}
	return false
}

// globalFlags are the flags kubectl and helm accept before the verb, mapped to whether
// the flag takes a separate value that must be skipped when searching for the verb.
// The list is deliberately narrow: a flag is only skipped when it cannot change the
// identity or the server, because skipping one of those could turn an approval-worthy
// command into a direct read. Identity flags are rejected earlier as forbidden anyway.
var globalFlags = map[string]bool{
	"-n": true, "--namespace": true,
	"-v": true, "--v": true, "--vmodule": true,
	"--cache-dir": true, "--request-timeout": true, "--tls-server-name": true,
	"--alsologtostderr": false, "--logtostderr": false, "--one-output": false,
	"--disable-compression": false, "--match-server-version": false,
	"--skip-headers": false, "--skip-log-headers": false, "--warnings-as-errors": false,
	"--help": false, "-h": false,
	"--debug": false, "--burst-limit": true, "--qps": true,
	"--registry-config": true, "--repository-cache": true, "--repository-config": true,
}

// locateVerb returns the index of the verb, skipping global flags that may appear before
// it: kubectl and helm both accept `kubectl -n my logs ...`. ok is false when an
// unrecognised flag comes first, because it may consume the next token as its value.
func locateVerb(args []string) (index int, ok bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return i + 1, true
			}
			return -1, true
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			return i, true
		}
		name := arg
		if equals := strings.Index(name, "="); equals >= 0 {
			name = name[:equals]
		}
		takesValue, known := globalFlags[name]
		if !known {
			// pflag also accepts a short flag with its value attached: -nmy, -v6.
			if len(name) > 2 && name[1] != '-' {
				if attached, found := globalFlags[name[:2]]; found && attached {
					continue
				}
			}
			return i, false
		}
		if takesValue && name == arg {
			i++
		}
	}
	return -1, true
}

// detectFollow recognizes -f/--follow (logs) and -w/--watch/--watch-only (get) in the
// forms pflag accepts: a bare flag, --flag=value, and combined shorthands such as -fc.
func detectFollow(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if strings.HasPrefix(arg, "--") {
			name := arg[2:]
			if index := strings.Index(name, "="); index >= 0 {
				name = name[:index]
			}
			if name == "follow" || name == "watch" || name == "watch-only" {
				return true
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			for _, char := range arg[1:] {
				if char == 'f' || char == 'w' {
					return true
				}
			}
		}
	}
	return false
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
		if kubectlMutating[verb] {
			return Verdict{Kind: KindMutation, Reason: mutationReason}
		}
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
	if verb == "template" {
		for _, arg := range rest {
			for _, flag := range helmTemplateForbiddenFlags {
				if arg == flag || strings.HasPrefix(arg, flag+"=") {
					return Verdict{}, fmt.Errorf("%w: %q", ErrRejectedFlag, arg)
				}
			}
			// --dry-run=server validates against the cluster; only client-side is local.
			if arg == "--dry-run=server" || arg == "--dry-run server" {
				return Verdict{}, fmt.Errorf("%w: %q", ErrRejectedFlag, arg)
			}
		}
	}
	if verb == "get" {
		if len(rest) > 0 && rest[0] == "values" {
			return Verdict{Kind: KindReadOnly, Sensitive: true, Reason: "reads Helm values"}, nil
		}
		return Verdict{}, fmt.Errorf("%w: helm get %s", ErrRejectedCommand, strings.Join(rest, " "))
	}
	if verb == "show" {
		// helm show values/all prints chart values, which may hold credentials.
		for _, arg := range rest {
			if arg == "values" || arg == "all" {
				return Verdict{Kind: KindReadOnly, Sensitive: true, Reason: "reads Helm values"}, nil
			}
		}
	}
	if !helmReadOnly[verb] {
		if helmMutating[verb] {
			return Verdict{Kind: KindMutation, Reason: mutationReason}, nil
		}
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

// resourceIsSecret reports whether the first non-flag token names Secrets. kubectl
// accepts the fully qualified form (secrets.v1.) and the short name "sec", and several
// flags take a separate value, so the flags are parsed with a table rather than guessed.
func resourceIsSecret(rest []string) bool {
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if strings.HasPrefix(arg, "-") {
			if !strings.Contains(arg, "=") && flagTakesValue(arg) {
				i++
			}
			continue
		}
		resource := arg
		if index := strings.Index(resource, "/"); index > 0 {
			resource = resource[:index]
		}
		for _, part := range strings.Split(resource, ",") {
			if isSecretResource(part) {
				return true
			}
		}
		return false
	}
	return false
}

// isSecretResource matches the spellings kubectl resolves to the Secret kind.
func isSecretResource(name string) bool {
	base := name
	for {
		trimmed := strings.TrimRight(base, ".")
		if index := strings.LastIndex(trimmed, "."); index >= 0 {
			base = trimmed[:index]
			continue
		}
		base = trimmed
		break
	}
	switch base {
	case "secret", "secrets", "sec":
		return true
	}
	return false
}

func flagTakesValue(flag string) bool {
	switch flag {
	case "-n", "--namespace", "-l", "--selector", "-o", "--output", "-c", "--container",
		"--since", "--tail", "--field-selector", "--context", "--kubeconfig",
		"--sort-by", "--template", "--subresource", "--chunk-size", "--wait-for",
		"--for", "--timeout", "--grace-period", "--limit-bytes", "--pod-running-timeout",
		"--max-log-requests", "--revision", "--version":
		return true
	case "-f", "--filename", "-p", "--patch", "--type", "--replicas", "-k", "--kustomize",
		"--image", "--from-literal", "--from-file", "--from-env-file", "--overrides",
		"--cascade", "--resource-version", "--current-replicas", "--field-manager",
		"--dry-run", "--image-pull-policy", "--restart", "--port", "--target-port",
		"--protocol", "--node-port", "--to-revision":
		return true
	case "--set", "--set-string", "--set-file", "--values", "--description", "--history-max",
		"--ca-file", "--cert-file", "--key-file", "--keyring", "--post-renderer",
		"--post-renderer-args", "--api-versions", "--kube-version", "--registry-config",
		"--repository-cache", "--repository-config",
		"--request-timeout", "-v", "--v", "--vmodule", "--cache-dir", "--tls-server-name",
		"--burst-limit", "--qps":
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
