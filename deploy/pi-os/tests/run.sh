#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
MODULE_DIR="$(dirname "$SCRIPT_DIR")"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

mkdir -p "$tmp/bin"

cat >"$tmp/bin/rpicam-vid" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$@" >"$PIPANDA_TEST_ARGS"
printf '\x00\x00\x00\x01fake-h264'
EOF
chmod +x "$tmp/bin/rpicam-vid"

cp "$MODULE_DIR/camera.env" "$tmp/camera.env"
export PIPANDA_CAMERA_CONFIG="$tmp/camera.env"
export PIPANDA_TEST_ARGS="$tmp/args"
export PATH="$tmp/bin:$PATH"

bash "$MODULE_DIR/pipanda-camera-source" >"$tmp/video.h264"

[[ -s "$tmp/video.h264" ]] || {
  echo "camera source produced no output" >&2
  exit 1
}

for expected in \
  h264 baseline 4.1 1920 1080 30 4000000 continuous --roi 0.108,0.108,0.892,0.892 -; do
  grep --fixed-strings --line-regexp -- "$expected" "$tmp/args" >/dev/null || {
    echo "camera source omitted expected argument: $expected" >&2
    exit 1
  }
done

# Assert the ROI is one argument immediately after --roi, not just present.
awk 'previous == "--roi" { if ($0 != "0.108,0.108,0.892,0.892") exit 1; found = 1 }
     { previous = $0 } END { if (!found) exit 1 }' "$tmp/args"

# Existing config files without ROI keep their original full-frame capture.
sed -i '/^ROI=/d' "$tmp/camera.env"
bash "$MODULE_DIR/pipanda-camera-source" >"$tmp/video.h264"
if grep -Fx -- --roi "$tmp/args" >/dev/null; then
  echo "camera source cropped a legacy configuration" >&2; exit 1
fi

cp "$tmp/camera.env" "$tmp/no-roi.env"
for roi in 0,0,1,1 0.108,0.108,0.892,0.892; do
  cp "$tmp/no-roi.env" "$tmp/camera.env"
  printf 'ROI=%s\n' "$roi" >>"$tmp/camera.env"
  bash "$MODULE_DIR/pipanda-camera-source" >"$tmp/video.h264"
  grep -Fx -- "$roi" "$tmp/args" >/dev/null
done
for roi in 0,0,0,1 0,0,1.1,1 0.2,0,0.9,1 0,0.2,1,0.9 -0.1,0,1,1 0,0,1 0,0,1,1,0 invalid; do
  cp "$tmp/no-roi.env" "$tmp/camera.env"
  printf 'ROI=%s\n' "$roi" >>"$tmp/camera.env"
  if bash "$MODULE_DIR/pipanda-camera-source" >/dev/null 2>"$tmp/error"; then
    echo "camera source accepted invalid ROI: $roi" >&2; exit 1
  fi
  grep -F 'ROI must be' "$tmp/error" >/dev/null
done
cp "$MODULE_DIR/camera.env" "$tmp/camera.env"

cat >>"$tmp/camera.env" <<'EOF'
HORIZONTAL_FLIP=1
VERTICAL_FLIP=1
EOF
bash "$MODULE_DIR/pipanda-camera-source" >"$tmp/video.h264"
grep --fixed-strings --line-regexp -- --hflip "$tmp/args" >/dev/null
grep --fixed-strings --line-regexp -- --vflip "$tmp/args" >/dev/null

sed -i 's/^WIDTH=.*/WIDTH=3840/' "$tmp/camera.env"
if bash "$MODULE_DIR/pipanda-camera-source" >/dev/null 2>"$tmp/error"; then
  echo "camera source accepted an unsupported width" >&2
  exit 1
fi
grep --fixed-strings "limited here to 1920x1080" "$tmp/error" >/dev/null

bash "$MODULE_DIR/install.sh" --help >/dev/null

# Exercise the same self-extracting bundle and staged installation path used by
# the release workflow without requiring ARM hardware or root.
mkdir -p "$tmp/release" "$tmp/frontend"
cat >"$tmp/pipanda" <<'EOF'
#!/bin/sh
exit 0
EOF
cat >"$tmp/go2rtc" <<'EOF'
#!/bin/sh
exit 0
EOF
chmod +x "$tmp/pipanda" "$tmp/go2rtc"
printf '<!doctype html><title>PiPanda test</title>\n' >"$tmp/frontend/index.html"

