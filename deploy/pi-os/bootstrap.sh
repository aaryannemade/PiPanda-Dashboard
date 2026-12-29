#!/bin/bash
# Download without privilege, verify, then invoke the existing Pi installer.
# Keep execution inside a function so a truncated pipe cannot run half a script.

# True when version $1 is newer than $2. A tilde sorts before the end of the
# line, which puts 0.2.0-rc.1 before 0.2.0.
newer() {
  local a="${1/-/\~}" b="${2/-/\~}"
  [[ "$a" != "$b" ]] && [[ "$(printf '%s\n%s\n' "$a" "$b" | sort -V | tail -n 1)" == "$a" ]]
}

main() (
  set -euo pipefail
  umask 077

  if [[ "${1:-}" == --help || "${1:-}" == -h ]]; then
    cat <<'EOF'
Usage: pipanda update [options]
       bash install.sh [options]

Install or update PiPanda from the latest Forgejo Release.
Skips the download when the installed version is already the latest.
Downloads and verifies the installer before requesting sudo.
Requires 64-bit Raspberry Pi OS, curl, and sha256sum.

Update options:
  --check         report the installed and latest versions, then exit
  --force         reinstall even if the latest version is already installed

Options forwarded to the installer:
  --no-start      install without enabling or starting services
  --no-packages   skip package installation
  --root PATH     stage files below PATH instead of installing on this host
EOF
    exit 0
  fi

  local check=0 force=0 root=""
  local -a forward=()
  while (($#)); do
    case "$1" in
      --check) check=1 ;;
      --force) force=1 ;;
      --root)
        forward+=("$1")
        if (($# > 1)); then root="$2"; forward+=("$2"); shift; fi
        ;;
      *) forward+=("$1") ;;
    esac
    shift
  done
  set -- ${forward[@]+"${forward[@]}"}

  version_file="$root/usr/local/share/pipanda/VERSION"
  installed=""
  if [[ -r "$version_file" ]]; then
    read -r installed <"$version_file" || true
  fi

  if (( check || (!force && ${#installed}) )); then
    command -v curl >/dev/null || { echo "pipanda: required command missing: curl" >&2; exit 1; }
    api="https://git.hellish.dev/api/v1/repos/adg/pipanda-dashboard/releases/latest"
    latest=""
    if release="$(curl --fail --silent --show-error --location \
      --proto '=https' --proto-redir '=https' --tlsv1.2 --retry 3 "$api")"; then
      if [[ "$release" =~ \"tag_name\":\"v?([0-9][0-9A-Za-z.+-]*)\" ]]; then
        latest="${BASH_REMATCH[1]}"
      fi
    fi
    if [[ -z "$latest" ]]; then
      echo "pipanda: could not determine the latest release version; use --force to install anyway" >&2
      exit 1
    fi

    if (( check )); then
      echo "Installed: ${installed:-none}"
      echo "Latest:    $latest"
      if [[ -n "$installed" ]] && ! newer "$latest" "$installed"; then
        echo "PiPanda is up to date."
      else
        echo "An update is available; run: pipanda update"
      fi
      exit 0
    fi

    if ! newer "$latest" "$installed"; then
      echo "PiPanda $installed is already up to date (latest release: $latest)."
      echo "Use --force to reinstall it."
      exit 0
    fi
    echo "Updating PiPanda $installed -> $latest"
  fi

  for tool in curl sha256sum mktemp; do
    command -v "$tool" >/dev/null || { echo "pipanda: required command missing: $tool" >&2; exit 1; }
  done
  if (( EUID != 0 )); then
    command -v sudo >/dev/null || { echo "pipanda: sudo is required to install" >&2; exit 1; }
  fi

  base="https://git.hellish.dev/adg/pipanda-dashboard/releases/download/latest"
  installer="pipanda-latest-aarch64.run"
  tmp="$(mktemp -d)"
  trap 'rm -rf -- "$tmp"' EXIT

  echo "Downloading the latest PiPanda installer..."
  for file in "$installer" "$installer.sha256"; do
    curl --fail --silent --show-error --location \
      --proto '=https' --proto-redir '=https' --tlsv1.2 --retry 3 \
      --output "$tmp/$file" "$base/$file"
  done

  # Verify only our downloaded file, never paths supplied by a checksum file.
  read -r digest _ <"$tmp/$installer.sha256"
  if [[ ! "$digest" =~ ^[[:xdigit:]]{64}$ ]]; then
    echo "pipanda: invalid installer checksum; nothing was installed" >&2
    exit 1
  fi
  if ! (cd "$tmp" && printf '%s  %s\n' "$digest" "$installer" | sha256sum --check); then
    echo "pipanda: checksum mismatch; nothing was installed. Retry to fetch a matching release pair." >&2
    exit 1
  fi

  if (( EUID == 0 )); then
    bash "$tmp/$installer" "$@"
  else
    sudo bash "$tmp/$installer" "$@"
  fi
)

main "$@"
