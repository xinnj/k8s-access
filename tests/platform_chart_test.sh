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
  for name in ADDR BASE_PATH PUBLIC_URL DATABASE_URL K8S_ACCESS_ENCRYPTION_KEY DEFAULT_ADMIN_EMAIL DEFAULT_ADMIN_PASSWORD WSTUNNEL_PATH AUDIT_RETENTION_DAYS; do
    assert_contains "portal env $name" "$name" "$portal_env"
  done
  assert_eq "AUDIT_RETENTION_DAYS defaults to disabled" "0" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].env[] | select(.name=="AUDIT_RETENTION_DAYS") | .value' "$d/manifest.yaml")"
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

scenario_audit_retention() {
  case_start "audit retention is configurable"
  d=$(new_tmp)
  render --set auditRetentionDays=30 >"$d/manifest.yaml"
  assert_eq "AUDIT_RETENTION_DAYS uses the chart value" "30" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-portal") | .spec.template.spec.containers[0].env[] | select(.name=="AUDIT_RETENTION_DAYS") | .value' "$d/manifest.yaml")"
  assert_eq "gateway has no audit retention env" "" "$(yq 'select(.kind=="Deployment" and .metadata.name=="k8s-access-gateway") | .spec.template.spec.containers[0].env[] | select(.name=="AUDIT_RETENTION_DAYS") | .name' "$d/manifest.yaml")"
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

  assert_eq "portal pod has two containers" "2" \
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
scenario_audit_retention
scenario_oidc
scenario_guards
scenario_assistant_sidecar
scenario_portal_single_replica_guard
summary "platform-chart"
