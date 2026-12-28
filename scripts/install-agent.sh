#!/usr/bin/env bash
set -euo pipefail

# InfoFlow Linux Sub-Node Agent One-Click Guided Installer
# Supports both interactive guided setup and non-interactive automation.

DEFAULT_MASTER_URL="__DEFAULT_MASTER_URL__"
INSTALL_BIN="/usr/local/bin/infoflow-agent"
CONFIG_DIR="/etc/infoflow-agent"
CONFIG_PATH="${CONFIG_DIR}/config.toml"
SERVICE_NAME="infoflow-agent"
SERVICE_FILE="/etc/systemd/system/${SERVICE_NAME}.service"
PID_FILE="/var/run/infoflow-agent.pid"
LOG_FILE="/var/log/infoflow-agent.log"

MASTER_URL=""
AUTH_CODE=""
NODE_NAME=""
LOCAL_BINARY=""
ALLOW_EXEC=1
ALLOW_TERMINAL=1
ALLOW_FILES=1
AUTO_UPDATE=1
ASSUME_YES=0
ACTION="install"

# Colors when interactive TTY
if [[ -t 1 ]]; then
  C_RESET="\033[0m"
  C_BOLD="\033[1m"
  C_GREEN="\033[32m"
  C_YELLOW="\033[33m"
  C_RED="\033[31m"
  C_CYAN="\033[36m"
else
  C_RESET=""; C_BOLD=""; C_GREEN=""; C_YELLOW=""; C_RED=""; C_CYAN=""
fi

info()  { printf "${C_CYAN}[INFO]${C_RESET} %s\n" "$*"; }
ok()    { printf "${C_GREEN}[ OK ]${C_RESET} %s\n" "$*"; }
warn()  { printf "${C_YELLOW}[WARN]${C_RESET} %s\n" "$*"; }
fail()  { printf "${C_RED}[FAIL]${C_RESET} %s\n" "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
InfoFlow Sub-Node Agent Installer (Linux)

Usage:
  install-agent.sh [options]

Options:
  --master <URL>       Master InfoFlow URL (e.g. https://infoflow.example.com)
  --auth-code <CODE>   Authorization code issued by Master (required to bind)
  --name <NAME>        Display name for this node (defaults to hostname)
  --config <PATH>      Config file path (default: /etc/infoflow-agent/config.toml)
  --binary <PATH>      Use a local pre-downloaded agent binary instead of fetching
  --no-exec            Disable remote command execution on this node
  --no-terminal        Disable interactive WebSSH PTY terminal on this node
  --no-files           Disable remote file manager on this node
  --no-auto-update     Disable automatic agent updates
  --yes, -y            Non-interactive mode (use defaults without prompting)
  --upgrade            Download latest binary and restart agent (keeps existing binding)
  --status             Show current agent installation & daemon status
  --uninstall          Stop service, remove binary and config
  --help, -h           Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --master)       MASTER_URL="${2:-}"; shift 2 ;;
    --auth-code)    AUTH_CODE="${2:-}"; shift 2 ;;
    --name)         NODE_NAME="${2:-}"; shift 2 ;;
    --config)       CONFIG_PATH="${2:-}"; CONFIG_DIR="$(dirname "$CONFIG_PATH")"; shift 2 ;;
    --binary)       LOCAL_BINARY="${2:-}"; shift 2 ;;
    --no-exec)      ALLOW_EXEC=0; shift ;;
    --no-terminal)  ALLOW_TERMINAL=0; shift ;;
    --no-files)     ALLOW_FILES=0; shift ;;
    --no-auto-update) AUTO_UPDATE=0; shift ;;
    --yes|-y)       ASSUME_YES=1; shift ;;
    --upgrade)      ACTION="upgrade"; shift ;;
    --status)       ACTION="status"; shift ;;
    --uninstall)    ACTION="uninstall"; shift ;;
    --help|-h)      usage; exit 0 ;;
    *)              fail "Unknown option: $1 (try --help)" ;;
  esac
done

require_root() {
  if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    fail "Please run as root (or with sudo)."
  fi
}

detect_arch() {
  local machine
  machine="$(uname -m)"
  case "$machine" in
    x86_64|amd64)   echo "amd64" ;;
    aarch64|arm64)  echo "arm64" ;;
    *) fail "Unsupported CPU architecture: ${machine}. Supported: x86_64 (amd64), aarch64 (arm64)." ;;
  esac
}

