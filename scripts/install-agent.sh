#!/usr/bin/env bash
set -euo pipefail

# InfoFlow Linux Sub-Node Agent One-Click Guided Installer
# Supports both interactive guided setup and non-interactive automation.

DEFAULT_MASTER_URL="__DEFAULT_MASTER_URL__"
INSTALL_BIN="/usr/local/bin/infoflow-agent"
DEFAULT_CONFIG_DIR="/etc/infoflow-agent"
CONFIG_DIR="${DEFAULT_CONFIG_DIR}"
CONFIG_PATH="${CONFIG_DIR}/config.toml"
SERVICE_NAME="infoflow-agent"
SERVICE_FILE="/etc/systemd/system/${SERVICE_NAME}.service"
PID_FILE="/var/run/infoflow-agent.pid"
LOG_FILE="/var/log/infoflow-agent.log"

MASTER_URL=""
AUTH_CODE="${INFOFLOW_AUTH_CODE:-}"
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
  INFOFLOW_AUTH_CODE=<CODE> install-agent.sh [options]

Options:
  --master <URL>       Master InfoFlow URL (e.g. https://infoflow.example.com)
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
  --uninstall          Stop service, remove binary and default config
  --help, -h           Show this help message

Environment:
  INFOFLOW_AUTH_CODE   Authorization code issued by Master (never pass on CLI)
EOF
}

require_arg() {
  local opt="$1" argc="$2" val="${3:-}"
  if [[ "$argc" -lt 2 || -z "$val" || "$val" == -* ]]; then
    fail "Option ${opt} requires a value."
  fi
}

validate_config_path() {
  local p="$1"
  [[ -n "$p" ]] || fail "--config path cannot be empty."
  [[ "$p" == /* ]] || fail "--config path must be an absolute path: '${p}'"
  [[ "$p" != "/" && "$p" != */ ]] || fail "--config path must point to a file, not a directory: '${p}'"
  case "$p" in
    *[[:space:]]*|*'%'*|*'"'*|*"'"*|*'\\'*)
      fail "Invalid --config path '${p}': must not contain whitespace, newlines, quotes, backslashes, or '%'."
      ;;
  esac
  local base
  base="$(basename "$p")"
  [[ "$base" != "." && "$base" != ".." ]] || fail "Invalid --config path: '${p}'"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --master)       require_arg "$1" "$#" "${2:-}"; MASTER_URL="$2"; shift 2 ;;
    --auth-code)    fail "Do not pass --auth-code on the command line (it leaks via process arguments). Set INFOFLOW_AUTH_CODE in the environment instead." ;;
    --auth-code=*)  fail "Do not pass --auth-code on the command line (it leaks via process arguments). Set INFOFLOW_AUTH_CODE in the environment instead." ;;
    --name)         require_arg "$1" "$#" "${2:-}"; NODE_NAME="$2"; shift 2 ;;
    --config)       require_arg "$1" "$#" "${2:-}"; CONFIG_PATH="$2"; CONFIG_DIR="$(dirname "$CONFIG_PATH")"; shift 2 ;;
    --binary)       require_arg "$1" "$#" "${2:-}"; LOCAL_BINARY="$2"; shift 2 ;;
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

validate_config_path "$CONFIG_PATH"

IS_CUSTOM_CONFIG=0
if [[ "$CONFIG_DIR" != "$DEFAULT_CONFIG_DIR" || "$CONFIG_PATH" != "${DEFAULT_CONFIG_DIR}/config.toml" ]]; then
  IS_CUSTOM_CONFIG=1
fi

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

