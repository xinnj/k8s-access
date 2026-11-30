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

exec go test "$@" ./...
