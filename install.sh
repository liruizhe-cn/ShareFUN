#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# ShareFUN 2.0 — One-Line Interactive / Automated Installer
# Supports: macOS (Apple Silicon / Intel) & Linux (x86_64)
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/liruizhe-cn/ShareFUN/main/install.sh | bash
# China / mirror accelerated:
#   GH_PROXY=https://gh-proxy.com/ curl -fsSL https://gh-proxy.com/https://raw.githubusercontent.com/liruizhe-cn/ShareFUN/main/install.sh | GH_PROXY=https://gh-proxy.com/ bash
# ==============================================================================

SHAREFUN_REPO="${SHAREFUN_REPO:-liruizhe-cn/ShareFUN}"
SHAREFUN_VERSION="${SHAREFUN_VERSION:-v2.0.0}"
SHAREFUN_PORT="${SHAREFUN_PORT:-18090}"
GH_PROXY="${GH_PROXY:-}"
SHAREFUN_AUTO_START="${SHAREFUN_AUTO_START:-}"
SHAREFUN_INSTALL_SYSTEMD="${SHAREFUN_INSTALL_SYSTEMD:-}"

BOLD="\033[1m"
CYAN="\033[36m"
GREEN="\033[32m"
YELLOW="\033[33m"
RED="\033[31m"
RESET="\033[0m"

info()  { printf "${CYAN}[ShareFUN]${RESET} %s\n" "$*"; }
ok()    { printf "${GREEN}[  OK  ]${RESET} %s\n" "$*"; }
warn()  { printf "${YELLOW}[ WARN ]${RESET} %s\n" "$*"; }
err()   { printf "${RED}[ERROR ]${RESET} %s\n" "$*" >&2; }

SUDO=""
if [ "${EUID:-$(id -u)}" -ne 0 ] && command -v sudo >/dev/null 2>&1; then
  SUDO="sudo"
fi

prompt_yn() {
  local question="$1"
  local default_ans="${2:-y}"
  local reply=""
  if [ -r /dev/tty ]; then
    if [ "$default_ans" = "y" ]; then
      printf "${BOLD}%s [Y/n]: ${RESET}" "$question" >/dev/tty
    else
      printf "${BOLD}%s [y/N]: ${RESET}" "$question" >/dev/tty
    fi
    IFS= read -r reply </dev/tty || reply=""
  fi
  reply="${reply:-$default_ans}"
  case "$reply" in
    [Yy]|[Yy][Ee][Ss]) return 0 ;;
    *) return 1 ;;
  esac
}

install_pkg() {
  local pkg="$1"
  local os_name="$2"
  info "Installing missing dependency: ${pkg} ..."
  if [ "$os_name" = "Darwin" ]; then
    if command -v brew >/dev/null 2>&1; then
      brew install "$pkg"
    else
      warn "Homebrew not found. Installing Homebrew or please install '${pkg}' manually."
      return 1
    fi
  elif command -v apt-get >/dev/null 2>&1; then
    $SUDO apt-get update -qq
    $SUDO apt-get install -y -qq "$pkg"
  elif command -v dnf >/dev/null 2>&1; then
    $SUDO dnf install -y -q "$pkg"
  elif command -v yum >/dev/null 2>&1; then
    $SUDO yum install -y -q "$pkg"
  elif command -v apk >/dev/null 2>&1; then
    $SUDO apk add --no-cache "$pkg"
  elif command -v pacman >/dev/null 2>&1; then
    $SUDO pacman -Sy --noconfirm "$pkg"
  else
    err "No supported package manager found to auto-install '${pkg}'. Please install it manually and re-run."
    return 1
  fi
}

