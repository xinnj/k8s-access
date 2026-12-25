package assistant

import (
	"path"
	"strconv"
	"strings"
)

// MCPSimilarityKey identifies one MCP server + tool pair for the allow-similar rule.
func MCPSimilarityKey(server, tool string) string {
	return "mcp|" + server + "|" + tool
}

// commandSimilarityKey identifies "the same kind of action" for the allow-similar
// confirmation rule: same tool, verb, resource and namespace. args is the argument list
// after the tool name, verbIndex the index of the verb in args.
func commandSimilarityKey(tool string, args []string, verbIndex int) string {
	verb := strings.ToLower(args[verbIndex])
	rest := args[verbIndex+1:]
	if tool == "kubectl" {
		if sub := similaritySubcommand(verb, rest); sub != "" {
			verb = verb + " " + sub
		}
	}
	return "cmd:" + tool + "|" + verb + "|" + similarityResource(tool, verb, rest) + "|" + similarityNamespace(args)
}

// similaritySubcommand returns the command-changing subcommand for the verbs that need
// it in the key: rollout <sub>, auth <sub>, set <sub>. Empty for other verbs.
func similaritySubcommand(verb string, rest []string) string {
	switch verb {
	case "rollout", "auth", "set":
	default:
		return ""
	}
	positionals := similarityPositionals(rest)
	if len(positionals) == 0 {
		return ""
	}
	return strings.ToLower(positionals[0])
}

// similarityNamespace reads the target namespace from the flags before --: the last
// -n/--namespace wins (in every pflag spelling), -A/--all-namespaces is "*", and
// kubectl/helm's default namespace "default" applies when the flag is absent.
func similarityNamespace(args []string) string {
	namespace := "default"
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		switch {
		case arg == "-A" || arg == "--all-namespaces":
			return "*"
		case strings.HasPrefix(arg, "--all-namespaces="):
			if all, err := strconv.ParseBool(strings.TrimPrefix(arg, "--all-namespaces=")); err == nil && all {
				return "*"
			}
		case strings.HasPrefix(arg, "-A="):
			if all, err := strconv.ParseBool(strings.TrimPrefix(arg, "-A=")); err == nil && all {
				return "*"
			}
		case arg == "-n" || arg == "--namespace":
			if i+1 < len(args) {
				i++
				namespace = args[i]
			}
		case strings.HasPrefix(arg, "--namespace="):
			namespace = strings.TrimPrefix(arg, "--namespace=")
		case strings.HasPrefix(arg, "-n="):
			namespace = strings.TrimPrefix(arg, "-n=")
		case strings.HasPrefix(arg, "-n") && len(arg) > 2 && !strings.HasPrefix(arg, "--"):
			namespace = arg[2:]
		}
	}
	return namespace
}

// similarityPositionals returns the non-flag tokens after the verb, before --, skipping
// a flag's separate value when the flag takes one.
func similarityPositionals(rest []string) []string {
	var out []string
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			if !strings.Contains(arg, "=") && flagTakesValue(arg) {
				i++
			}
			continue
		}
		out = append(out, arg)
	}
	return out
}

// similarityResource extracts the resource part of the key. helm uses the release name;
// kubectl exec/attach keeps the full target (execing another pod is not similar); other
// kubectl verbs use the first known resource kind, then a -f filename, then the first
// positional token.
func similarityResource(tool, verb string, rest []string) string {
	positionals := similarityPositionals(rest)
	if tool == "helm" {
		if len(positionals) == 0 {
			return ""
		}
		return strings.ToLower(positionals[0])
	}
	if verb == "exec" || verb == "attach" {
		if len(positionals) == 0 {
			return ""
		}
		return strings.ToLower(positionals[0])
	}
	for _, token := range positionals {
		if kind, ok := kindAliases[strings.ToLower(resourceKindToken(token))]; ok {
			return kind
		}
	}
	if file := similarityFilename(rest); file != "" {
		return "file:" + path.Clean(file)
	}
	if len(positionals) == 0 {
		return ""
	}
	return strings.ToLower(resourceKindToken(positionals[0]))
}