has_systemd() {
  [[ -d /run/systemd/system ]] && command -v systemctl >/dev/null 2>&1
}

stop_daemon() {
  if has_systemd && [[ -f "$SERVICE_FILE" ]]; then
    systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
  fi
  if [[ -f "$PID_FILE" ]]; then
    local old_pid
    old_pid="$(cat "$PID_FILE" 2>/dev/null || true)"
    if [[ -n "$old_pid" ]] && kill -0 "$old_pid" 2>/dev/null; then
      kill "$old_pid" 2>/dev/null || true
      sleep 1
      kill -9 "$old_pid" 2>/dev/null || true
    fi
    rm -f "$PID_FILE"
  fi
}

start_daemon() {
  if has_systemd; then
    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=InfoFlow Sub-Node Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${INSTALL_BIN} run --config ${CONFIG_PATH}
Restart=always
RestartSec=5
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable "$SERVICE_NAME" >/dev/null 2>&1 || true
    systemctl restart "$SERVICE_NAME"
    sleep 1
    if systemctl is-active --quiet "$SERVICE_NAME"; then
      ok "systemd service '${SERVICE_NAME}' is active and running."
    else
      warn "systemd service failed to become active. Check: journalctl -u ${SERVICE_NAME} -n 30"
    fi
  else
    info "systemd not detected (container/minimal Linux); starting background daemon..."
    mkdir -p "$(dirname "$PID_FILE")" "$(dirname "$LOG_FILE")"
    nohup "$INSTALL_BIN" run --config "$CONFIG_PATH" >> "$LOG_FILE" 2>&1 < /dev/null &
    local pid=$!
    echo "$pid" > "$PID_FILE"
    sleep 1
    if kill -0 "$pid" 2>/dev/null; then
      ok "Agent daemon started in background (PID ${pid}, log: ${LOG_FILE})."
    else
      cat "$LOG_FILE" >&2 || true
      fail "Agent daemon failed to stay running."
    fi
  fi
}

do_status() {
  if [[ -x "$INSTALL_BIN" ]]; then
    ok "Binary: ${INSTALL_BIN} ($("$INSTALL_BIN" --version 2>/dev/null || echo 'unknown'))"
  else
    warn "Binary not installed at ${INSTALL_BIN}"
  fi
  if [[ -f "$CONFIG_PATH" ]]; then
    ok "Config: ${CONFIG_PATH} (mode: $(stat -c '%a' "$CONFIG_PATH" 2>/dev/null || echo '?'))"
  else
    warn "Config not found at ${CONFIG_PATH}"
  fi
  if has_systemd && [[ -f "$SERVICE_FILE" ]]; then
    systemctl status "$SERVICE_NAME" --no-pager || true
  elif [[ -f "$PID_FILE" ]]; then
    local pid
    pid="$(cat "$PID_FILE" 2>/dev/null || true)"
    if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
      ok "Background daemon running (PID ${pid})"
    else
      warn "Stale PID file (${pid}); daemon not running."
    fi
  else
    warn "Daemon not running."
  fi
}

do_uninstall() {
  require_root
  info "Stopping InfoFlow agent..."
  stop_daemon
  if has_systemd && [[ -f "$SERVICE_FILE" ]]; then
    systemctl disable "$SERVICE_NAME" >/dev/null 2>&1 || true
    rm -f "$SERVICE_FILE"
    systemctl daemon-reload >/dev/null 2>&1 || true
  fi
  rm -f "$INSTALL_BIN" "${INSTALL_BIN}.bak" "$PID_FILE"
  rm -rf "$CONFIG_DIR"
  ok "InfoFlow agent completely uninstalled."
}

json_get() {
  local json="$1" key="$2"
  if command -v python3 >/dev/null 2>&1; then
    python3 -c 'import json,sys; d=json.loads(sys.argv[1]); k=sys.argv[2].split("."); 
for p in k: d=d.get(p, {}) if isinstance(d, dict) else ""
print(d if isinstance(d, str) else "")' "$json" "$key"
  elif command -v jq >/dev/null 2>&1; then
    printf '%s' "$json" | jq -r ".${key} // empty"
  else
    # Fallback regex extraction for simple flat/nested JSON strings (unescape \u0026)
    printf '%s' "$json" | tr -d '\n' | sed -n "s/.*\"${key##*.}\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" | head -n 1 | sed 's/\\u0026/\&/g'
  fi
}

