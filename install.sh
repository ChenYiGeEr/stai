#!/usr/bin/env bash
set -euo pipefail

# Install stai — AI companion for SourceTree git workflows.
# Prefers prebuilt GitHub Release binaries (verified with SHA-256) and falls
# back to `go install` when no matching binary is available or --from-source
# is passed. Safe to re-run.

DEFAULT_VERSION="v0.1.0"
REPO="github.com/ChenYiGeEr/stai"

DRY_RUN=false
FROM_SOURCE=false
for arg in "$@"; do
  case "$arg" in
    --dry-run|-n)
      DRY_RUN=true
      ;;
    --from-source)
      FROM_SOURCE=true
      ;;
    -h|--help)
      echo "Usage: ./install.sh [--dry-run|-n] [--from-source]"
      echo "Env:   STAI_VERSION=vX.Y.Z (default: latest GitHub release, fallback ${DEFAULT_VERSION})"
      exit 0
      ;;
    *)
      echo "Unknown option: $arg" >&2
      exit 2
      ;;
  esac
done

resolve_latest_version() {
  if [ -n "${STAI_VERSION:-}" ]; then
    echo "$STAI_VERSION"
    return 0
  fi
  if $DRY_RUN || ! command -v curl >/dev/null 2>&1; then
    echo "$DEFAULT_VERSION"
    return 0
  fi
  local tag=""
  tag="$(curl -fsSL --max-time 5 "https://api.github.com/repos/ChenYiGeEr/stai/releases/latest" 2>/dev/null \
    | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1 || true)"
  case "$tag" in
    v[0-9]*) echo "$tag" ;;
    *)       echo "$DEFAULT_VERSION" ;;
  esac
}

VERSION="$(resolve_latest_version)"
RELEASE_BASE="https://github.com/ChenYiGeEr/stai/releases/download/${VERSION}"

# Colors (only when stdout is a terminal)
RED=''
GREEN=''
YELLOW=''
RESET=''
if [ -t 1 ]; then
  RED='\033[0;31m'
  GREEN='\033[0;32m'
  YELLOW='\033[1;33m'
  RESET='\033[0m'
fi

log()  { echo -e "${GREEN}[stai]${RESET} $*"; }
warn() { echo -e "${YELLOW}[stai]${RESET} $*"; }
err()  { echo -e "${RED}[stai]${RESET} $*" >&2; }

# Find a writable directory that is already in PATH.
# Prefer user-local directories so sudo is not required.
find_install_dir() {
  local dirs=("$HOME/.local/bin" "$HOME/bin" "/usr/local/bin")
  for d in "${dirs[@]}"; do
    case ":$PATH:" in
      *":$d:"*)
        if [ -d "$d" ] && [ -w "$d" ]; then
          echo "$d"
          return 0
        fi
        if mkdir -p "$d" 2>/dev/null && [ -w "$d" ]; then
          echo "$d"
          return 0
        fi
        ;;
    esac
  done
  return 1
}

detect_platform() {
  local os arch
  os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  arch="$(uname -m)"
  case "$os" in
    darwin|linux) ;;
    *) return 1 ;;
  esac
  case "$arch" in
    arm64|aarch64) arch="arm64" ;;
    x86_64|amd64)  arch="amd64" ;;
    *) return 1 ;;
  esac
  echo "${os}-${arch}"
}

verify_sha256() {
  local file="$1" expected="$2" actual=""
  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "$file" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    actual="$(shasum -a 256 "$file" | awk '{print $1}')"
  else
    warn "Neither sha256sum nor shasum found; skipping checksum verification."
    return 0
  fi
  if [ "$actual" != "$expected" ]; then
    err "Checksum mismatch for $file (expected $expected, got $actual)"
    return 1
  fi
}

install_prebuilt() (
  local platform="$1"
  local archive="stai-${VERSION}-${platform}.tar.gz"
  local url="${RELEASE_BASE}/${archive}"
  local sums_url="${RELEASE_BASE}/checksums.txt"

  if $DRY_RUN; then
    log "[dry-run] Would try prebuilt release: $url -> $INSTALL_DIR/stai"
    exit 0
  fi
  command -v curl >/dev/null 2>&1 || exit 1
  command -v tar >/dev/null 2>&1 || exit 1

  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "$tmpdir"' EXIT

  log "Downloading prebuilt stai ${VERSION} (${platform})..."
  if ! curl -fsSL "$url" -o "${tmpdir}/${archive}" 2>/dev/null; then
    exit 1
  fi
  if ! curl -fsSL "$sums_url" -o "${tmpdir}/checksums.txt" 2>/dev/null; then
    warn "Could not download checksums.txt; refusing unverified binary."
    exit 1
  fi
  local expected
  expected="$(awk -v f="$archive" '$2 == f {print $1}' "${tmpdir}/checksums.txt")"
  if [ -z "$expected" ]; then
    warn "No checksum entry found for ${archive}; refusing unverified binary."
    exit 1
  fi
  verify_sha256 "${tmpdir}/${archive}" "$expected" || exit 1

  tar -xzf "${tmpdir}/${archive}" -C "$tmpdir"
  [ -f "${tmpdir}/stai" ] || exit 1
  chmod 0755 "${tmpdir}/stai"
  mv "${tmpdir}/stai" "$INSTALL_DIR/stai"
  exit 0
)

install_from_source() {
  if ! command -v go >/dev/null 2>&1; then
    err "Go is not installed. stai requires Go 1.23+ to build from source."
    err "Install Go from https://go.dev/dl/ or via your package manager, then re-run this installer."
    exit 1
  fi

  local go_version required
  go_version="$(go version | awk '{print $3}' | sed 's/^go//')"
  required="1.23.0"
  if [ "$(printf '%s\n' "$required" "$go_version" | sort -V | head -n1)" != "$required" ]; then
    err "Go $go_version is too old. stai requires Go 1.23+."
    exit 1
  fi

  if $DRY_RUN; then
    log "[dry-run] Would install stai $VERSION to $INSTALL_DIR/stai"
    log "[dry-run] Would run: GOBIN=$INSTALL_DIR go install $REPO/cmd/stai@$VERSION"
    exit 0
  fi

  log "Installing stai $VERSION from source to $INSTALL_DIR ..."
  GOBIN="$INSTALL_DIR" go install "$REPO/cmd/stai@$VERSION"
}

INSTALL_DIR=$(find_install_dir) || {
  err "Could not find a writable directory in PATH to install stai."
  err "Tried: ~/.local/bin, ~/bin, /usr/local/bin"
  err "Add one of these to your PATH, or run this script from a directory you can write to."
  exit 1
}

INSTALLED=false
if ! $FROM_SOURCE; then
  if PLATFORM="$(detect_platform)"; then
    if install_prebuilt "$PLATFORM"; then
      INSTALLED=true
      if $DRY_RUN; then
        log "[dry-run] Fallback if release asset is unavailable: GOBIN=$INSTALL_DIR go install $REPO/cmd/stai@$VERSION"
        exit 0
      fi
    else
      warn "Prebuilt binary unavailable for ${PLATFORM}; falling back to go install..."
    fi
  fi
fi

if ! $INSTALLED; then
  install_from_source
fi

if [ ! -f "$INSTALL_DIR/stai" ]; then
  err "Installation failed: $INSTALL_DIR/stai was not created."
  err "Make sure your Go install path matches the selected directory."
  exit 1
fi

log "stai $VERSION installed to $INSTALL_DIR/stai"
log "Run 'stai doctor' to verify the setup."
log "Run 'stai install' in a git repository to set up hooks and SourceTree custom actions."
