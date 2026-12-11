package bootstrap

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	resultPrefix = "K8S_ACCESS_RESULT_BEGIN:"
	resultSuffix = ":K8S_ACCESS_RESULT_END"

	scriptVersion = "k8s-access-bootstrap-v3"
)

var (
	clusterNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	resultPattern      = regexp.MustCompile(`K8S_ACCESS_RESULT_BEGIN:([A-Za-z0-9+/=]+):K8S_ACCESS_RESULT_END`)
	scriptHashPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Script is a generated bootstrap script and the hash embedded in its result.
type Script struct {
	Content string
	Hash    string
}

// Result is the parsed terminal result from a bootstrap run.
type Result struct {
	ClusterName       string
	CAPEM             string
	ProvisionerToken  string
	ImpersonatorToken string
	ScriptHash        string
}

// GenerateScript builds the paste-and-run bootstrap script for a cluster.
func GenerateScript(clusterName string) (Script, error) {
	if err := ValidateClusterName(clusterName); err != nil {
		return Script{}, err
	}
	core, reader, err := manifestParts()
	if err != nil {
		return Script{}, err
	}
	manifests := core + "---\n" + reader

	hash := scriptHash(clusterName, manifests)

	content := fmt.Sprintf(`#!/bin/sh
set -eu

CLUSTER='%s'
SCRIPT_SHA256='%s'

echo "Applying k8s-access bootstrap for ${CLUSTER}..." >&2

kubectl apply -f - >&2 <<'K8S_ACCESS_MANIFEST'
%sK8S_ACCESS_MANIFEST

if kubectl get namespace %s >/dev/null 2>&1; then
kubectl apply -f - >&2 <<'K8S_ACCESS_LOG_READER'
%sK8S_ACCESS_LOG_READER
fi

i=0
while [ "$i" -lt 60 ]; do
  PROVISIONER_TOKEN=$(kubectl -n kube-system get secret %s -o jsonpath='{.data.token}' 2>/dev/null || true)
  IMPERSONATOR_TOKEN=$(kubectl -n kube-system get secret %s -o jsonpath='{.data.token}' 2>/dev/null || true)
  if [ -n "${PROVISIONER_TOKEN}" ] && [ -n "${IMPERSONATOR_TOKEN}" ]; then
    break
  fi
  i=$((i + 1))
  sleep 2
done

if [ -z "${PROVISIONER_TOKEN}" ] || [ -z "${IMPERSONATOR_TOKEN}" ]; then
  echo "ERROR: service account token Secrets were not populated" >&2
  exit 1
fi

CA_PEM=$(kubectl -n kube-system get configmap kube-root-ca.crt -o jsonpath='{.data.ca\.crt}')
if [ -z "${CA_PEM}" ]; then
  echo "ERROR: kube-root-ca.crt is empty" >&2
  exit 1
fi

CA_B64=$(printf '%%s' "${CA_PEM}" | base64 | tr -d '\n')
RESULT_TEXT=$(printf '%%s\n%%s\n%%s\n%%s\n%%s\n' "${CLUSTER}" "${CA_B64}" "${PROVISIONER_TOKEN}" "${IMPERSONATOR_TOKEN}" "${SCRIPT_SHA256}")
RESULT_B64=$(printf '%%s' "${RESULT_TEXT}" | base64 | tr -d '\n')

echo -e "\n##### Copy the entire line below and paste it into the k8s-access Bootstrap dialog:" >&2
printf '%s%%s%s\n' "${RESULT_B64}"
`, clusterName, hash, core, LogReaderNamespace, reader, ProvisionerTokenSecret, ImpersonatorTokenSecret, resultPrefix, resultSuffix)

	return Script{Content: content, Hash: hash}, nil
}

// GenerateRotateScript builds a paste-and-run script that replaces both service
// accounts, invalidating the old tokens, and prints a fresh bootstrap result.
func GenerateRotateScript(clusterName string) (Script, error) {
	if err := ValidateClusterName(clusterName); err != nil {
		return Script{}, err
	}
	core, reader, err := manifestParts()
	if err != nil {
		return Script{}, err
	}
	hash := scriptHash(clusterName, core+"---\n"+reader)

	content := fmt.Sprintf(`#!/bin/sh
set -eu

CLUSTER='%s'
SCRIPT_SHA256='%s'

echo "Rotating k8s-access credentials for ${CLUSTER}..." >&2
echo "The old credentials stop working until the new result is validated." >&2

kubectl -n kube-system delete serviceaccount %s %s --ignore-not-found >&2
kubectl -n kube-system delete secret %s %s --ignore-not-found >&2

kubectl apply -f - >&2 <<'K8S_ACCESS_MANIFEST'
%sK8S_ACCESS_MANIFEST

if kubectl get namespace %s >/dev/null 2>&1; then
kubectl apply -f - >&2 <<'K8S_ACCESS_LOG_READER'
%sK8S_ACCESS_LOG_READER
fi

i=0
while [ "$i" -lt 60 ]; do
  PROVISIONER_TOKEN=$(kubectl -n kube-system get secret %s -o jsonpath='{.data.token}' 2>/dev/null || true)
  IMPERSONATOR_TOKEN=$(kubectl -n kube-system get secret %s -o jsonpath='{.data.token}' 2>/dev/null || true)
  if [ -n "${PROVISIONER_TOKEN}" ] && [ -n "${IMPERSONATOR_TOKEN}" ]; then
    break
  fi
  i=$((i + 1))
  sleep 2
done

if [ -z "${PROVISIONER_TOKEN}" ] || [ -z "${IMPERSONATOR_TOKEN}" ]; then
  echo "ERROR: service account token Secrets were not populated" >&2
  exit 1
fi

CA_PEM=$(kubectl -n kube-system get configmap kube-root-ca.crt -o jsonpath='{.data.ca\.crt}')
if [ -z "${CA_PEM}" ]; then
  echo "ERROR: kube-root-ca.crt is empty" >&2
  exit 1
fi

CA_B64=$(printf '%%s' "${CA_PEM}" | base64 | tr -d '\n')
RESULT_TEXT=$(printf '%%s\n%%s\n%%s\n%%s\n%%s\n' "${CLUSTER}" "${CA_B64}" "${PROVISIONER_TOKEN}" "${IMPERSONATOR_TOKEN}" "${SCRIPT_SHA256}")
RESULT_B64=$(printf '%%s' "${RESULT_TEXT}" | base64 | tr -d '\n')

echo -e "\n##### Copy the entire line below and paste it into the k8s-access Bootstrap dialog:" >&2
printf '%s%%s%s\n' "${RESULT_B64}"
`, clusterName, hash,
		ProvisionerServiceAccount, ImpersonatorServiceAccount,
		ProvisionerTokenSecret, ImpersonatorTokenSecret,
		core, LogReaderNamespace, reader,
		ProvisionerTokenSecret, ImpersonatorTokenSecret,
		resultPrefix, resultSuffix)

	return Script{Content: content, Hash: hash}, nil
}

// GenerateCleanupScript builds a paste-and-run script that removes the platform's
// backend objects, including every binding managed by the reconciler.
func GenerateCleanupScript(clusterName string) (string, error) {
	if err := ValidateClusterName(clusterName); err != nil {
		return "", err
	}
	roles := append(profileRoleNames(), legacyProfileRoleNames()...)
	sort.Strings(roles)
	roles = append(roles, ProvisionerRole, ImpersonatorRole)
	return fmt.Sprintf(`#!/bin/sh
set -eu

CLUSTER='%s'

echo "Removing k8s-access from ${CLUSTER}..." >&2
echo "This deletes the platform ServiceAccounts, tokens, profile ClusterRoles, the log-reader Role and managed bindings." >&2

kubectl delete rolebinding --all-namespaces -l app.kubernetes.io/managed-by=k8s-access --ignore-not-found
kubectl delete role --all-namespaces -l app.kubernetes.io/managed-by=k8s-access --ignore-not-found
kubectl delete clusterrolebinding -l app.kubernetes.io/managed-by=k8s-access --ignore-not-found
kubectl delete clusterrolebinding %s %s --ignore-not-found
kubectl -n kube-system delete secret %s %s --ignore-not-found
kubectl -n kube-system delete serviceaccount %s %s --ignore-not-found
kubectl delete clusterrole %s --ignore-not-found

echo "Cleanup complete." >&2
`, clusterName,
		"k8s-access-provisioner", "k8s-access-impersonator",
		ProvisionerTokenSecret, ImpersonatorTokenSecret,
		ProvisionerServiceAccount, ImpersonatorServiceAccount,
		strings.Join(roles, " ")), nil
}

func scriptHash(clusterName, manifests string) string {
	sum := sha256.Sum256([]byte(scriptVersion + "\n" + clusterName + "\n" + manifests))
	return hex.EncodeToString(sum[:])
}

// ValidateClusterName applies the script's cluster-name constraint.
func ValidateClusterName(name string) error {
	if !clusterNamePattern.MatchString(name) || len(name) > 63 {
		return errors.New("cluster name must be 1-63 lower-case letters, digits or '-' and start/end with a letter or digit")
	}
	return nil
}

// FormatResult builds the single line the operator pastes back.
func FormatResult(result Result) (string, error) {
	if err := ValidateClusterName(result.ClusterName); err != nil {
		return "", err
	}
	if result.CAPEM == "" || result.ProvisionerToken == "" || result.ImpersonatorToken == "" {
		return "", errors.New("result is missing CA or tokens")
	}
	if !scriptHashPattern.MatchString(result.ScriptHash) {
		return "", errors.New("result has an invalid script hash")
	}
	encode := func(value string) string {
		return base64.StdEncoding.EncodeToString([]byte(value))
	}
	text := strings.Join([]string{
		result.ClusterName,
		encode(result.CAPEM),
		encode(result.ProvisionerToken),
		encode(result.ImpersonatorToken),
		result.ScriptHash,
	}, "\n")
	return resultPrefix + base64.StdEncoding.EncodeToString([]byte(text)) + resultSuffix, nil
}

// ParseResult extracts and validates a result line from pasted terminal output.
func ParseResult(pasted string) (*Result, error) {
	match := resultPattern.FindStringSubmatch(pasted)
	if len(match) != 2 {
		return nil, errors.New("bootstrap result line not found")
	}
	decoded, err := base64.StdEncoding.DecodeString(match[1])
	if err != nil {
		return nil, fmt.Errorf("decode bootstrap result: %w", err)
	}
	lines := strings.Split(string(decoded), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) != 5 {
		return nil, fmt.Errorf("bootstrap result has %d fields, want 5", len(lines))
	}

	clusterName := strings.TrimSpace(lines[0])
	if err := ValidateClusterName(clusterName); err != nil {
		return nil, err
	}
	scriptHash := strings.TrimSpace(lines[4])
	if !scriptHashPattern.MatchString(scriptHash) {
		return nil, errors.New("bootstrap result has an invalid script hash")
	}

	decode := func(name, value string) (string, error) {
		raw, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return "", fmt.Errorf("decode %s: %w", name, err)
		}
		if len(raw) == 0 {
			return "", fmt.Errorf("%s is empty", name)
		}
		return string(raw), nil
	}
	caPEM, err := decode("CA", lines[1])
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(caPEM)) {
		return nil, errors.New("bootstrap result CA contains no certificates")
	}
	provisionerToken, err := decode("provisioner token", lines[2])
	if err != nil {
		return nil, err
	}
	impersonatorToken, err := decode("impersonator token", lines[3])
	if err != nil {
		return nil, err
	}

	return &Result{
		ClusterName:       clusterName,
		CAPEM:             caPEM,
		ProvisionerToken:  provisionerToken,
		ImpersonatorToken: impersonatorToken,
		ScriptHash:        scriptHash,
	}, nil
}
