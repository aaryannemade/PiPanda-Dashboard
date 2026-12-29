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
mkdir -p "$tmp/release"
cat >"$tmp/pipanda" <<'EOF'
#!/bin/sh
exit 0
EOF
cat >"$tmp/go2rtc" <<'EOF'
#!/bin/sh
exit 0
EOF
chmod +x "$tmp/pipanda" "$tmp/go2rtc"

bash "$MODULE_DIR/make-installer.sh" \
  0.0.0-test \
  "$tmp/pipanda" \
  "$tmp/go2rtc" \
  "$tmp/release/pipanda.run"

bash "$SCRIPT_DIR/bootstrap.sh" "$tmp/release/pipanda.run"

mkdir -p "$tmp/extracted" "$tmp/staged" "$tmp/direct-staged"
bash "$tmp/release/pipanda.run" --root "$tmp/direct-staged"
test -x "$tmp/direct-staged/usr/local/bin/pipanda"

bash "$tmp/release/pipanda.run" --extract "$tmp/extracted"

# Stage over leftovers of a version that used nginx and Node.js.
mkdir -p "$tmp/staged"/etc/{pipanda,nginx/sites-available,nginx/sites-enabled} \
  "$tmp/staged/usr/local/share/pipanda/frontend" "$tmp/staged/usr/local/bin"
touch "$tmp/staged/etc/nginx/sites-available/"{pipanda,other} \
  "$tmp/staged/usr/local/bin/pipanda-signing-refresh" \
  "$tmp/staged/usr/local/share/pipanda/signing-setup.mjs"
ln -s ../sites-available/pipanda "$tmp/staged/etc/nginx/sites-enabled/pipanda"
printf 'PIPANDA_HTTP_HOST=127.0.0.1\n' >"$tmp/staged/etc/pipanda/pipanda.env"
printf 'ROI=0,0,1,1\n' >"$tmp/staged/etc/pipanda/camera.env"
bash "$tmp/extracted/install.sh" --root "$tmp/staged"

for gone in etc/nginx/sites-available/pipanda etc/nginx/sites-enabled/pipanda \
  usr/local/bin/pipanda-signing-refresh usr/local/share/pipanda/signing-setup.mjs \
  usr/local/share/pipanda/frontend; do
  if [[ -e "$tmp/staged/$gone" || -L "$tmp/staged/$gone" ]]; then
    echo "The installer left /$gone behind" >&2; exit 1
  fi
done
test -e "$tmp/staged/etc/nginx/sites-available/other"
grep -Fx 'PIPANDA_HTTP_HOST=127.0.0.1' "$tmp/staged/etc/pipanda/pipanda.env.old" >/dev/null
cmp "$MODULE_DIR/pipanda.env" "$tmp/staged/etc/pipanda/pipanda.env"
grep -Fx 'ROI=0,0,1,1' "$tmp/staged/etc/pipanda/camera.env" >/dev/null

# Another upgrade keeps local settings.
printf 'PIPANDA_HTTP_ADDR=:8080\n' >"$tmp/staged/etc/pipanda/pipanda.env"
bash "$tmp/extracted/install.sh" --root "$tmp/staged" >/dev/null
grep -Fx 'PIPANDA_HTTP_ADDR=:8080' "$tmp/staged/etc/pipanda/pipanda.env" >/dev/null

test -x "$tmp/staged/usr/local/bin/pipanda"
test -x "$tmp/staged/usr/local/bin/go2rtc"
cmp "$MODULE_DIR/bootstrap.sh" "$tmp/staged/usr/local/bin/pipanda-update"
test -x "$tmp/staged/usr/local/bin/pipanda-update"
cmp "$MODULE_DIR/pipanda.bash-completion" \
  "$tmp/staged/usr/share/bash-completion/completions/pipanda"
cmp "$MODULE_DIR/pipanda.service" "$tmp/staged/etc/systemd/system/pipanda.service"
test -f "$tmp/staged/etc/systemd/system/pipanda-camera.service"
grep --fixed-strings 'listen: "127.0.0.1:1984"' \
  "$tmp/staged/etc/pipanda/go2rtc.yaml" >/dev/null

echo "Pi OS deployment tests passed"
