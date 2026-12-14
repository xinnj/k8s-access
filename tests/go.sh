#!/bin/sh
# Run the Go test suite. Loads .env.local (or env.local) when present so
# Postgres tests use the configured instance; they skip when no
# DATABASE_URL/TEST_DATABASE_URL is set.
set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/.." && pwd)
cd "$ROOT"

if [ -f .env.local ]; then
  set -a
  # shellcheck disable=SC1091
  . ./.env.local
  set +a
elif [ -f env.local ]; then
  set -a
  # shellcheck disable=SC1091
  . ./env.local
  set +a
fi

# Go's default package timeout is 10 minutes. The portal integration suite creates
# and migrates a Postgres schema for many tests, so a slow database can exceed it and
# report a timeout even though every test passed. Raise the default; callers can still
# override it with -timeout or GO_TEST_TIMEOUT.
GO_TEST_TIMEOUT="${GO_TEST_TIMEOUT:-45m}"

exec go test -timeout="$GO_TEST_TIMEOUT" "$@" ./...