is_daemon_pid() {
  local pid="$1"
  [[ -n "$pid" && "$pid" =~ ^[0-9]+$ ]] || return 1
  (( 10#$pid > 1 )) || return 1
  kill -0 "$pid" 2>/dev/null || return 1
  if [[ -r "/proc/${pid}/comm" ]]; then
    local comm
    comm="$(cat "/proc/${pid}/comm" 2>/dev/null || true)"
    [[ "$comm" == "$SERVICE_NAME" ]] || return 1
  elif [[ -L "/proc/${pid}/exe" ]]; then
    local exe
    exe="$(readlink "/proc/${pid}/exe" 2>/dev/null || true)"
    exe="${exe% (deleted)}"
    [[ "$(basename "$exe")" == "$SERVICE_NAME" ]] || return 1
  else
    return 1
  fi
  return 0
}

stop_daemon() {
  if has_systemd && [[ -f "$SERVICE_FILE" ]]; then
    systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
  fi
  if [[ -f "$PID_FILE" && ! -L "$PID_FILE" ]]; then
    local old_pid
    old_pid="$(cat "$PID_FILE" 2>/dev/null || true)"
    if is_daemon_pid "$old_pid"; then
      kill "$old_pid" 2>/dev/null || true
      sleep 1
      if is_daemon_pid "$old_pid"; then
        kill -9 "$old_pid" 2>/dev/null || true
      fi
    fi
    rm -f "$PID_FILE"
  fi
}

start_daemon() {
  validate_config_path "$CONFIG_PATH"
  unset INFOFLOW_AUTH_CODE AUTH_CODE
  if has_systemd; then
    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=InfoFlow Sub-Node Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${INSTALL_BIN} run --config "${CONFIG_PATH}"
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
  elif [[ -f "$PID_FILE" && ! -L "$PID_FILE" ]]; then
    local pid
    pid="$(cat "$PID_FILE" 2>/dev/null || true)"
    if is_daemon_pid "$pid"; then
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
  if [[ "$IS_CUSTOM_CONFIG" -eq 0 ]]; then
    rm -f "$CONFIG_PATH"
    if [[ -d "$CONFIG_DIR" && ! -L "$CONFIG_DIR" ]]; then
      case "$CONFIG_DIR" in
        /|/etc|/tmp|/var|/var/tmp|/root|/home|/opt|/usr|/usr/local|/usr/local/etc)
          ;;
        *)
          rmdir "$CONFIG_DIR" 2>/dev/null || true
          ;;
      esac
    fi
  else
    info "Preserving custom config path: ${CONFIG_PATH}"
  fi
  ok "InfoFlow agent completely uninstalled."
}

json_get() {
  local json="$1" key="$2"
  if command -v python3 >/dev/null 2>&1; then
    python3 -c 'import json,sys
d=json.loads(sys.argv[1])
for p in sys.argv[2].split("."):
    d=d.get(p, {}) if isinstance(d, dict) else ""
print(d if isinstance(d, str) else "")' "$json" "$key"
  elif command -v jq >/dev/null 2>&1; then
    printf '%s' "$json" | jq -r ".${key} // empty"
  else
    # Non-greedy first-match extraction for minimal hosts lacking python3/jq (unescapes \u0026)
    local leaf="${key##*.}"
    { printf '%s' "$json" | tr -d '\r\n' | grep -oE "\"${leaf}\"[[:space:]]*:[[:space:]]*\"([^\"\\\\]|\\\\.)*\"" | head -n 1 | sed -E 's/^"[^"]*"[[:space:]]*:[[:space:]]*"(.*)"$/\1/; s/\\u0026/\&/g'; } || true
  fi
}

compute_sha256() {
  local file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$file" | awk '{print $NF}'
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c 'import hashlib,sys
h=hashlib.sha256()
with open(sys.argv[1],"rb") as f:
    for chunk in iter(lambda: f.read(65536), b""):
        h.update(chunk)
print(h.hexdigest())' "$file"
  else
    return 1
  fi
}

install_local_binary() {
  local src="$1" dest="$2"
  [[ -f "$src" ]] || fail "Local binary not found: ${src}"
  local tmp="${dest}.tmp.$$"
  cp -f "$src" "$tmp" || { rm -f "$tmp"; fail "Failed to copy local binary."; }
  chmod 0755 "$tmp"
  if ! "$tmp" --version >/dev/null 2>&1; then
    rm -f "$tmp"
    fail "Local binary failed '--version' smoke check: ${src}"
  fi
  mv -f "$tmp" "$dest"
  ok "Installed local binary to ${dest} ($("$dest" --version))."
}