// resourceKindToken strips a NAME suffix from TYPE/NAME.
func resourceKindToken(token string) string {
	if index := strings.Index(token, "/"); index > 0 {
		return token[:index]
	}
	return token
}

// similarityFilename returns the last -f/--filename value in rest, in every pflag form.
func similarityFilename(rest []string) string {
	value := ""
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if arg == "--" {
			break
		}
		switch {
		case arg == "-f" || arg == "--filename":
			if i+1 < len(rest) {
				i++
				value = rest[i]
			}
		case strings.HasPrefix(arg, "--filename="):
			value = strings.TrimPrefix(arg, "--filename=")
		case strings.HasPrefix(arg, "-f="):
			value = strings.TrimPrefix(arg, "-f=")
		case strings.HasPrefix(arg, "-f") && len(arg) > 2 && !strings.HasPrefix(arg, "--"):
			value = arg[2:]
		}
	}
	return value
}

// kindAliases maps the resource spellings kubectl accepts to one canonical kind, so
// "pod", "pods" and "po" compare equal.
var kindAliases = map[string]string{
	"pod": "pod", "pods": "pod", "po": "pod",
	"deployment": "deployment", "deployments": "deployment", "deploy": "deployment",
	"statefulset": "statefulset", "statefulsets": "statefulset", "sts": "statefulset",
	"daemonset": "daemonset", "daemonsets": "daemonset", "ds": "daemonset",
	"replicaset": "replicaset", "replicasets": "replicaset", "rs": "replicaset",
	"replicationcontroller": "replicationcontroller", "replicationcontrollers": "replicationcontroller", "rc": "replicationcontroller",
	"job": "job", "jobs": "job",
	"cronjob": "cronjob", "cronjobs": "cronjob", "cj": "cronjob",
	"service": "service", "services": "service", "svc": "service",
	"configmap": "configmap", "configmaps": "configmap", "cm": "configmap",
	"secret": "secret", "secrets": "secret",
	"namespace": "namespace", "namespaces": "namespace", "ns": "namespace",
	"node": "node", "nodes": "node", "no": "node",
	"ingress": "ingress", "ingresses": "ingress", "ing": "ingress",
	"serviceaccount": "serviceaccount", "serviceaccounts": "serviceaccount", "sa": "serviceaccount",
	"persistentvolumeclaim": "persistentvolumeclaim", "persistentvolumeclaims": "persistentvolumeclaim", "pvc": "persistentvolumeclaim",
	"persistentvolume": "persistentvolume", "persistentvolumes": "persistentvolume", "pv": "persistentvolume",
	"horizontalpodautoscaler": "horizontalpodautoscaler", "horizontalpodautoscalers": "horizontalpodautoscaler", "hpa": "horizontalpodautoscaler",
	"poddisruptionbudget": "poddisruptionbudget", "poddisruptionbudgets": "poddisruptionbudget", "pdb": "poddisruptionbudget",
	"networkpolicy": "networkpolicy", "networkpolicies": "networkpolicy", "netpol": "networkpolicy",
	"endpoint": "endpoint", "endpoints": "endpoint", "ep": "endpoint",
	"event": "event", "events": "event", "ev": "event",
	"role": "role", "roles": "role",
	"rolebinding": "rolebinding", "rolebindings": "rolebinding",
	"clusterrole": "clusterrole", "clusterroles": "clusterrole",
	"clusterrolebinding": "clusterrolebinding", "clusterrolebindings": "clusterrolebinding",
	"storageclass": "storageclass", "storageclasses": "storageclass", "sc": "storageclass",
	"customresourcedefinition": "customresourcedefinition", "customresourcedefinitions": "customresourcedefinition", "crd": "customresourcedefinition",
	"resourcequota": "resourcequota", "resourcequotas": "resourcequota",
	"limitrange": "limitrange", "limitranges": "limitrange",
}
