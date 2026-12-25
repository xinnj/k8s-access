#!/bin/sh
# Rendering and guard tests for charts/k8s-access-platform.

set -u

HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/.." && pwd)
CHART="$ROOT/charts/k8s-access-platform"
. "$HERE/lib.sh"

RELEASE="k8s-access"
NS="k8s-access"
HOST="platform.example.test"
PUBLIC_URL="https://platform.example.test"
BASE="/k8s-access"

TMPDIRS=""
cleanup_all() {
  for d in $TMPDIRS; do rm -rf "$d"; done
}
trap cleanup_all EXIT INT TERM

new_tmp() {
  _d=$(mktemp -d)
  TMPDIRS="$TMPDIRS $_d"
  printf '%s' "$_d"
}

base_args() {
  printf '%s\n' \
    --set postgresql.enabled=false \
    --set database.existingSecret=db-secret \
    --set encryptionKey.existingSecret=enc-secret \
    --set "ingress.host=$HOST" \
    --set "publicURL=$PUBLIC_URL" \
    --set defaultAdmin.password=test-password
}

bundled_args() {
  printf '%s\n' \
    --set encryptionKey.existingSecret=enc-secret \
    --set "ingress.host=$HOST" \
    --set "publicURL=$PUBLIC_URL" \
    --set defaultAdmin.password=test-password \
    --set postgresql.auth.password=pg-test-password
}

render() { # [extra args...]
  # shellcheck disable=SC2046
  helm template "$RELEASE" "$CHART" -n "$NS" $(base_args) "$@"
}