download_binary() {
  local master="$1" arch="$2" dest="$3"
  local meta_url="${master}/api/v1/agent/releases/latest?os=linux&arch=${arch}"
  info "Querying latest release from ${meta_url}..."
  local resp
  resp="$(curl -fsSL "$meta_url")" || fail "Failed to fetch release metadata from ${meta_url}"

  local dl_url expected_sha version
  dl_url="$(json_get "$resp" "data.download_url")"
  expected_sha="$(json_get "$resp" "data.release.sha256")"
  version="$(json_get "$resp" "data.release.version")"

  [[ -n "$dl_url" ]] || fail "Master returned no download_url for linux/${arch}. Upload a release in Nodes -> Releases first."
  [[ -n "$expected_sha" ]] || fail "Master returned no SHA-256 checksum for release."

  info "Downloading infoflow-agent v${version:-unknown} (${arch})..."
  local tmp="${dest}.tmp.$$"
  curl -fsSL -o "$tmp" "$dl_url" || { rm -f "$tmp"; fail "Binary download failed."; }

  if command -v sha256sum >/dev/null 2>&1; then
    local actual_sha
    actual_sha="$(sha256sum "$tmp" | awk '{print $1}')"
    if [[ "${actual_sha,,}" != "${expected_sha,,}" ]]; then
      rm -f "$tmp"
      fail "SHA-256 verification failed! expected=${expected_sha} actual=${actual_sha}"
    fi
    ok "SHA-256 checksum verified (${actual_sha:0:16}...)."
  else
    warn "sha256sum not found; skipping checksum verification."
  fi

  chmod 0755 "$tmp"
  if ! "$tmp" --version >/dev/null 2>&1; then
    rm -f "$tmp"
    fail "Downloaded binary failed '--version' smoke check."
  fi
  mv -f "$tmp" "$dest"
  ok "Installed binary to ${dest} ($("$dest" --version))."
}

if [[ "$ACTION" == "status" ]]; then
  do_status
  exit 0
fi

if [[ "$ACTION" == "uninstall" ]]; then
  do_uninstall
  exit 0
fi

require_root
ARCH="$(detect_arch)"
[[ "$(uname -s)" == "Linux" ]] || fail "This installer currently supports Linux only."

if [[ "$ACTION" == "upgrade" ]]; then
  if [[ -z "$MASTER_URL" && -f "$CONFIG_PATH" ]]; then
    MASTER_URL="$(grep -E '^master_url[[:space:]]*=' "$CONFIG_PATH" | head -n 1 | sed -E 's/^[^"]*"([^"]*)".*/\1/')"
  fi
  [[ -n "$MASTER_URL" ]] || fail "Could not determine master URL. Pass --master <URL>."
  MASTER_URL="${MASTER_URL%/}"
  if [[ -n "$LOCAL_BINARY" ]]; then
    cp -f "$LOCAL_BINARY" "${INSTALL_BIN}.tmp.$$"
    chmod 0755 "${INSTALL_BIN}.tmp.$$"
    mv -f "${INSTALL_BIN}.tmp.$$" "$INSTALL_BIN"
  else
    download_binary "$MASTER_URL" "$ARCH" "$INSTALL_BIN"
  fi
  start_daemon
  ok "Upgrade completed."
  exit 0
fi

# --- Guided Install Flow ---
if [[ "$ASSUME_YES" -eq 0 ]]; then
  printf "\n${C_BOLD}${C_CYAN}=== InfoFlow Sub-Node Agent Guided Installer ===${C_RESET}\n\n"
fi

# Read interactive input from /dev/tty when piped through curl | bash
prompt_var() {
  local prompt="$1" default="$2" secret="${3:-0}" val=""
  if [[ -r /dev/tty ]]; then
    if [[ "$secret" -eq 1 ]]; then
      read -r -s -p "$prompt" val </dev/tty
      echo "" >/dev/tty
    else
      read -r -p "$prompt" val </dev/tty
    fi
  fi
  if [[ -z "$val" ]]; then
    echo "$default"
  else
    echo "$val"
  fi
}

