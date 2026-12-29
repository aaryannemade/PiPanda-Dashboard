#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PAYLOAD="$SCRIPT_DIR/payload"
ROOT="${DESTDIR:-}"
START_SERVICES=1
INSTALL_PACKAGES=1

usage() {
  cat <<'EOF'
Usage: sudo ./pipanda-VERSION-aarch64.run [options]

Install or upgrade PiPanda on 64-bit Raspberry Pi OS Lite.

Options:
  --root PATH       stage files below PATH instead of installing on this host
  --no-start        install files without enabling or starting services
  --no-packages     do not install Raspberry Pi OS packages with apt
  -h, --help        show this help
EOF
}

while (($#)); do
  case "$1" in
    --root)
      [[ $# -ge 2 ]] || { echo "--root requires a path" >&2; exit 2; }
      ROOT="${2%/}"
      START_SERVICES=0
      INSTALL_PACKAGES=0
      shift 2
      ;;
    --no-start)
      START_SERVICES=0
      shift
      ;;
    --no-packages)
      INSTALL_PACKAGES=0
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

[[ -x "$PAYLOAD/bin/pipanda" ]] || { echo "Installer payload is missing pipanda" >&2; exit 1; }
[[ -x "$PAYLOAD/bin/go2rtc" ]] || { echo "Installer payload is missing go2rtc" >&2; exit 1; }

if [[ -z "$ROOT" ]]; then
  (( EUID == 0 )) || { echo "Run this installer as root with sudo" >&2; exit 1; }
  case "$(uname -m)" in
    aarch64|arm64) ;;
    *) echo "Unsupported architecture: $(uname -m); install 64-bit Raspberry Pi OS Lite" >&2; exit 1 ;;
  esac
fi

if (( INSTALL_PACKAGES )); then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update

  camera_package="rpicam-apps"
  if apt-cache show rpicam-apps-lite >/dev/null 2>&1; then
    camera_package="rpicam-apps-lite"
  fi
  apt-get install --yes --no-install-recommends \
    "$camera_package" bash-completion ca-certificates curl
fi

install -D -m 0755 "$PAYLOAD/bin/pipanda" "$ROOT/usr/local/bin/pipanda"
install -D -m 0755 "$PAYLOAD/bin/go2rtc" "$ROOT/usr/local/bin/go2rtc"
install -D -m 0755 "$PAYLOAD/deploy/pipanda-camera-source" \
  "$ROOT/usr/local/libexec/pipanda-camera-source"
install -D -m 0755 "$PAYLOAD/deploy/pipanda-camera-test" \
  "$ROOT/usr/local/bin/pipanda-camera-test"
install -D -m 0755 "$PAYLOAD/deploy/uninstall.sh" \
  "$ROOT/usr/local/bin/pipanda-uninstall"
install -D -m 0755 "$PAYLOAD/deploy/bootstrap.sh" \
  "$ROOT/usr/local/bin/pipanda-update"
install -D -m 0644 "$PAYLOAD/deploy/pipanda.bash-completion" \
  "$ROOT/usr/share/bash-completion/completions/pipanda"
install -D -m 0644 "$PAYLOAD/VERSION" "$ROOT/usr/local/share/pipanda/VERSION"

install -D -m 0644 "$PAYLOAD/deploy/go2rtc.yaml" "$ROOT/etc/pipanda/go2rtc.yaml"
install -D -m 0644 "$PAYLOAD/deploy/pipanda.service" \
  "$ROOT/etc/systemd/system/pipanda.service"
install -D -m 0644 "$PAYLOAD/deploy/pipanda-camera.service" \
  "$ROOT/etc/systemd/system/pipanda-camera.service"

# Versions before 0.2 put nginx and a Node.js helper in front of the backend.
# Without this, nginx would keep port 80.
had_nginx_site=0
if [[ -e "$ROOT/etc/nginx/sites-available/pipanda" || -L "$ROOT/etc/nginx/sites-enabled/pipanda" ]]; then
  had_nginx_site=1