ensure_dependencies() {
  local os_name="$1"
  local missing=()

  command -v curl >/dev/null 2>&1 || missing+=("curl")
  command -v unzip >/dev/null 2>&1 || missing+=("unzip")
  if ! command -v sha256sum >/dev/null 2>&1 && ! command -v shasum >/dev/null 2>&1; then
    if [ "$os_name" = "Linux" ]; then
      missing+=("coreutils")
    fi
  fi

  if [ "${#missing[@]}" -gt 0 ]; then
    info "Detected missing dependencies: ${missing[*]}"
    for pkg in "${missing[@]}"; do
      install_pkg "$pkg" "$os_name"
    done
    ok "Dependencies installed."
  fi
}

download_with_fallback() {
  local url="$1"
  local out="$2"
  local mirrors=()

  if [ -n "$GH_PROXY" ]; then
    mirrors+=("${GH_PROXY%/}/${url}")
  fi
  mirrors+=("$url")
  if [ -z "$GH_PROXY" ]; then
    mirrors+=("https://gh-proxy.com/${url}")
    mirrors+=("https://mirror.ghproxy.com/${url}")
  fi

  for candidate in "${mirrors[@]}"; do
    info "Downloading: ${candidate}"
    if curl -fL --connect-timeout 15 --retry 2 --progress-bar -o "$out" "$candidate"; then
      ok "Download succeeded."
      return 0
    fi
    warn "Download failed from ${candidate}, trying next source..."
  done

  err "Failed to download ShareFUN release archive from all sources."
  return 1
}