if [[ -z "$MASTER_URL" ]]; then
  if [[ "$DEFAULT_MASTER_URL" == __DEFAULT_*__ ]]; then
    DEFAULT_MASTER_URL=""
  fi
  if [[ "$ASSUME_YES" -eq 1 && -n "$DEFAULT_MASTER_URL" ]]; then
    MASTER_URL="$DEFAULT_MASTER_URL"
  else
    MASTER_URL="$(prompt_var "Master URL [${DEFAULT_MASTER_URL}]: " "$DEFAULT_MASTER_URL")"
  fi
fi
MASTER_URL="${MASTER_URL%/}"
[[ -n "$MASTER_URL" ]] || fail "Master URL is required (--master <URL>)."
[[ "$MASTER_URL" == http://* || "$MASTER_URL" == https://* ]] || fail "Master URL must start with http:// or https://"

if [[ -z "$AUTH_CODE" ]]; then
  if [[ "$ASSUME_YES" -eq 1 ]]; then
    fail "Authorization code is required (--auth-code <CODE>). Generate one in InfoFlow -> Nodes -> Auth Codes."
  fi
  AUTH_CODE="$(prompt_var "Master Authorization Code (required, starts with ifac_): " "" 1)"
fi
[[ -n "$AUTH_CODE" ]] || fail "Authorization code cannot be empty."

DEFAULT_NAME="$(hostname 2>/dev/null || echo 'linux-node')"
if [[ -z "$NODE_NAME" ]]; then
  if [[ "$ASSUME_YES" -eq 1 ]]; then
    NODE_NAME="$DEFAULT_NAME"
  else
    NODE_NAME="$(prompt_var "Node Name [${DEFAULT_NAME}]: " "$DEFAULT_NAME")"
  fi
fi

if [[ "$ASSUME_YES" -eq 0 ]]; then
  ans="$(prompt_var "Enable automatic updates? [Y/n]: " "Y")"
  [[ "${ans,,}" == "n"* ]] && AUTO_UPDATE=0
  ans="$(prompt_var "Allow remote command execution? [Y/n]: " "Y")"
  [[ "${ans,,}" == "n"* ]] && ALLOW_EXEC=0
  ans="$(prompt_var "Allow WebSSH interactive terminal? [Y/n]: " "Y")"
  [[ "${ans,,}" == "n"* ]] && ALLOW_TERMINAL=0
  ans="$(prompt_var "Allow remote file management? [Y/n]: " "Y")"
  [[ "${ans,,}" == "n"* ]] && ALLOW_FILES=0
fi

# Stop any previous instance before replacing binary
stop_daemon

if [[ -n "$LOCAL_BINARY" ]]; then
  [[ -f "$LOCAL_BINARY" ]] || fail "Local binary not found: ${LOCAL_BINARY}"
  install -m 0755 "$LOCAL_BINARY" "$INSTALL_BIN"
  ok "Installed local binary to ${INSTALL_BIN} ($("$INSTALL_BIN" --version 2>/dev/null || echo 'unknown'))."
else
  download_binary "$MASTER_URL" "$ARCH" "$INSTALL_BIN"
fi

mkdir -p "$CONFIG_DIR"
chmod 0700 "$CONFIG_DIR"

ENROLL_ARGS=(
  enroll
  --master "$MASTER_URL"
  --auth-code "$AUTH_CODE"
  --name "$NODE_NAME"
  --config "$CONFIG_PATH"
)
[[ "$ALLOW_EXEC" -eq 0 ]] && ENROLL_ARGS+=(--no-exec)
[[ "$ALLOW_TERMINAL" -eq 0 ]] && ENROLL_ARGS+=(--no-terminal)
[[ "$ALLOW_FILES" -eq 0 ]] && ENROLL_ARGS+=(--no-files)
[[ "$AUTO_UPDATE" -eq 0 ]] && ENROLL_ARGS+=(--no-auto-update)

info "Binding node '${NODE_NAME}' to ${MASTER_URL}..."
"$INSTALL_BIN" "${ENROLL_ARGS[@]}" || fail "Enrollment with master failed. Verify your authorization code is valid, unexpired, and unused."
chmod 0600 "$CONFIG_PATH"
ok "Node bound and config saved securely (mode 0600) at ${CONFIG_PATH}."

start_daemon

printf "\n${C_GREEN}${C_BOLD}Installation complete!${C_RESET}\n"
printf "  Node name : %s\n" "$NODE_NAME"
printf "  Master    : %s\n" "$MASTER_URL"
printf "  Binary    : %s\n" "$INSTALL_BIN"
printf "  Config    : %s\n\n" "$CONFIG_PATH"
