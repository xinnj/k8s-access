#!/bin/bash
# Opt-in deployment and live smoke test for k8s-access.
#
# Modeled on the iDO-Files deploy.sh method:
#   1. run the local test suites
#   2. rsync the source to a remote Docker host
#   3. build and push the image there
#   4. restart the portal and gateway Deployments and wait for rollout
#   5. optionally run Playwright against E2E_BASE_URL
#
# This script changes a live cluster and pushes an image. It must only be run with
# explicit target values and approval. It is never invoked by CI or by the default tests.
#
# Required .env.local values:
#   REMOTE_HOST REMOTE_USER REMOTE_PATH DOCKER_IMAGE
#   KUBE_CONFIG K8S_NAMESPACE K8S_PORTAL_DEPLOYMENT K8S_GATEWAY_DEPLOYMENT
# Optional:
#   REMOTE_PORT=22 K8S_WAIT_TIMEOUT=300s SKIP_TESTS=1
#   DOCKER_MIRROR GHCR_MIRROR GCR_MIRROR (for networks without public registry access)
#   E2E_BASE_URL E2E_EMAIL E2E_PASSWORD

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${SCRIPT_DIR}/.env.local"
if [ ! -f "$ENV_FILE" ]; then
  echo "missing ${ENV_FILE}; create it with the deployment values listed in deploy.sh" >&2
  exit 1
fi
# shellcheck disable=SC1090
source "$ENV_FILE"

REMOTE_PORT="${REMOTE_PORT:-22}"
K8S_WAIT_TIMEOUT="${K8S_WAIT_TIMEOUT:-300s}"

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

info() { echo -e "${GREEN}[INFO]${NC} $1"; }
warn() { echo -e "${YELLOW}[WARN]${NC} $1"; }
err() { echo -e "${RED}[ERROR]${NC} $1" >&2; }

required() {
  local name="$1"
  if [ -z "${!name:-}" ]; then
    err "set ${name} in ${ENV_FILE}"
    exit 1
  fi
}

for name in REMOTE_HOST REMOTE_USER REMOTE_PATH DOCKER_IMAGE KUBE_CONFIG \
  K8S_NAMESPACE K8S_PORTAL_DEPLOYMENT K8S_GATEWAY_DEPLOYMENT; do
  required "$name"
done
if [ ! -f "$KUBE_CONFIG" ]; then
  err "KUBE_CONFIG does not exist: ${KUBE_CONFIG}"
  exit 1
fi

run_tests() {
  if [ "${SKIP_TESTS:-0}" = "1" ]; then
    warn "SKIP_TESTS=1; skipping local test suites"
    return
  fi
  info "Running shell, Go and UI tests"
  (cd "$SCRIPT_DIR" && tests/run.sh)
  (cd "$SCRIPT_DIR" && tests/go.sh -count=1)
  (cd "$SCRIPT_DIR/web" && npm ci && npm run build && npm run test:e2e)
}

sync_source() {
  info "Syncing source to ${REMOTE_USER}@${REMOTE_HOST}:${REMOTE_PATH}"
  ssh -o StrictHostKeyChecking=no -p "$REMOTE_PORT" \
    "${REMOTE_USER}@${REMOTE_HOST}" "mkdir -p '${REMOTE_PATH}'"
  rsync -avz --delete \
    --exclude='.git' \
    --exclude='.idea' \
    --exclude='.superpowers' \
    --exclude='node_modules' \
    --exclude='.DS_Store' \
    --exclude='*.md' \
    --exclude='deploy.sh' \
    --exclude='env.local' \
    --exclude='.env.local' \
    --exclude='values-client.yaml' \
    --exclude='values-server.yaml' \
    --exclude='install.txt' \
    --exclude='web/test-results' \
    --exclude='web/playwright-report' \
    -e "ssh -o StrictHostKeyChecking=no -p ${REMOTE_PORT}" \
    "${SCRIPT_DIR}/" \
    "${REMOTE_USER}@${REMOTE_HOST}:${REMOTE_PATH}/"
}

build_and_push() {
  info "Building and pushing ${DOCKER_IMAGE} on the remote host"
  local build_args=""
  local name value
  for name in DOCKER_MIRROR GHCR_MIRROR GCR_MIRROR; do
    value="${!name:-}"
    if [ -n "$value" ]; then
      build_args="${build_args} --build-arg ${name}=${value}"
    fi
  done
  ssh -o StrictHostKeyChecking=no -p "$REMOTE_PORT" \
    "${REMOTE_USER}@${REMOTE_HOST}" \
    "cd '${REMOTE_PATH}' && docker build${build_args} -t '${DOCKER_IMAGE}' . && docker push '${DOCKER_IMAGE}'"
}

rollout() {
  info "Restarting portal and gateway Deployments"
  local kctl=(kubectl --kubeconfig="$KUBE_CONFIG" -n "$K8S_NAMESPACE")
  "${kctl[@]}" rollout restart \
    "deployment/${K8S_PORTAL_DEPLOYMENT}" \
    "deployment/${K8S_GATEWAY_DEPLOYMENT}"
  "${kctl[@]}" rollout status "deployment/${K8S_PORTAL_DEPLOYMENT}" --timeout="$K8S_WAIT_TIMEOUT"
  "${kctl[@]}" rollout status "deployment/${K8S_GATEWAY_DEPLOYMENT}" --timeout="$K8S_WAIT_TIMEOUT"
}

live_e2e() {
  if [ -z "${E2E_BASE_URL:-}" ]; then
    warn "E2E_BASE_URL is empty; skipping live browser smoke test"
    return
  fi
  if [ -z "${E2E_EMAIL:-}" ] || [ -z "${E2E_PASSWORD:-}" ]; then
    warn "E2E_EMAIL/E2E_PASSWORD are empty; skipping live local-login smoke test"
    return
  fi
  info "Running live Playwright smoke test against ${E2E_BASE_URL}"
  (cd "$SCRIPT_DIR/web" && \
    E2E_BASE_URL="$E2E_BASE_URL" E2E_EMAIL="$E2E_EMAIL" E2E_PASSWORD="$E2E_PASSWORD" \
    npx playwright test e2e/live.spec.ts)
}

main() {
  info "=========================================="
  info "Deploying k8s-access"
  info "=========================================="
  run_tests
  sync_source
  build_and_push
  rollout
  live_e2e
  info "Deployment completed"
}

main "$@"