scenario_defaults() {
  case_start "external-database render is static and has the expected objects"
  d=$(new_tmp)
  if render >"$d/manifest.yaml" 2>"$d/render.err"; then
    pass "the chart renders with required values"
  else
    fail "the chart renders with required values" "$(head -3 "$d/render.err")"
    return
  fi

  assert_eq "portal Deployment exists" "1" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "gateway Deployment exists" "1" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-gateway") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "portal Service exists" "1" "$(yq 'select(.kind=="Service" and .metadata.name=="k8s-access-portal") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "gateway Service exists" "1" "$(yq 'select(.kind=="Service" and .metadata.name=="k8s-access-gateway") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "one Ingress" "1" "$(yq 'select(.kind=="Ingress") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "one gateway PDB" "1" "$(yq 'select(.kind=="PodDisruptionBudget") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"

  assert_eq "portal has one replica" "1" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.replicas' "$d/manifest.yaml")"
  assert_eq "gateway has two replicas" "2" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-gateway") | .spec.replicas' "$d/manifest.yaml")"
  assert_eq "image is docker.io/xinnj/k8s-access" "docker.io/xinnj/k8s-access:0.1.0" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].image' "$d/manifest.yaml")"

  assert_contains "the scan sees the default admin Secret" "k8s-access-default-admin" "$(cat "$d/manifest.yaml")"
  assert_eq "default admin password is pinned" "test-password" "$(yq 'select(.kind=="Secret" and .metadata.name=="k8s-access-default-admin") | .stringData.password' "$d/manifest.yaml")"
  assert_eq "default admin email" "admin@k8s-access.local" "$(yq 'select(.kind=="Secret" and .metadata.name=="k8s-access-default-admin") | .stringData.email' "$d/manifest.yaml")"

  assert_eq "no CRD is emitted" "0" "$(yq 'select(.kind=="CustomResourceDefinition") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_file_not_contains "no break-glass env" "$d/manifest.yaml" "AUTH_LOCAL_BREAK_GLASS"
}

scenario_bundled_postgresql() {
  case_start "bundled PostgreSQL is a declared dependency and is wired"
  d=$(new_tmp)
  # shellcheck disable=SC2046
  helm template "$RELEASE" "$CHART" -n "$NS" $(bundled_args) >"$d/manifest.yaml"

  assert_eq "PostgreSQL Secret exists" "1" "$(yq 'select(.kind=="Secret" and .metadata.name=="k8s-access-postgresql") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "PostgreSQL StatefulSet exists" "1" "$(yq 'select(.kind=="StatefulSet" and .metadata.name=="k8s-access-postgresql") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "PostgreSQL Service exists" "1" "$(yq 'select(.kind=="Service" and .metadata.name=="k8s-access-postgresql") | .kind' "$d/manifest.yaml" | wc -l | tr -d ' ')"
  portal_env=$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].env[] | select(.name|test("DATABASE|POSTGRES|^PG")) | .name + "=" + (.value // (.valueFrom.secretKeyRef.name + "/" + .valueFrom.secretKeyRef.key))' "$d/manifest.yaml" | tr '\n' ' ')
  assert_contains "portal gets PGPASSWORD from the subchart Secret" "PGPASSWORD=k8s-access-postgresql/password" "$portal_env"
  assert_contains "portal PGHOST uses the bundled service" "PGHOST=k8s-access-postgresql" "$portal_env"
  assert_contains "portal PGPORT uses the bundled service port" "PGPORT=5432" "$portal_env"
  assert_contains "portal PGUSER uses the bundled user" "PGUSER=k8saccess" "$portal_env"
  assert_contains "portal PGDATABASE uses the bundled database" "PGDATABASE=k8s_access" "$portal_env"
  assert_contains "portal PGSSLMODE is set" "PGSSLMODE=disable" "$portal_env"
  assert_not_contains "bundled mode has no assembled DATABASE_URL" "DATABASE_URL=" "$portal_env"
  assert_not_contains "bundled mode has no POSTGRES_PASSWORD env" "POSTGRES_PASSWORD=" "$portal_env"
  assert_contains "the chart declares the postgresql dependency" "postgresql" "$(helm dependency list "$CHART" 2>&1)"
  assert_file_not_contains "bundled mode has no break-glass env" "$d/manifest.yaml" "AUTH_LOCAL_BREAK_GLASS"
}

scenario_routes_and_env() {
  case_start "Ingress routes the base path and gateway; env is wired"
  d=$(new_tmp)
  render >"$d/manifest.yaml"

  paths=$(yq 'select(.kind=="Ingress") | .spec.rules[0].http.paths[] | .path' "$d/manifest.yaml" | tr '\n' ' ')
  assert_contains "the gateway path is routed" "$BASE/c" "$paths"
  assert_contains "the portal path is routed" "$BASE" "$paths"

  portal_env=$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].env[].name' "$d/manifest.yaml" | tr '\n' ' ')
  for name in ADDR BASE_PATH PUBLIC_URL DATABASE_URL K8S_ACCESS_ENCRYPTION_KEY DEFAULT_ADMIN_EMAIL DEFAULT_ADMIN_PASSWORD WSTUNNEL_PATH; do
    assert_contains "portal env $name" "$name" "$portal_env"
  done
  gateway_env=$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-gateway") | .spec.template.spec.containers[0].env[].name' "$d/manifest.yaml" | tr '\n' ' ')
  for name in ADDR BASE_PATH DATABASE_URL K8S_ACCESS_ENCRYPTION_KEY WSTUNNEL_PATH; do
    assert_contains "gateway env $name" "$name" "$gateway_env"
  done
  assert_not_contains "gateway has no OIDC env" "OIDC_" "$gateway_env"

  assert_eq "portal uses the portal DB key" "url" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].env[] | select(.name=="DATABASE_URL") | .valueFrom.secretKeyRef.key' "$d/manifest.yaml")"
  assert_eq "gateway uses the gateway DB key" "url" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-gateway") | .spec.template.spec.containers[0].env[] | select(.name=="DATABASE_URL") | .valueFrom.secretKeyRef.key' "$d/manifest.yaml")"
}

