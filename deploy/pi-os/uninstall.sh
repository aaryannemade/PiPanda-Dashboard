#!/bin/bash
set -euo pipefail

if (( EUID != 0 )); then
  echo "Run this uninstaller as root: sudo ./uninstall.sh" >&2
  exit 1
fi

systemctl disable --now pipanda.service pipanda-camera.service 2>/dev/null || true

rm -f \
  /etc/systemd/system/pipanda.service \
  /etc/systemd/system/pipanda-camera.service \
  /usr/local/bin/pipanda \
  /usr/local/bin/pipanda-uninstall \
  /usr/local/bin/go2rtc \
  /usr/local/bin/pipanda-camera-test \
  /usr/local/bin/pipanda-update \
  /usr/share/bash-completion/completions/pipanda \
  /usr/local/libexec/pipanda-camera-source

rm -rf /usr/local/share/pipanda

systemctl daemon-reload

cat <<'EOF'
PiPanda dashboard and camera services removed.

Configuration and data were preserved. Remove them manually if unwanted:
  sudo rm -rf /etc/pipanda
  sudo rm -rf /var/lib/pipanda /var/lib/pipanda-old.*
  sudo userdel pipanda-web
EOF
