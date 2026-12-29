#!/usr/bin/env bash
# Usage: web/e2e/run.sh [screenshot directory]
# Tests the app embedded in the simulator, so run `just web-build` first.
set -euo pipefail
cd "$(dirname "$0")/../.."

tmp="$(mktemp -d)"
trap 'kill "${pid:-}" 2>/dev/null || true; wait 2>/dev/null || true; rm -rf "$tmp"' EXIT
address=127.0.0.1:18081
go build -o "$tmp/simulator" ./cmd/simulator
"$tmp/simulator" "$address" >"$tmp/log" 2>&1 &
pid=$!
for _ in {1..100}; do
  curl --fail --silent "http://$address/api/v1/health" >/dev/null && break
  kill -0 "$pid" 2>/dev/null || { cat "$tmp/log" >&2; exit 1; }
  sleep 0.1
done
ha="$(sed -n 's|^Home Assistant: \(.*\) / .*|\1|p' "$tmp/log")"
oidc="$(sed -n 's|^OpenID Connect: \([^ ]*\) / .*|\1|p' "$tmp/log")"
(cd web && bun e2e/dashboard.mjs "http://$address" "$ha" "$oidc" "$@") || { cat "$tmp/log" >&2; exit 1; }