bash "$MODULE_DIR/make-installer.sh" \
  0.0.0-test \
  "$tmp/pipanda" \
  "$tmp/frontend" \
  "$tmp/go2rtc" \
  "$tmp/release/pipanda.run"

bash "$SCRIPT_DIR/bootstrap.sh" "$tmp/release/pipanda.run"

mkdir -p "$tmp/extracted" "$tmp/staged" "$tmp/direct-staged"
bash "$tmp/release/pipanda.run" --root "$tmp/direct-staged"
test -x "$tmp/direct-staged/usr/local/bin/pipanda"

bash "$tmp/release/pipanda.run" --extract "$tmp/extracted"
bash "$tmp/extracted/install.sh" --root "$tmp/staged"

test -x "$tmp/staged/usr/local/bin/pipanda"
test -x "$tmp/staged/usr/local/bin/go2rtc"
test -x "$tmp/staged/usr/local/bin/pipanda-signing-refresh"
cmp "$MODULE_DIR/bootstrap.sh" "$tmp/staged/usr/local/bin/pipanda-update"
test -x "$tmp/staged/usr/local/bin/pipanda-update"
cmp "$MODULE_DIR/pipanda.bash-completion" \
  "$tmp/staged/usr/share/bash-completion/completions/pipanda"
test -f "$tmp/staged/usr/local/share/pipanda/signing-setup.mjs"
bash "$MODULE_DIR/pipanda-signing-refresh" --help >/dev/null
test -f "$tmp/staged/usr/local/share/pipanda/frontend/index.html"
test -f "$tmp/staged/etc/pipanda/pipanda.env"
test -f "$tmp/staged/etc/systemd/system/pipanda.service"
grep --fixed-strings 'Environment=PIPANDA_STATE_DIR=.' \
  "$tmp/staged/etc/systemd/system/pipanda.service" >/dev/null
# Execute the exact pre-start hook shipped in the unit, without systemd/root.
startup_refresh="$(sed -n 's|^ExecStartPre=-/usr/local/bin/||p' "$tmp/staged/etc/systemd/system/pipanda.service")"
test "$startup_refresh" = pipanda-signing-refresh
cmp "$MODULE_DIR/$startup_refresh" "$tmp/staged/usr/local/bin/$startup_refresh"
awk '/^ExecStartPre=/ { pre = NR } /^ExecStart=/ { if (!pre || pre >= NR) exit 1; found = 1 }
     END { if (!found) exit 1 }' "$tmp/staged/etc/systemd/system/pipanda.service"
test -f "$tmp/staged/etc/systemd/system/pipanda-camera.service"
test -f "$tmp/staged/etc/nginx/sites-available/pipanda"
test -L "$tmp/staged/etc/nginx/sites-enabled/pipanda"
grep --fixed-strings 'listen: "127.0.0.1:1984"' \
  "$tmp/staged/etc/pipanda/go2rtc.yaml" >/dev/null

# Signing refresh never contacts Bambu or restarts a real service in tests.
# Verify safe replacement, permissions, ownership, cleanup and failure paths.
cat >"$tmp/bin/node" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == -e ]]; then exit 0; fi
[[ -s "$PIPANDA_STATE_DIR/credentials.json" ]]
if [[ "${PIPANDA_TEST_SIGNING_FAIL:-0}" == 1 ]]; then
  printf 'partial\n' >"$PIPANDA_STATE_DIR/slicer_key.pem"
  exit 1
fi
for name in slicer_key.pem slicer_cert.pem slicer_crl.pem slicer_cert_id.txt; do
  printf 'renewed %s\n' "$name" >"$PIPANDA_STATE_DIR/$name"
done
EOF
cat >"$tmp/bin/systemctl" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$PIPANDA_TEST_SYSTEMCTL"
EOF
chmod +x "$tmp/bin/node" "$tmp/bin/systemctl"
export PIPANDA_TEST_SYSTEMCTL="$tmp/systemctl-calls"
signing_state="$tmp/signing state"
mkdir -p "$signing_state"
printf '{"test":"not a real token"}\n' >"$signing_state/credentials.json"
chmod 0600 "$signing_state/credentials.json"
for name in slicer_key.pem slicer_cert.pem slicer_crl.pem slicer_cert_id.txt; do
  printf 'old %s\n' "$name" >"$signing_state/$name"