scenario_custom_base_path() {
  case_start "a custom base path is honoured"
  d=$(new_tmp)
  render --set basePath=/access >"$d/manifest.yaml"
  paths=$(yq 'select(.kind=="Ingress") | .spec.rules[0].http.paths[] | .path' "$d/manifest.yaml" | tr '\n' ' ')
  assert_contains "gateway path uses /access/c" "/access/c" "$paths"
  assert_contains "portal path uses /access" "/access" "$paths"
  assert_eq "BASE_PATH uses /access" "/access" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].env[] | select(.name=="BASE_PATH") | .value' "$d/manifest.yaml")"
  portal_env=$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].env[] | .name + "=" + (.value // "")' "$d/manifest.yaml" | tr '\n' ' ')
  assert_contains "the manage gateway URL follows the base path" "MANAGE_GATEWAY_URL=http://k8s-access-gateway:8080/access/c" "$portal_env"
  assert_contains "the Headlamp upstream URL follows the base path" "HEADLAMP_URL=http://127.0.0.1:4466/access/headlamp" "$portal_env"
}

scenario_oidc() {
  case_start "OIDC renders only on the portal"
  d=$(new_tmp)
  render --set oidc.enabled=true --set oidc.issuerURL=https://idp.example/realms/main --set oidc.clientID=k8s-access --set oidc.clientSecret.existingSecret=oidc-secret >"$d/manifest.yaml"
  portal_env=$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].env[].name' "$d/manifest.yaml" | tr '\n' ' ')
  for name in OIDC_ENABLED OIDC_ISSUER_URL OIDC_CLIENT_ID OIDC_CLIENT_SECRET OIDC_ADMIN_ROLE; do
    assert_contains "portal env $name" "$name" "$portal_env"
  done
  assert_file_not_contains "no break-glass env in OIDC mode" "$d/manifest.yaml" "AUTH_LOCAL_BREAK_GLASS"
}

scenario_guards() {
  case_start "required values fail loudly"
  expect_fail "missing external database secret fails" "database.existingSecret is required" \
    helm template "$RELEASE" "$CHART" -n "$NS" --set postgresql.enabled=false --set encryptionKey.existingSecret=enc --set ingress.host="$HOST" --set publicURL="$PUBLIC_URL"
  expect_fail "both bundled and external database fail" "set postgresql.enabled=false" \
    helm template "$RELEASE" "$CHART" -n "$NS" --set database.existingSecret=db --set encryptionKey.existingSecret=enc --set ingress.host="$HOST" --set publicURL="$PUBLIC_URL"
  expect_fail "missing publicURL fails" "publicURL is required" \
    helm template "$RELEASE" "$CHART" -n "$NS" --set database.existingSecret=db --set encryptionKey.existingSecret=enc --set ingress.host="$HOST"
  expect_fail "missing ingress host fails" "ingress.host is required" \
    helm template "$RELEASE" "$CHART" -n "$NS" --set postgresql.enabled=false --set database.existingSecret=db --set encryptionKey.existingSecret=enc --set publicURL="$PUBLIC_URL"
}

