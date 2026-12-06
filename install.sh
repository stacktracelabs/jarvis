#!/usr/bin/env bash
set -euo pipefail

install_jarvis() (
  local platform checksums tmp releases archive
  case "$(uname -s)/$(uname -m)" in
    Darwin/arm64) platform=macos-arm64; checksums=(shasum -a 256) ;;
    Linux/aarch64|Linux/arm64) platform=linux-arm64; checksums=(sha256sum) ;;
    Linux/x86_64) platform=linux-x86_64; checksums=(sha256sum) ;;
    *) echo "Jarvis supports Apple Silicon Macs and Ubuntu on arm64 or x86_64." >&2; return 1 ;;
  esac

  tmp="$(mktemp -d)"
  trap 'rm -rf -- "$tmp"' EXIT
  cd "$tmp"
  releases=https://github.com/stacktracelabs/jarvis/releases/latest/download
  local curl_args=(--fail --silent --show-error --location --retry 2 --proto '=https' --proto-redir '=https')
  if ! curl "${curl_args[@]}" "$releases/SHA256SUMS" -o SHA256SUMS; then
    echo "Could not download SHA256SUMS from the latest Jarvis release." >&2
    return 1
  fi

  awk -v platform="$platform" '$2 ~ ("^jarvis-[a-zA-Z0-9._-]+-" platform "\\.tar\\.gz$") { print; exit }' SHA256SUMS > selected
  if ! read -r _ archive < selected; then
    echo "The latest Jarvis release has no archive for $platform." >&2
    return 1
  fi
  curl "${curl_args[@]}" "$releases/$archive" -o "$archive"
  "${checksums[@]}" -c selected
  tar -xzOf "$archive" jarvis > jarvis
  chmod 0755 jarvis
  ./jarvis install --cli-only
)

install_jarvis