done

PIPANDA_TEST_SIGNING_FAIL=1 bash "$MODULE_DIR/pipanda-signing-refresh" \
  --state-dir "$signing_state" >"$tmp/signing-log" 2>&1 && {
    echo "Signing refresh accepted a failed provisioner" >&2; exit 1;
  }
for name in slicer_key.pem slicer_cert.pem slicer_crl.pem slicer_cert_id.txt; do
  grep -Fx "old $name" "$signing_state/$name" >/dev/null
done
test ! -e "$PIPANDA_TEST_SYSTEMCTL"

bash "$MODULE_DIR/pipanda-signing-refresh" --state-dir "$signing_state" >"$tmp/signing-log"
for name in slicer_key.pem slicer_cert.pem slicer_crl.pem slicer_cert_id.txt; do
  grep -Fx "renewed $name" "$signing_state/$name" >/dev/null
  test "$(stat -c '%a' "$signing_state/$name")" = 600
  test "$(stat -c '%u:%g' "$signing_state/$name")" = "$(stat -c '%u:%g' "$signing_state/credentials.json")"
done
test ! -e "$PIPANDA_TEST_SYSTEMCTL"
test -z "$(find "$signing_state" -maxdepth 1 -type d -name '.signing-refresh.*' -print -quit)"

# Each service start refreshes before the signer is loaded, honors the service's
# relative state directory, and leaves the saved login untouched.
cp "$signing_state/credentials.json" "$tmp/saved-credentials.json"
for start in 1 2; do
  for name in slicer_key.pem slicer_cert.pem slicer_crl.pem slicer_cert_id.txt; do
    printf 'stale on start %s\n' "$start" >"$signing_state/$name"
  done
  (
    cd "$signing_state"
    PIPANDA_STATE_DIR=. bash "$MODULE_DIR/$startup_refresh" >"$tmp/signing-log"
  )
  for name in slicer_key.pem slicer_cert.pem slicer_crl.pem slicer_cert_id.txt; do
    grep -Fx "renewed $name" "$signing_state/$name" >/dev/null
  done
  cmp "$tmp/saved-credentials.json" "$signing_state/credentials.json"
done

# Offline startup preserves the last keys; the unit's '-' prefix allows the
# backend to proceed despite this helper failure. First boot without login also
# fails without creating signing material or calling systemctl recursively.
if PIPANDA_STATE_DIR="$signing_state" PIPANDA_TEST_SIGNING_FAIL=1 \
  bash "$MODULE_DIR/$startup_refresh" >"$tmp/signing-log" 2>&1; then
  echo "Startup refresh accepted a failed provisioner" >&2; exit 1
fi
for name in slicer_key.pem slicer_cert.pem slicer_crl.pem slicer_cert_id.txt; do
  grep -Fx "renewed $name" "$signing_state/$name" >/dev/null
done
mkdir -p "$tmp/no-login"
if PIPANDA_STATE_DIR="$tmp/no-login" bash "$MODULE_DIR/$startup_refresh" >"$tmp/signing-log" 2>&1; then
  echo "Startup refresh accepted missing login credentials" >&2; exit 1
fi
test ! -e "$tmp/no-login/slicer_key.pem"
test ! -e "$PIPANDA_TEST_SYSTEMCTL"
cmp "$tmp/saved-credentials.json" "$signing_state/credentials.json"

# Refuse concurrent refreshes before running the provisioner.
(
  exec 8<"$signing_state"
  flock -n 8
  if bash "$MODULE_DIR/pipanda-signing-refresh" --state-dir "$signing_state" >"$tmp/signing-log" 2>&1; then
    echo "Signing refresh ignored the refresh lock" >&2; exit 1
  fi
  grep -F 'already running' "$tmp/signing-log" >/dev/null
)

if (( EUID == 0 )); then
  bash "$MODULE_DIR/pipanda-signing-refresh" --state-dir "$signing_state" --restart >"$tmp/signing-log"
  grep -Fx 'restart pipanda.service' "$PIPANDA_TEST_SYSTEMCTL" >/dev/null
else
  if bash "$MODULE_DIR/pipanda-signing-refresh" --state-dir "$signing_state" --restart >"$tmp/signing-log" 2>&1; then
    echo "Signing refresh allowed an unprivileged service restart" >&2; exit 1
  fi
fi

echo "Pi OS deployment tests passed"