scenario_assistant_sidecar() {
  case_start "the assistant executor sidecar is wired"
  d=$(new_tmp)
  render >"$d/manifest.yaml"

  assert_eq "portal pod has three containers by default" "3" \
    "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers | length' "$d/manifest.yaml")"
  assert_eq "executor image is the portal image" "docker.io/xinnj/k8s-access:0.1.0" \
    "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[] | select(.name=="executor") | .image' "$d/manifest.yaml")"
  assert_eq "executor command" "/usr/local/bin/k8s-executor" \
    "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[] | select(.name=="executor") | .command[0]' "$d/manifest.yaml")"
  executor_env=$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[] | select(.name=="executor") | .env[].name' "$d/manifest.yaml" | tr '\n' ' ')
  assert_not_contains "executor has no encryption key" "K8S_ACCESS_ENCRYPTION_KEY" "$executor_env"
  assert_not_contains "executor has no database URL" "DATABASE_URL" "$executor_env"
  assert_contains "executor gets the socket" "EXECUTOR_SOCKET" "$executor_env"
  portal_env=$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[] | select(.name=="portal") | .env[] | .name + "=" + (.value // "")' "$d/manifest.yaml" | tr '\n' ' ')
  assert_contains "portal knows the executor socket" "ASSISTANT_EXECUTOR_SOCKET=/var/run/k8s-access-executor/executor.sock" "$portal_env"
  # kubectl never sends a bearer token to a plain http server, so the sidecar must reach
  # the gateway through the same https address user kubeconfigs use.
  assert_contains "portal reaches the gateway over https" "ASSISTANT_GATEWAY_URL=https://platform.example.test/k8s-access/c" "$portal_env"
  assert_not_contains "gateway URL is not plain http" "ASSISTANT_GATEWAY_URL=http://" "$portal_env"
  assert_not_contains "no turn override by default" "ASSISTANT_MAX_TURNS" "$portal_env"

  # Setting assistant.maxTurns passes the turn budget to the portal.
  d=$(new_tmp)
  render --set assistant.maxTurns=42 >"$d/manifest.yaml"
  portal_env=$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[] | select(.name=="portal") | .env[] | .name + "=" + (.value // "")' "$d/manifest.yaml" | tr '\n' ' ')
  assert_contains "assistant.maxTurns reaches the portal" "ASSISTANT_MAX_TURNS=42" "$portal_env"
}

scenario_manage_sidecar() {
  case_start "the manage sidecar shares the kubeconfig volume and has no secrets"

  dep='select(.kind=="Deployment" and .metadata.name=="k8s-access-portal")'

  # Manage is on by default: three containers, the Headlamp volume and the portal flag.
  d=$(new_tmp)
  render >"$d/manifest.yaml"
  assert_eq "manage.enabled=true is the default: three containers" "3" \
    "$(yq "$dep | .spec.template.spec.containers | length" "$d/manifest.yaml")"
  assert_eq "the default render creates the headlamp-config volume" "1" \
    "$(yq "$dep | .spec.template.spec.volumes[] | select(.name==\"headlamp-config\") | .name" "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "MANAGE_ENABLED is true by default" "true" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"portal\") | .env[] | select(.name==\"MANAGE_ENABLED\") | .value" "$d/manifest.yaml")"

  # An operator can still opt out.
  d=$(new_tmp)
  render --set manage.enabled=false >"$d/manifest.yaml"
  assert_eq "manage.enabled=false keeps two containers" "2" \
    "$(yq "$dep | .spec.template.spec.containers | length" "$d/manifest.yaml")"
  assert_eq "manage.enabled=false creates no headlamp-config volume" "0" \
    "$(yq "$dep | .spec.template.spec.volumes[] | select(.name==\"headlamp-config\") | .name" "$d/manifest.yaml" | wc -l | tr -d ' ')"
  assert_eq "MANAGE_ENABLED is false when disabled" "false" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"portal\") | .env[] | select(.name==\"MANAGE_ENABLED\") | .value" "$d/manifest.yaml")"

  d=$(new_tmp)
  render --set manage.enabled=true >"$d/manifest.yaml"
  manifest="$d/manifest.yaml"

  assert_eq "portal pod has three containers" "3" \
    "$(yq "$dep | .spec.template.spec.containers | length" "$manifest")"
  assert_eq "manage image is the portal image" "docker.io/xinnj/k8s-access:0.1.0" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .image" "$manifest")"
  assert_eq "manage command" "/usr/local/bin/k8s-headlamp" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .command[0]" "$manifest")"
  assert_eq "manage resources come from the values" "512Mi" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .resources.limits.memory" "$manifest")"

  manage_env=$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .env[] | .name + \"=\" + (.value // \"\")" "$manifest" | tr '\n' ' ')
  assert_contains "manage runs the vendored server" "HEADLAMP_SERVER_BIN=/headlamp/headlamp-server" "$manage_env"
  assert_contains "manage reads the shared kubeconfig" "HEADLAMP_KUBECONFIG=/var/run/k8s-access-headlamp/kubeconfig" "$manage_env"
  assert_contains "manage listens on loopback" "HEADLAMP_LISTEN=127.0.0.1:4466" "$manage_env"
  assert_contains "manage serves the vendored frontend" "HEADLAMP_STATIC_DIR=/headlamp/frontend" "$manage_env"
  assert_contains "manage serves the vendored plugins" "HEADLAMP_PLUGINS_DIR=/headlamp/plugins" "$manage_env"
  assert_contains "manage builds URLs under the proxy prefix" "HEADLAMP_BASE_URL=/k8s-access/headlamp" "$manage_env"
  assert_not_contains "manage has no database" "DATABASE_URL" "$manage_env"
  assert_not_contains "manage has no encryption key" "K8S_ACCESS_ENCRYPTION_KEY" "$manage_env"
  manage_env_names=$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .env[].name" "$manifest" | sort | tr '\n' ' ')
  assert_eq "manage env is exactly the six HEADLAMP_* names" \
    "HEADLAMP_BASE_URL HEADLAMP_KUBECONFIG HEADLAMP_LISTEN HEADLAMP_PLUGINS_DIR HEADLAMP_SERVER_BIN HEADLAMP_STATIC_DIR " "$manage_env_names"
  assert_eq "manage has no envFrom" "false" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | has(\"envFrom\")" "$manifest")"

  portal_env=$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"portal\") | .env[] | .name + \"=\" + (.value // \"\")" "$manifest" | tr '\n' ' ')
  assert_contains "portal knows manage" "MANAGE_ENABLED=true" "$portal_env"
  assert_contains "portal reaches Headlamp under the proxy prefix" "HEADLAMP_URL=http://127.0.0.1:4466/k8s-access/headlamp" "$portal_env"
  assert_contains "portal writes the shared kubeconfig" "HEADLAMP_KUBECONFIG_PATH=/var/run/k8s-access-headlamp/kubeconfig" "$portal_env"
  assert_contains "portal mints manage tokens through the gateway Service" "MANAGE_GATEWAY_URL=http://k8s-access-gateway:8080/k8s-access/c" "$portal_env"

  volumes=$(yq "$dep | .spec.template.spec.volumes[] | .name" "$manifest" | tr '\n' ' ')
  assert_contains "the headlamp-config volume exists" "headlamp-config" "$volumes"
  assert_eq "headlamp-config is an emptyDir" "true" \
    "$(yq "$dep | .spec.template.spec.volumes[] | select(.name==\"headlamp-config\") | has(\"emptyDir\")" "$manifest")"
  assert_eq "manage-tmp is a dedicated emptyDir" "true" \
    "$(yq "$dep | .spec.template.spec.volumes[] | select(.name==\"manage-tmp\") | has(\"emptyDir\")" "$manifest")"
  portal_mounts=$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"portal\") | .volumeMounts[] | .name + \"=\" + .mountPath" "$manifest" | tr '\n' ' ')
  assert_contains "portal mounts the shared kubeconfig dir" "headlamp-config=/var/run/k8s-access-headlamp" "$portal_mounts"
  assert_not_contains "portal does not mount the sidecar's private tmp" "manage-tmp" "$portal_mounts"
  # The executor writes user token-bearing kubeconfigs under the shared tmp emptyDir;
  # the manage sidecar must never see them, so it gets its own /tmp.
  manage_mounts=$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .volumeMounts[] | .name + \"=\" + .mountPath" "$manifest" | sort | tr '\n' ' ')
  assert_eq "manage mounts exactly its kubeconfig and a private tmp" \
    "headlamp-config=/var/run/k8s-access-headlamp manage-tmp=/tmp " "$manage_mounts"

  # Headlamp binds loopback only, and kubelet network probes run in the node's
  # network namespace, so every probe must exec the supervisor's healthcheck.
  for probe_name in readinessProbe livenessProbe startupProbe; do
    assert_eq "manage $probe_name runs the exec healthcheck" "/usr/local/bin/k8s-headlamp -healthcheck" \
      "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .${probe_name}.exec.command | join(\" \")" "$manifest")"
    assert_eq "manage $probe_name is an exec probe" "true" \
      "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .${probe_name} | has(\"exec\")" "$manifest")"
  done
  assert_eq "readiness periodSeconds is 5" "5" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .readinessProbe.periodSeconds" "$manifest")"
  assert_eq "liveness periodSeconds is 10" "10" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .livenessProbe.periodSeconds" "$manifest")"
  assert_eq "liveness failureThreshold is 3" "3" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .livenessProbe.failureThreshold" "$manifest")"
  assert_eq "startup periodSeconds is 2" "2" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .startupProbe.periodSeconds" "$manifest")"
  assert_eq "startup failureThreshold is 30" "30" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .startupProbe.failureThreshold" "$manifest")"

  assert_eq "the pod runs as non-root 65532" "65532" \
    "$(yq "$dep | .spec.template.spec.securityContext.runAsUser" "$manifest")"
  assert_eq "manage has a read-only root filesystem" "true" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .securityContext.readOnlyRootFilesystem" "$manifest")"
  assert_eq "manage cannot escalate privileges" "false" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .securityContext.allowPrivilegeEscalation" "$manifest")"
  assert_eq "manage drops all capabilities" "ALL" \
    "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .securityContext.capabilities.drop[0]" "$manifest")"

  # The kubeconfig dir is a value, not a hard-coded path.
  d=$(new_tmp)
  render --set manage.enabled=true --set manage.kubeconfigDir=/var/run/custom-headlamp >"$d/manifest.yaml"
  manifest="$d/manifest.yaml"
  manage_env=$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"manage\") | .env[] | .name + \"=\" + (.value // \"\")" "$manifest" | tr '\n' ' ')
  assert_contains "a custom kubeconfigDir reaches the sidecar" "HEADLAMP_KUBECONFIG=/var/run/custom-headlamp/kubeconfig" "$manage_env"
  for role in portal manage; do
    assert_contains "a custom kubeconfigDir is mounted in $role" "headlamp-config=/var/run/custom-headlamp" \
      "$(yq "$dep | .spec.template.spec.containers[] | select(.name==\"$role\") | .volumeMounts[] | .name + \"=\" + .mountPath" "$manifest" | tr '\n' ' ')"
  done
}