download_binary() {
  local master="$1" arch="$2" dest="$3"
  local curl_proto='=https,http'
  if [[ "$master" == https://* ]]; then
    curl_proto='=https'
  fi

  local meta_url="${master}/api/v1/agent/releases/latest?os=linux&arch=${arch}"
  info "Querying latest release from ${meta_url}..."
  local resp
  resp="$(curl --proto "$curl_proto" -fsS "$meta_url")" || fail "Failed to fetch release metadata from ${meta_url}"

  local dl_url expected_sha version
  dl_url="$(json_get "$resp" "data.download_url")"
  expected_sha="$(json_get "$resp" "data.release.sha256")"
  version="$(json_get "$resp" "data.release.version")"

  [[ -n "$dl_url" ]] || fail "Master returned no download_url for linux/${arch}. Upload a release in Nodes -> Releases first."
  local expected_prefix="${master}/api/v1/agent/releases/"
  if [[ "$dl_url" != "${expected_prefix}"* ]]; then
    fail "Refusing to download binary from untrusted URL '${dl_url}' (expected prefix '${expected_prefix}')."
  fi
  [[ "$expected_sha" =~ ^[0-9a-fA-F]{64}$ ]] || fail "Master returned invalid SHA-256 checksum for release."

  info "Downloading infoflow-agent v${version:-unknown} (${arch})..."
  local tmp="${dest}.tmp.$$"
  curl --proto "$curl_proto" --proto-redir "$curl_proto" -fsS -o "$tmp" "$dl_url" || { rm -f "$tmp"; fail "Binary download failed."; }

  local actual_sha
  if ! actual_sha="$(compute_sha256 "$tmp")"; then
    rm -f "$tmp"
    fail "No SHA-256 verification tool found (tried sha256sum, shasum, openssl, python3). Refusing to install unverified binary."
  fi
  if [[ ! "$actual_sha" =~ ^[0-9a-fA-F]{64}$ ]]; then
    rm -f "$tmp"
    fail "SHA-256 tool produced invalid digest: ${actual_sha}"
  fi
  local actual_lc expected_lc
  actual_lc="$(printf '%s' "$actual_sha" | tr '[:upper:]' '[:lower:]')"
  expected_lc="$(printf '%s' "$expected_sha" | tr '[:upper:]' '[:lower:]')"
  if [[ "$actual_lc" != "$expected_lc" ]]; then
    rm -f "$tmp"
    fail "SHA-256 verification failed! expected=${expected_sha} actual=${actual_sha}"
  fi
  ok "SHA-256 checksum verified (${actual_lc:0:16}...)."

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
  if [[ -n "$LOCAL_BINARY" ]]; then
    install_local_binary "$LOCAL_BINARY" "$INSTALL_BIN"
  else
    if [[ -z "$MASTER_URL" && -f "$CONFIG_PATH" ]]; then
      MASTER_URL="$(grep -E '^master_url[[:space:]]*=' "$CONFIG_PATH" | head -n 1 | sed -E 's/^[^"]*"([^"]*)".*/\1/' || true)"
    fi
    [[ -n "$MASTER_URL" ]] || fail "Could not determine master URL. Pass --master <URL>."
    MASTER_URL="${MASTER_URL%/}"
    [[ "$MASTER_URL" == http://* || "$MASTER_URL" == https://* ]] || fail "Master URL must start with http:// or https://"
    download_binary "$MASTER_URL" "$ARCH" "$INSTALL_BIN"
  fi
  stop_daemon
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
    fail "Authorization code is required (set INFOFLOW_AUTH_CODE=<CODE>). Generate one in InfoFlow -> Nodes -> Auth Codes."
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
  install_local_binary "$LOCAL_BINARY" "$INSTALL_BIN"
else
  download_binary "$MASTER_URL" "$ARCH" "$INSTALL_BIN"
fi

PREEXISTED_CONFIG=0
if [[ -e "$CONFIG_PATH" || -L "$CONFIG_PATH" ]]; then
  PREEXISTED_CONFIG=1
fi

if [[ ! -d "$CONFIG_DIR" ]]; then
  mkdir -p "$CONFIG_DIR"
  if [[ "$IS_CUSTOM_CONFIG" -eq 0 ]]; then
    chmod 0700 "$CONFIG_DIR"
  fi
elif [[ "$IS_CUSTOM_CONFIG" -eq 0 && ! -L "$CONFIG_DIR" ]]; then
  chmod 0700 "$CONFIG_DIR"
fi

ENROLL_ARGS=(
  enroll
  --master "$MASTER_URL"
  --name "$NODE_NAME"
  --config "$CONFIG_PATH"
)
[[ "$ALLOW_EXEC" -eq 0 ]] && ENROLL_ARGS+=(--no-exec)
[[ "$ALLOW_TERMINAL" -eq 0 ]] && ENROLL_ARGS+=(--no-terminal)
[[ "$ALLOW_FILES" -eq 0 ]] && ENROLL_ARGS+=(--no-files)
[[ "$AUTO_UPDATE" -eq 0 ]] && ENROLL_ARGS+=(--no-auto-update)

info "Binding node '${NODE_NAME}' to ${MASTER_URL}..."
(
  umask 077
  INFOFLOW_AUTH_CODE="$AUTH_CODE" "$INSTALL_BIN" "${ENROLL_ARGS[@]}"
) || fail "Enrollment with master failed. Verify your authorization code is valid, unexpired, and unused."
unset AUTH_CODE INFOFLOW_AUTH_CODE

if [[ "$IS_CUSTOM_CONFIG" -eq 0 || "$PREEXISTED_CONFIG" -eq 0 ]]; then
  if [[ -f "$CONFIG_PATH" && ! -L "$CONFIG_PATH" ]]; then
    chmod 0600 "$CONFIG_PATH"
  fi
fi
ok "Node bound and config saved securely (mode 0600) at ${CONFIG_PATH}."

start_daemon

printf "\n${C_GREEN}${C_BOLD}Installation complete!${C_RESET}\n"
printf "  Node name : %s\n" "$NODE_NAME"
printf "  Master    : %s\n" "$MASTER_URL"
printf "  Binary    : %s\n" "$INSTALL_BIN"
printf "  Config    : %s\n\n" "$CONFIG_PATH"
