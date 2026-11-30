#!/bin/sh
# Tests for scripts/lib-kubeconfig.sh and scripts/connect.sh.
#
# Runs with a stubbed kubectl and a stubbed wstunnel, so it needs no cluster and no real
# credentials. The point is the NAMING and the SERVER URL: a kubeconfig's cluster name cannot be
# renamed after the fact, and two files declaring the same cluster name with different servers in
# one ~/.kube is the collision the original code documents as unfixable.
#
# The scenario points HOME at a scratch directory so the test exercises the DEFAULT output path
# (~/.kube/<name>.yaml), not an override. The naming is the thing under test, so the test must not
# be the one choosing the name.

set -u

HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/.." && pwd)
. "$HERE/lib.sh"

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

# A PATH containing only the stub kubectl, plus the real utilities the scripts need.
make_stub_bin() { # dir
  mkdir -p "$1"
  cp "$HERE/stub-kubectl.sh" "$1/kubectl"
  chmod +x "$1/kubectl"
  printf '%s' "$1"
}

# --- scenarios ---------------------------------------------------------------

scenario_connect() {
  case_start "connect.sh points at loopback and names it -tunnel"
  d=$(new_tmp); bin=$(make_stub_bin "$d/bin"); mkdir -p "$d/home"
  : >"$d/log"

  env PATH="$bin:$PATH" KUBECTL_LOG="$d/log" \
    SOURCE_KUBECONFIG="$d/source.config" \
    HOME="$d/home" \
    TUNNEL_HOST=test.test.com \
    TUNNEL_PREFIX=alpha \
    TUNNEL_USER=tunnel \
    TUNNEL_PASS=secret \
    WSTUNNEL=/usr/bin/true \
    "$ROOT/scripts/connect.sh" --write-kubeconfig >/dev/null 2>&1

  assert_file_contains "connect.sh still targets loopback" \
    "$d/log" "--server=https://127.0.0.1:6443"
  assert_file_contains "connect.sh still names it -tunnel" \
    "$d/log" "set-cluster test-tunnel"
  assert_exists "connect.sh's kubeconfig keeps its own name" "$d/home/.kube/test-tunnel.yaml"
}

# --- run ---------------------------------------------------------------------

suite "kubeconfig"
for s in "$ROOT/scripts/connect.sh" "$ROOT/scripts/lib-kubeconfig.sh"; do
  if [ ! -f "$s" ]; then
    fail "script exists" "$s is missing"
    summary "kubeconfig"
    exit 1
  fi
done

scenario_connect
summary "kubeconfig"