scenario_local_cluster() {
  case_start "the local cluster is created by default and isolated per release"
  d=$(new_tmp)
  render >"$d/manifest.yaml" 2>"$d/render.err" || { fail "the chart renders with localCluster enabled" "$(head -3 "$d/render.err")"; return; }
  manifest="$d/manifest.yaml"

  # Two ServiceAccounts in the release namespace, used only by the portal and gateway pods.
  assert_eq "portal ServiceAccount exists" "1" "$(yq 'select(.kind=="ServiceAccount" and .metadata.name=="k8s-access-portal") | .kind' "$manifest" | wc -l | tr -d ' ')"
  assert_eq "gateway ServiceAccount exists" "1" "$(yq 'select(.kind=="ServiceAccount" and .metadata.name=="k8s-access-gateway") | .kind' "$manifest" | wc -l | tr -d ' ')"
  assert_eq "portal ServiceAccount is in the release namespace" "k8s-access" "$(yq 'select(.kind=="ServiceAccount" and .metadata.name=="k8s-access-portal") | .metadata.namespace' "$manifest")"
  assert_eq "portal pods run as the portal ServiceAccount" "k8s-access-portal" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.serviceAccountName' "$manifest")"
  assert_eq "gateway pods run as the gateway ServiceAccount" "k8s-access-gateway" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-gateway") | .spec.template.spec.serviceAccountName' "$manifest")"
  assert_eq "the portal pod does not automount the default token" "false" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.automountServiceAccountToken' "$manifest")"
  assert_eq "the gateway pod does not automount the default token" "false" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-gateway") | .spec.template.spec.automountServiceAccountToken' "$manifest")"

  # Prefixed profile roles, provisioner and impersonator roles, and their bindings.
  for suffix in read write execute log-search baseline cluster-admin provisioner impersonator; do
    assert_eq "local ClusterRole k8s-access-local:$suffix exists" "1" "$(yq "select(.kind==\"ClusterRole\" and .metadata.name==\"k8s-access-local:$suffix\") | .kind" "$manifest" | wc -l | tr -d ' ')"
    assert_eq "local ClusterRole k8s-access-local:$suffix has the owner label" "k8s-access" "$(yq "select(.kind==\"ClusterRole\" and .metadata.name==\"k8s-access-local:$suffix\") | .metadata.labels[\"k8s-access.io/local-owner\"]" "$manifest")"
  done
  assert_eq "local provisioner binding exists" "1" "$(yq 'select(.kind=="ClusterRoleBinding" and .metadata.name=="k8s-access-local-provisioner") | .kind' "$manifest" | wc -l | tr -d ' ')"
  assert_eq "local impersonator binding exists" "1" "$(yq 'select(.kind=="ClusterRoleBinding" and .metadata.name=="k8s-access-local-impersonator") | .kind' "$manifest" | wc -l | tr -d ' ')"
  assert_eq "provisioner binding points at the prefixed role" "k8s-access-local:provisioner" "$(yq 'select(.kind=="ClusterRoleBinding" and .metadata.name=="k8s-access-local-provisioner") | .roleRef.name' "$manifest")"
  assert_eq "provisioner binding subject is the portal ServiceAccount" "k8s-access-portal" "$(yq 'select(.kind=="ClusterRoleBinding" and .metadata.name=="k8s-access-local-provisioner") | .subjects[0].name' "$manifest")"
  assert_eq "impersonator binding subject is the gateway ServiceAccount" "k8s-access-gateway" "$(yq 'select(.kind=="ClusterRoleBinding" and .metadata.name=="k8s-access-local-impersonator") | .subjects[0].name' "$manifest")"
  assert_not_contains "no shared k8s-access:read role is created" "name: k8s-access:read" "$manifest"

  # The projected token is mounted in the portal and gateway containers only.
  portal_dep='select(.kind=="Deployment" and .metadata.name=="k8s-access-portal")'
  gateway_dep='select(.kind=="Deployment" and .metadata.name=="k8s-access-gateway")'
  portal_mounts=$(yq "$portal_dep | .spec.template.spec.containers[] | .name + \":\" + (.volumeMounts // [] | map(.name) | join(\",\"))" "$manifest" | tr '\n' ' ')
  assert_contains "portal container mounts the local token" "portal:tmp,local-cluster-token,executor-socket,headlamp-config" "$portal_mounts"
  assert_not_contains "executor container does not mount the local token" "executor:local-cluster-token" "$portal_mounts"
  assert_not_contains "manage container does not mount the local token" "manage:local-cluster-token" "$portal_mounts"
  gateway_mounts=$(yq "$gateway_dep | .spec.template.spec.containers[] | .name + \":\" + ((.volumeMounts // []) | map(.name) | join(\",\"))" "$manifest" | tr '\n' ' ')
  assert_contains "gateway container mounts the local token" "gateway:tmp,local-cluster-token" "$gateway_mounts"
  assert_eq "the projected token volume uses a serviceAccountToken source" "token" "$(yq "$portal_dep | .spec.template.spec.volumes[] | select(.name==\"local-cluster-token\") | .projected.sources[0].serviceAccountToken.path" "$manifest")"
  assert_eq "the projected volume also carries the root CA" "kube-root-ca.crt" "$(yq "$portal_dep | .spec.template.spec.volumes[] | select(.name==\"local-cluster-token\") | .projected.sources[1].configMap.name" "$manifest")"

  portal_env=$(yq "$portal_dep | .spec.template.spec.containers[0].env[] | .name + \"=\" + (.value // \"\")" "$manifest" | tr '\n' ' ')
  for want in LOCAL_CLUSTER_ENABLED=true LOCAL_CLUSTER_ROLE_PREFIX=k8s-access-local: LOCAL_CLUSTER_OWNER=k8s-access LOCAL_CLUSTER_PROVISIONER_SA=k8s-access-portal LOCAL_CLUSTER_SA_NAMESPACE=k8s-access LOCAL_CLUSTER_LOG_READER_ROLE=k8s-access-local:log-reader; do
    assert_contains "portal env $want" "$want" "$portal_env"
  done
  gateway_env=$(yq "$gateway_dep | .spec.template.spec.containers[0].env[] | .name + \"=\" + (.value // \"\")" "$manifest" | tr '\n' ' ')
  assert_contains "gateway env has the local CA file" "LOCAL_CLUSTER_CA_FILE=/var/run/k8s-access-local/ca.crt" "$gateway_env"
  assert_contains "gateway env has the local token file" "LOCAL_CLUSTER_GATEWAY_TOKEN_FILE=/var/run/k8s-access-local/token" "$gateway_env"
  executor_env=$(yq "$portal_dep | .spec.template.spec.containers[] | select(.name==\"executor\") | .env[].name" "$manifest" | tr '\n' ' ')
  assert_not_contains "executor has no local token env" "LOCAL_CLUSTER_" "$executor_env"

  d=$(new_tmp)
  render --set localCluster.enabled=false >"$d/manifest.yaml"
  manifest="$d/manifest.yaml"
  assert_eq "disabled: no ServiceAccounts" "0" "$(yq 'select(.kind=="ServiceAccount") | .kind' "$manifest" | wc -l | tr -d ' ')"
  assert_eq "disabled: no local ClusterRoles" "0" "$(yq 'select(.kind=="ClusterRole" and (.metadata.name | contains("local:"))) | .kind' "$manifest" | wc -l | tr -d ' ')"
  assert_eq "disabled: no local ClusterRoleBindings" "0" "$(yq 'select(.kind=="ClusterRoleBinding" and (.metadata.name | contains("-local-"))) | .kind' "$manifest" | wc -l | tr -d ' ')"
  assert_file_not_contains "disabled: no local env" "LOCAL_CLUSTER_" "$manifest"
  assert_eq "disabled: no serviceAccountName override" "null" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.serviceAccountName' "$manifest")"
  assert_file_not_contains "disabled: no projected token volume" "local-cluster-token" "$manifest"
}

scenario_portal_single_replica_guard() {
  case_start "the portal refuses more than one replica"
  # Assistant run state (register, rate limit, confirmations) lives in process memory,
  # so two portal pods would allow two runs per conversation and lose confirmations.
  expect_fail "portal.replicas=2 fails" "portal.replicas must be 1" \
    helm template "$RELEASE" "$CHART" -n "$NS" $(base_args) --set portal.replicas=2
  d=$(new_tmp)
  render >"$d/manifest.yaml"
  assert_eq "the default stays at one replica" "1" \
    "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.replicas' "$d/manifest.yaml")"
}

suite "platform-chart"
scenario_defaults
scenario_bundled_postgresql
scenario_routes_and_env
scenario_custom_base_path
scenario_oidc
scenario_guards
scenario_assistant_sidecar
scenario_manage_sidecar
scenario_local_cluster
scenario_portal_single_replica_guard
summary "platform-chart"
