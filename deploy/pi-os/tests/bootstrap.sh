#!/bin/bash
# Offline bootstrap tests: all downloads and sudo calls are stubbed.
set -euo pipefail
MODULE_DIR="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
[[ $# == 1 ]] || { echo "Usage: $0 TEST_INSTALLER" >&2; exit 2; }
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/assets" "$tmp/downloads"
cp "$1" "$tmp/assets/pipanda-latest-aarch64.run"
(cd "$tmp/assets" && sha256sum pipanda-latest-aarch64.run >pipanda-latest-aarch64.run.sha256)

cat >"$tmp/bin/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
output=""
url=""
while (($#)); do
  case "$1" in
    --output) output="$2"; shift 2 ;;
    https://*) url="$1"; shift ;;
    *) shift ;;
  esac
done
if [[ "$url" == https://git.hellish.dev/api/v1/repos/adg/pipanda-dashboard/releases/latest ]]; then
  echo latest-api >>"$PIPANDA_TEST_BOOTSTRAP_LOG"
  [[ -z "${PIPANDA_TEST_API_FAIL:-}" ]] || exit 22
  printf '{"id":4,"tag_name":"v%s","draft":false}\n' "$PIPANDA_TEST_LATEST"
  exit 0
fi
[[ "$url" == https://git.hellish.dev/adg/pipanda-dashboard/releases/download/latest/* ]]
file="${url##*/}"
printf '%s\n' "$file" >>"$PIPANDA_TEST_BOOTSTRAP_LOG"
if [[ "${PIPANDA_TEST_DOWNLOAD_FAIL:-}" == "$file" ]]; then
  printf 'partial download\n' >"$output"
  exit 22
fi
cp "$PIPANDA_TEST_ASSETS/$file" "$output"
EOF
cat >"$tmp/bin/sudo" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
echo sudo >>"$PIPANDA_TEST_BOOTSTRAP_LOG"
# Tests always use --root, which stages without requiring real privilege.
"$@"
EOF
chmod +x "$tmp/bin/curl" "$tmp/bin/sudo"
export PATH="$tmp/bin:$PATH" TMPDIR="$tmp/downloads"
export PIPANDA_TEST_ASSETS="$tmp/assets" PIPANDA_TEST_BOOTSTRAP_LOG="$tmp/log"
export PIPANDA_TEST_LATEST=0.0.10

# Help is local: no downloads or sudo.
bash "$MODULE_DIR/bootstrap.sh" --help >"$tmp/help"
test ! -e "$tmp/log"

# Exercise stdin execution and argument forwarding (including spaces in paths).
bash -s -- --root "$tmp/staged install" <"$MODULE_DIR/bootstrap.sh" >"$tmp/output"
test -x "$tmp/staged install/usr/local/bin/pipanda"
test "$(grep -c '^pipanda-latest-aarch64.run' "$tmp/log")" = 2
test -z "$(find "$tmp/downloads" -mindepth 1 -print -quit)"
# A fresh install has nothing to compare against, so it skips the version lookup.
if grep -Fx latest-api "$tmp/log"; then echo "fresh install queried the release API" >&2; exit 1; fi

# Version gating against an existing install under --root.
installed_root="$tmp/installed"
mkdir -p "$installed_root/usr/local/share/pipanda"
set_installed() { printf '%s\n' "$1" >"$installed_root/usr/local/share/pipanda/VERSION"; }
downloaded() { grep -q '^pipanda-latest-aarch64.run$' "$tmp/log"; }

# Equal and newer-than-latest installs are left alone (sort -V, so 0.0.10 > 0.0.9).
for version in 0.0.10 0.0.11; do
  set_installed "$version"
  : >"$tmp/log"
  bash "$MODULE_DIR/bootstrap.sh" --root "$installed_root" >"$tmp/output"
  grep -q 'already up to date' "$tmp/output"
  if downloaded || grep -Fx sudo "$tmp/log"; then echo "bootstrap reinstalled $version" >&2; exit 1; fi
done

# A final release replaces its own release candidate, but not the reverse.
set_installed 0.0.10-rc.1
bash "$MODULE_DIR/bootstrap.sh" --check --root "$installed_root" >"$tmp/output"
grep -q 'An update is available' "$tmp/output"
set_installed 0.0.10
PIPANDA_TEST_LATEST=0.0.10-rc.1 bash "$MODULE_DIR/bootstrap.sh" --check --root "$installed_root" >"$tmp/output"
grep -q 'up to date' "$tmp/output"
set_installed 0.0.11

# --check reports without downloading, both when current and when outdated.
: >"$tmp/log"
bash "$MODULE_DIR/bootstrap.sh" --check --root "$installed_root" >"$tmp/output"
grep -q 'Latest:    0.0.10' "$tmp/output"
set_installed 0.0.9
bash "$MODULE_DIR/bootstrap.sh" --check --root "$installed_root" >"$tmp/output"
grep -q 'An update is available' "$tmp/output"
if downloaded; then echo "--check downloaded the installer" >&2; exit 1; fi

# An older install updates; --force reinstalls the same version.
: >"$tmp/log"
bash "$MODULE_DIR/bootstrap.sh" --root "$installed_root" >"$tmp/output"
grep -q 'Updating PiPanda 0.0.9 -> 0.0.10' "$tmp/output"
downloaded
set_installed 0.0.10
: >"$tmp/log"
bash "$MODULE_DIR/bootstrap.sh" --force --root "$installed_root" >"$tmp/output"
downloaded
if grep -Fx latest-api "$tmp/log"; then echo "--force queried the release API" >&2; exit 1; fi

# An unreachable release API fails shut instead of reinstalling blindly.
: >"$tmp/log"
if PIPANDA_TEST_API_FAIL=1 bash "$MODULE_DIR/bootstrap.sh" --root "$installed_root" >"$tmp/output" 2>&1; then
  echo "bootstrap ignored a failed version lookup" >&2; exit 1
fi
grep -q 'use --force' "$tmp/output"
if downloaded; then echo "bootstrap downloaded after a failed version lookup" >&2; exit 1; fi

for file in pipanda-latest-aarch64.run pipanda-latest-aarch64.run.sha256; do
  : >"$tmp/log"
  if PIPANDA_TEST_DOWNLOAD_FAIL="$file" bash "$MODULE_DIR/bootstrap.sh" --root "$tmp/failed" >"$tmp/output" 2>&1; then
    echo "bootstrap accepted a failed download" >&2; exit 1
  fi
  test ! -e "$tmp/failed"
  if grep -Fx sudo "$tmp/log"; then echo "bootstrap escalated before verification" >&2; exit 1; fi
  test -z "$(find "$tmp/downloads" -mindepth 1 -print -quit)"
done

# A valid digest for different bytes and malformed checksum data both fail shut.
cp "$tmp/assets/pipanda-latest-aarch64.run.sha256" "$tmp/good.sha256"
printf 'corruption\n' >>"$tmp/assets/pipanda-latest-aarch64.run"
for checksum in mismatch malformed; do
  if [[ "$checksum" == malformed ]]; then printf 'invalid checksum\n' >"$tmp/assets/pipanda-latest-aarch64.run.sha256"; fi
  : >"$tmp/log"
  if bash "$MODULE_DIR/bootstrap.sh" --root "$tmp/failed" >"$tmp/output" 2>&1; then
    echo "bootstrap accepted $checksum checksum" >&2; exit 1
  fi
  test ! -e "$tmp/failed"
  if grep -Fx sudo "$tmp/log"; then echo "bootstrap escalated before verification" >&2; exit 1; fi
  test -z "$(find "$tmp/downloads" -mindepth 1 -print -quit)"
done

# Propagate installer errors too, and still clean the downloaded payload.
cp "$1" "$tmp/assets/pipanda-latest-aarch64.run"
cp "$tmp/good.sha256" "$tmp/assets/pipanda-latest-aarch64.run.sha256"
status=0
bash "$MODULE_DIR/bootstrap.sh" --unknown-option >"$tmp/output" 2>&1 || status=$?
test "$status" = 2
test -z "$(find "$tmp/downloads" -mindepth 1 -print -quit)"
echo "Bootstrap tests passed"