fi
rm -f "$ROOT/etc/nginx/sites-enabled/pipanda" "$ROOT/etc/nginx/sites-available/pipanda" \
  "$ROOT/usr/local/bin/pipanda-signing-refresh" "$ROOT/usr/local/share/pipanda/signing-setup.mjs"
rm -rf "$ROOT/usr/local/share/pipanda/frontend"

# Settings from those versions have no meaning now. Keep them for reference.
if grep -qs '^PIPANDA_HTTP_HOST=' "$ROOT/etc/pipanda/pipanda.env"; then
  mv "$ROOT/etc/pipanda/pipanda.env" "$ROOT/etc/pipanda/pipanda.env.old"
fi

# Preserve machine-specific settings during upgrades.
if [[ ! -e "$ROOT/etc/pipanda/pipanda.env" ]]; then
  install -D -m 0644 "$PAYLOAD/deploy/pipanda.env" "$ROOT/etc/pipanda/pipanda.env"
fi
if [[ ! -e "$ROOT/etc/pipanda/camera.env" ]]; then
  install -D -m 0644 "$PAYLOAD/deploy/camera.env" "$ROOT/etc/pipanda/camera.env"
fi

if [[ -z "$ROOT" ]] && ! getent passwd pipanda-web >/dev/null; then
  useradd --system --user-group --no-create-home --home-dir /var/lib/pipanda \
    --shell /usr/sbin/nologin pipanda-web
fi

if (( START_SERVICES )); then
  if (( had_nginx_site )) && systemctl is-active --quiet nginx.service; then
    if [[ -n "$(find /etc/nginx/sites-enabled /etc/nginx/conf.d -mindepth 1 -print -quit 2>/dev/null)" ]]; then
      echo "nginx has other sites, so it keeps running."
      # A failed reload leaves the old site, and the check below reports it.
      systemctl reload nginx.service || true
    else
      echo "Stopping nginx, which only served PiPanda. Remove it with: sudo apt remove nginx"
      systemctl disable --now nginx.service
    fi
  fi

  # Those versions ran under a dynamic user. Their state is of no use to this
  # one, and systemd would carry it over under the wrong owner.
  if [[ -L /var/lib/pipanda && -d /var/lib/private/pipanda ]]; then
    systemctl stop pipanda.service
    rm /var/lib/pipanda
    old_state="$(mktemp -d /var/lib/pipanda-old.XXXXXX)"
    mv /var/lib/private/pipanda "$old_state/"
    echo "The old credentials are in $old_state. Delete it once the new version works for you."
  fi

  systemctl daemon-reload
  systemctl enable pipanda-camera.service pipanda.service
  systemctl restart pipanda-camera.service pipanda.service

  address=":80"
  if [[ -r /etc/pipanda/pipanda.env ]]; then
    configured="$(sed -n 's/^PIPANDA_HTTP_ADDR=//p' /etc/pipanda/pipanda.env | tail -n 1 | tr -d "\"'")"
    address="${configured:-$address}"
  fi
  health="http://127.0.0.1:${address##*:}/api/v1/health"
  healthy=0
  for _ in {1..60}; do
    # Another program on the port could answer too, so look at the reply.
    if curl --fail --silent "$health" 2>/dev/null | grep -q '"setup_required"'; then
      healthy=1
      break
    fi
    sleep 1
  done
  if (( ! healthy )); then
    echo "PiPanda is installed, but does not answer at $health" >&2
    echo "Inspect it with: journalctl -u pipanda.service -n 100" >&2
    echo "If another program uses that port, set PIPANDA_HTTP_ADDR in /etc/pipanda/pipanda.env" >&2
    exit 1
  fi
fi

version="$(<"$PAYLOAD/VERSION")"
cat <<EOF

PiPanda ${version} installed successfully.

Dashboard:     http://$(hostname).local/
Configuration: /etc/pipanda/pipanda.env
Backend logs:  journalctl -u pipanda.service -f
Camera logs:   journalctl -u pipanda-camera.service -f
Hardware test: sudo pipanda-camera-test
Update:        pipanda update
Uninstall:     sudo pipanda-uninstall

On a new installation, create your admin account first:

  sudo pipanda setup

Then open the dashboard, sign in, and add your printer in Settings.
EOF
