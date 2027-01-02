#!/usr/bin/env bash
set -euo pipefail

if go list -f '{{join .Imports "\n"}}' ./pkg/protocol | grep -Eq '^(net/http|github\.com/coder/websocket|github\.com/jackc/pgx|github\.com/redis/go-redis|github\.com/oatapp/neopush/internal/storage)'; then
  echo "ERROR: pkg/protocol violates AGENTS.md import boundary"
  exit 1
fi

if go list -f '{{join .Imports "\n"}}' ./internal/gateway | grep -Eq '^(github\.com/jackc/pgx|github\.com/oatapp/neopush/internal/storage)'; then
  echo "ERROR: internal/gateway violates AGENTS.md import boundary"
  exit 1
fi

check_deps() {
  local pkg="$1"
  local pattern="$2"
  if go list -f '{{join .Deps "\n"}}' "$pkg" | grep -Eq "$pattern"; then
    echo "ERROR: $pkg imports forbidden dependency matching $pattern"
    go list -f '{{join .Deps "\n"}}' "$pkg" | grep -E "$pattern"
    exit 1
  fi
}

check_deps ./cmd/migrate '^(github\.com/redis/go-redis|github\.com/twmb/franz-go|github\.com/coder/websocket|github\.com/oatapp/neopush/web|github\.com/oatapp/neopush/internal/(gateway|admin|portal|server))'
check_deps ./cmd/gateway '^github\.com/oatapp/neopush/(internal/(server|admin|portal|authn|scheduler)|web)(/|$)'
check_deps ./cmd/admin '^(github\.com/coder/websocket|github\.com/oatapp/neopush/(internal/(gateway|portal|server|scheduler)|web/(portal|static))(/|$))'
check_deps ./cmd/dispatcher '^github\.com/oatapp/neopush/(internal/(server|admin|portal|authn)|web)(/|$)'
check_deps ./cmd/scheduler '^github\.com/oatapp/neopush/(internal/(server|admin|portal|authn)|web)(/|$)'
check_deps ./cmd/portal '^github\.com/oatapp/neopush/(internal/(server|admin|scheduler)|web/(admin|static))(/|$)'
check_deps ./cmd/logic '^github\.com/oatapp/neopush/(internal/(admin|portal|scheduler)|web)(/|$)'