main() {
  printf "\n${BOLD}${CYAN}ShareFUN 2.0 Installer${RESET} (${SHAREFUN_VERSION})\n\n"

  OS="$(uname -s)"
  ARCH="$(uname -m)"

  case "$OS" in
    Darwin)
      case "$ARCH" in
        arm64|aarch64) BIN_REL="bin/sharefun-darwin-arm64" ;;
        x86_64|amd64)  BIN_REL="bin/sharefun-darwin-amd64" ;;
        *) err "Unsupported macOS architecture: ${ARCH}"; exit 1 ;;
      esac
      ASSET_NAME="ShareFUN-2.0-Release-Mac.zip"
      DEFAULT_INSTALL_DIR="${HOME}/.sharefun"
      DEFAULT_DATA_DIR="${HOME}/Library/Application Support/ShareFUN/data"
      ;;
    Linux)
      case "$ARCH" in
        x86_64|amd64)
          BIN_REL="bin/sharefun"
          ASSET_NAME="ShareFUN-2.0-Release-Linux-x64.zip"
          ;;
        arm64|aarch64)
          warn "Prebuilt v2.0.0 Linux binary is currently x86_64 only."
          info "On Linux arm64, you can deploy in one step with Docker Compose:"
          printf "\n  git clone https://github.com/%s.git && cd ShareFUN && cp .env.example .env && docker compose up -d --build\n\n" "$SHAREFUN_REPO"
          exit 1
          ;;
        *)
          err "Unsupported Linux architecture: ${ARCH}"
          exit 1
          ;;
      esac
      if [ "${EUID:-$(id -u)}" -eq 0 ]; then
        DEFAULT_INSTALL_DIR="/opt/sharefun"
        DEFAULT_DATA_DIR="/var/lib/sharefun"
      else
        DEFAULT_INSTALL_DIR="${HOME}/.sharefun"
        DEFAULT_DATA_DIR="${HOME}/.sharefun/data"
      fi
      ;;
    *)
      err "Unsupported OS: ${OS}. Please use Docker Compose on Windows/WSL or other platforms."
      exit 1
      ;;
  esac

  INSTALL_DIR="${SHAREFUN_INSTALL_DIR:-$DEFAULT_INSTALL_DIR}"
  DATA_DIR="${SHAREFUN_DATA_DIR:-$DEFAULT_DATA_DIR}"

  info "Detected system: ${OS} (${ARCH})"
  ensure_dependencies "$OS"

  TMP_DIR="$(mktemp -d)"
  trap 'rm -rf "$TMP_DIR"' EXIT

  DOWNLOAD_URL="https://github.com/${SHAREFUN_REPO}/releases/download/${SHAREFUN_VERSION}/${ASSET_NAME}"
  ARCHIVE_PATH="${TMP_DIR}/${ASSET_NAME}"
  download_with_fallback "$DOWNLOAD_URL" "$ARCHIVE_PATH"

  info "Extracting archive..."
  mkdir -p "${TMP_DIR}/extract"
  unzip -q "$ARCHIVE_PATH" -d "${TMP_DIR}/extract"

  # Unwrap single top-level directory if present
  SRC_DIR="${TMP_DIR}/extract"
  FIRST_ENTRY="$(find "$SRC_DIR" -mindepth 1 -maxdepth 1 -type d | head -n 1 || true)"
  if [ -n "$FIRST_ENTRY" ] && [ -f "${FIRST_ENTRY}/${BIN_REL}" ]; then
    SRC_DIR="$FIRST_ENTRY"
  fi

  if [ ! -f "${SRC_DIR}/${BIN_REL}" ]; then
    err "Expected binary '${BIN_REL}' not found inside archive."
    exit 1
  fi

  info "Installing to ${INSTALL_DIR} ..."
  mkdir -p "$INSTALL_DIR" "$DATA_DIR"
  chmod 700 "$DATA_DIR"
  cp -R "${SRC_DIR}/." "$INSTALL_DIR/"
  chmod +x "${INSTALL_DIR}/${BIN_REL}"
  if [ -d "${INSTALL_DIR}/deploy" ]; then
    chmod +x "${INSTALL_DIR}"/deploy/*.sh 2>/dev/null || true
  fi

  if [ "$OS" = "Darwin" ]; then
    info "Clearing macOS Gatekeeper quarantine attribute..."
    xattr -dr com.apple.quarantine "$INSTALL_DIR" 2>/dev/null || true
  fi

  # Create convenient start & stop scripts
  cat > "${INSTALL_DIR}/start.sh" <<EOF
#!/usr/bin/env bash
set -euo pipefail
export SHAREFUN_LISTEN_ADDR="\${SHAREFUN_LISTEN_ADDR:-127.0.0.1:${SHAREFUN_PORT}}"
export SHAREFUN_DATA_DIR="\${SHAREFUN_DATA_DIR:-${DATA_DIR}}"
export SHAREFUN_TRUSTED_PROXIES="\${SHAREFUN_TRUSTED_PROXIES:-127.0.0.1/32,::1/128}"
exec "${INSTALL_DIR}/${BIN_REL}" serve
EOF
  chmod +x "${INSTALL_DIR}/start.sh"

  cat > "${INSTALL_DIR}/stop.sh" <<EOF
#!/usr/bin/env bash
set -euo pipefail
PID_FILE="${INSTALL_DIR}/sharefun.pid"
if [ -f "\$PID_FILE" ]; then
  PID="\$(cat "\$PID_FILE")"
  if kill -0 "\$PID" 2>/dev/null; then
    kill "\$PID"
    rm -f "\$PID_FILE"
    echo "ShareFUN stopped (PID \$PID)."
    exit 0
  fi
  rm -f "\$PID_FILE"
fi
echo "ShareFUN is not running."
EOF
  chmod +x "${INSTALL_DIR}/stop.sh"

  ok "Installed ShareFUN binary: ${INSTALL_DIR}/${BIN_REL}"
  "${INSTALL_DIR}/${BIN_REL}" version || true

  # Optional systemd setup on Linux
  STARTED=0
  if [ "$OS" = "Linux" ] && command -v systemctl >/dev/null 2>&1 && { [ "${EUID:-$(id -u)}" -eq 0 ] || [ -n "$SUDO" ]; }; then
    DO_SYSTEMD=0
    if [ "$SHAREFUN_INSTALL_SYSTEMD" = "1" ]; then
      DO_SYSTEMD=1
    elif [ "$SHAREFUN_INSTALL_SYSTEMD" != "0" ] && prompt_yn "Install and start ShareFUN as a systemd background service?" "y"; then
      DO_SYSTEMD=1
    fi

    if [ "$DO_SYSTEMD" -eq 1 ]; then
      info "Configuring systemd service..."
      if ! id -u sharefun >/dev/null 2>&1; then
        $SUDO useradd --system --user-group --home-dir /var/lib/sharefun --shell /usr/sbin/nologin sharefun
      fi
      $SUDO install -d -m 700 -o sharefun -g sharefun /var/lib/sharefun
      DATA_DIR="/var/lib/sharefun"
      if [ ! -f /etc/sharefun.env ]; then
        $SUDO install -m 600 "${INSTALL_DIR}/deploy/sharefun.env.example" /etc/sharefun.env
      else
        warn "/etc/sharefun.env already exists — keeping your existing configuration."
      fi
      sed "s|/opt/sharefun/bin/sharefun|${INSTALL_DIR}/${BIN_REL}|g" "${INSTALL_DIR}/deploy/sharefun.service" > "${TMP_DIR}/sharefun.service"
      $SUDO install -m 644 "${TMP_DIR}/sharefun.service" /etc/systemd/system/sharefun.service
      $SUDO systemctl daemon-reload
      $SUDO systemctl enable --now sharefun
      STARTED=1
      ok "systemd service 'sharefun' is enabled and running."
    fi
  fi

  # Otherwise start locally in background if user agrees
  if [ "$STARTED" -eq 0 ]; then
    DO_START=0
    if [ "$SHAREFUN_AUTO_START" = "1" ]; then
      DO_START=1
    elif [ "$SHAREFUN_AUTO_START" != "0" ] && prompt_yn "Start ShareFUN now on http://127.0.0.1:${SHAREFUN_PORT}?" "y"; then
      DO_START=1
    fi

    if [ "$DO_START" -eq 1 ]; then
      info "Starting ShareFUN in background..."
      nohup "${INSTALL_DIR}/start.sh" > "${INSTALL_DIR}/sharefun.log" 2>&1 &
      echo $! > "${INSTALL_DIR}/sharefun.pid"
      STARTED=1
    fi
  fi

  # Healthcheck wait
  if [ "$STARTED" -eq 1 ]; then
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      if "${INSTALL_DIR}/${BIN_REL}" healthcheck --url "http://127.0.0.1:${SHAREFUN_PORT}/api/ready" --timeout 2s >/dev/null 2>&1; then
        ok "ShareFUN is healthy and ready!"
        break
      fi
      sleep 1
    done
  fi

  printf "\n${BOLD}${GREEN}==============================================================${RESET}\n"
  printf "${BOLD} ShareFUN 2.0 Installation Complete!${RESET}\n"
  printf "${GREEN}==============================================================${RESET}\n"
  printf "  Install Dir : %s\n" "$INSTALL_DIR"
  printf "  Data Dir    : %s\n" "$DATA_DIR"
  printf "  Web URL     : ${CYAN}http://127.0.0.1:%s${RESET}\n" "$SHAREFUN_PORT"
  printf "  Setup Page  : ${CYAN}http://127.0.0.1:%s/setup${RESET}\n" "$SHAREFUN_PORT"
  printf "\n  ${BOLD}First-time Admin Setup Token:${RESET}\n"
  if [ "$DATA_DIR" = "/var/lib/sharefun" ] && [ -n "$SUDO" ]; then
    printf "    sudo cat \"%s/meta/.setup-token\"\n" "$DATA_DIR"
  else
    printf "    cat \"%s/meta/.setup-token\"\n" "$DATA_DIR"
  fi
  printf "\n  ${BOLD}Manage Service:${RESET}\n"
  printf "    Start : %s/start.sh\n" "$INSTALL_DIR"
  printf "    Stop  : %s/stop.sh\n" "$INSTALL_DIR"
  printf "    Logs  : %s/sharefun.log\n" "$INSTALL_DIR"
  printf "\n  Tip: For public internet access, put Caddy or Nginx with HTTPS in front\n"
  printf "       (templates included in %s/deploy/).\n\n" "$INSTALL_DIR"
}

main "$@"
