#!/usr/bin/env bash
set -euo pipefail

# InfoFlow Compute Node Agent Installer (Linux)
# Supports both interactive guided setup and non-interactive automation.
# Works as root (system-wide install) or as a regular user (~/.local install).

DEFAULT_MASTER_URL="__DEFAULT_MASTER_URL__"
IS_ROOT=0
if [[ "${EUID:-$(id -u)}" -eq 0 ]]; then
  IS_ROOT=1
fi

if [[ "$IS_ROOT" -eq 1 ]]; then
  INSTALL_BIN="/usr/local/bin/infoflow-compute-agent"
  DEFAULT_CONFIG_DIR="/etc/infoflow-compute-agent"
  SERVICE_FILE="/etc/systemd/system/infoflow-compute-agent.service"
  PID_FILE="/var/run/infoflow-compute-agent.pid"
  LOG_FILE="/var/log/infoflow-compute-agent.log"
else
  INSTALL_BIN="${HOME}/.local/bin/infoflow-compute-agent"
  DEFAULT_CONFIG_DIR="${XDG_CONFIG_HOME:-${HOME}/.config}/infoflow-compute-agent"
  SERVICE_FILE="${XDG_CONFIG_HOME:-${HOME}/.config}/systemd/user/infoflow-compute-agent.service"
  PID_FILE="${XDG_STATE_HOME:-${HOME}/.local/state}/infoflow-compute-agent/agent.pid"
  LOG_FILE="${XDG_STATE_HOME:-${HOME}/.local/state}/infoflow-compute-agent/agent.log"
fi

SERVICE_NAME="infoflow-compute-agent"
CONFIG_DIR="${DEFAULT_CONFIG_DIR}"
CONFIG_PATH="${CONFIG_DIR}/config.toml"
DESKTOP_AUTOSTART_FILE=""

MASTER_URL="${INFOFLOW_MASTER:-}"
AUTH_CODE="${INFOFLOW_AUTH_CODE:-}"
NODE_NAME="${INFOFLOW_NODE_NAME:-}"
LOCAL_BINARY=""
DESKTOP_AUTOSTART="auto"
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
InfoFlow Compute Node Agent Installer (Linux)

Usage:
  INFOFLOW_AUTH_CODE=<CODE> install-compute.sh [options]

Options:
  --master <URL>          Master InfoFlow URL (or set INFOFLOW_MASTER)
  --name <NAME>           Display name for this compute node (defaults to hostname)
  --config <PATH>         Config file path (default: /etc/infoflow-compute-agent/config.toml
                          for root, ~/.config/infoflow-compute-agent/config.toml for user)
  --binary <PATH>         Use a local pre-downloaded infoflow-compute-agent binary
  --desktop-autostart     Install XDG desktop autostart entry when systemd is unavailable
  --no-desktop-autostart  Skip XDG desktop autostart entry
  --yes, -y               Non-interactive mode (use defaults without prompting)
  --upgrade               Download latest binary and restart agent (keeps existing binding)
  --status                Show current compute agent installation & daemon status
  --uninstall             Stop service, remove binary and default config
  --help, -h              Show this help message

Environment:
  INFOFLOW_AUTH_CODE      Authorization code issued by Master (never pass on CLI)
  INFOFLOW_MASTER         Default master URL fallback
  INFOFLOW_NODE_NAME      Default node display name fallback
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

resolve_autostart_file() {
  if [[ "$IS_ROOT" -eq 1 ]]; then
    DESKTOP_AUTOSTART_FILE=""
    return 0
  fi
  if [[ -n "$DESKTOP_AUTOSTART_FILE" ]]; then
    return 0
  fi
  local cfg_base="${XDG_CONFIG_HOME:-${HOME}/.config}"
  DESKTOP_AUTOSTART_FILE="${cfg_base}/autostart/${SERVICE_NAME}.desktop"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --master)               require_arg "$1" "$#" "${2:-}"; MASTER_URL="$2"; shift 2 ;;
    --auth-code)            fail "Do not pass --auth-code on the command line (it leaks via process arguments). Set INFOFLOW_AUTH_CODE in the environment instead." ;;
    --auth-code=*)          fail "Do not pass --auth-code on the command line (it leaks via process arguments). Set INFOFLOW_AUTH_CODE in the environment instead." ;;
    --name)                 require_arg "$1" "$#" "${2:-}"; NODE_NAME="$2"; shift 2 ;;
    --config)               require_arg "$1" "$#" "${2:-}"; CONFIG_PATH="$2"; CONFIG_DIR="$(dirname "$CONFIG_PATH")"; shift 2 ;;
    --binary)               require_arg "$1" "$#" "${2:-}"; LOCAL_BINARY="$2"; shift 2 ;;
    --desktop-autostart)    DESKTOP_AUTOSTART="yes"; shift ;;
    --no-desktop-autostart) DESKTOP_AUTOSTART="no"; shift ;;
    --yes|-y)               ASSUME_YES=1; shift ;;
    --upgrade)              ACTION="upgrade"; shift ;;
    --status)               ACTION="status"; shift ;;
    --uninstall)            ACTION="uninstall"; shift ;;
    --help|-h)              usage; exit 0 ;;
    *)                      fail "Unknown option: $1 (try --help)" ;;
  esac
done

validate_config_path "$CONFIG_PATH"
resolve_autostart_file

IS_CUSTOM_CONFIG=0
if [[ "$CONFIG_DIR" != "$DEFAULT_CONFIG_DIR" ]]; then
  IS_CUSTOM_CONFIG=1
fi

detect_arch() {
  local machine
  machine="$(uname -m)"
  case "$machine" in
    x86_64|amd64)   echo "amd64" ;;
    aarch64|arm64)  echo "arm64" ;;
    *) fail "Unsupported CPU architecture: ${machine}. Supported: x86_64 (amd64), aarch64 (arm64)." ;;
  esac
}

has_desktop() {
  [[ -n "${DISPLAY:-}" || -n "${WAYLAND_DISPLAY:-}" ]]
}

has_systemd_system() {
  [[ "$IS_ROOT" -eq 1 && -d /run/systemd/system ]] && command -v systemctl >/dev/null 2>&1
}

has_systemd_user() {
  [[ "$IS_ROOT" -eq 0 ]] && command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1
}

has_systemd() {
  has_systemd_system || has_systemd_user
}

is_daemon_pid() {
  local pid="$1"
  [[ -n "$pid" && "$pid" =~ ^[0-9]+$ ]] || return 1
  (( 10#$pid > 1 )) || return 1
  kill -0 "$pid" 2>/dev/null || return 1
  local comm_trunc="${SERVICE_NAME:0:15}"
  if [[ -r "/proc/${pid}/comm" ]]; then
    local comm
    comm="$(cat "/proc/${pid}/comm" 2>/dev/null || true)"
    [[ "$comm" == "$SERVICE_NAME" || "$comm" == "$comm_trunc" ]] || return 1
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
  if has_systemd_system && [[ -f "$SERVICE_FILE" ]]; then
    systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
  elif has_systemd_user && [[ -f "$SERVICE_FILE" ]]; then
    systemctl --user stop "$SERVICE_NAME" >/dev/null 2>&1 || true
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

install_desktop_autostart() {
  # Only used for non-root user-mode installs when systemd is unavailable so we
  # never write to user home directories as root or launch a duplicate local GUI server.
  if [[ "$IS_ROOT" -eq 1 ]]; then
    fail "Refusing to write desktop autostart entry under a user home directory while running as root/sudo. Use a system service manager (systemd) or re-run without sudo for user-mode install."
  fi
  [[ -n "$DESKTOP_AUTOSTART_FILE" ]] || fail "Desktop autostart path is unavailable."
  local dir tmp
  dir="$(dirname "$DESKTOP_AUTOSTART_FILE")"
  if [[ -L "$dir" ]]; then
    fail "Refusing to write desktop autostart entry into symlinked directory: ${dir}"
  fi
  mkdir -p "$dir"
  if [[ -L "$DESKTOP_AUTOSTART_FILE" ]]; then
    fail "Refusing to overwrite symlinked desktop autostart file: ${DESKTOP_AUTOSTART_FILE}"
  fi
  tmp="$(mktemp "${dir}/.${SERVICE_NAME}.desktop.XXXXXX")" || fail "Failed to create temporary desktop autostart file in ${dir}"
  if ! cat > "$tmp" <<EOF
[Desktop Entry]
Type=Application
Name=InfoFlow Compute Agent
Comment=InfoFlow Compute Node daemon and local Web GUI
Exec=${INSTALL_BIN} run --config "${CONFIG_PATH}"
Terminal=false
X-GNOME-Autostart-enabled=true
EOF
  then
    rm -f "$tmp"
    fail "Failed to write desktop autostart entry."
  fi
  chmod 0644 "$tmp"
  mv -f "$tmp" "$DESKTOP_AUTOSTART_FILE"
  ok "Desktop autostart entry installed at ${DESKTOP_AUTOSTART_FILE}."
}

start_daemon() {
  validate_config_path "$CONFIG_PATH"
  unset INFOFLOW_AUTH_CODE AUTH_CODE
  if has_systemd_system; then
    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=InfoFlow Compute Node Agent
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
    return 0
  fi

  if has_systemd_user; then
    mkdir -p "$(dirname "$SERVICE_FILE")"
    cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=InfoFlow Compute Node Agent
After=network-online.target

[Service]
Type=simple
ExecStart=${INSTALL_BIN} run --config "${CONFIG_PATH}"
Restart=always
RestartSec=5
LimitNOFILE=65536

[Install]
WantedBy=default.target
EOF
    systemctl --user daemon-reload
    systemctl --user enable "$SERVICE_NAME" >/dev/null 2>&1 || true
    systemctl --user restart "$SERVICE_NAME"
    sleep 1
    if systemctl --user is-active --quiet "$SERVICE_NAME"; then
      ok "systemd user service '${SERVICE_NAME}' is active and running."
    else
      warn "systemd user service failed to become active. Check: journalctl --user -u ${SERVICE_NAME} -n 30"
    fi
    return 0
  fi

  info "systemd not detected; starting background daemon..."
  mkdir -p "$(dirname "$PID_FILE")" "$(dirname "$LOG_FILE")"
  nohup "$INSTALL_BIN" run --config "$CONFIG_PATH" >> "$LOG_FILE" 2>&1 < /dev/null &
  local pid=$!
  echo "$pid" > "$PID_FILE"
  sleep 1
  if kill -0 "$pid" 2>/dev/null; then
    ok "Compute agent started in background (PID ${pid}, log: ${LOG_FILE})."
  else
    cat "$LOG_FILE" >&2 || true
    fail "Compute agent failed to stay running."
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
  if has_systemd_system && [[ -f "$SERVICE_FILE" ]]; then
    systemctl status "$SERVICE_NAME" --no-pager || true
  elif has_systemd_user && [[ -f "$SERVICE_FILE" ]]; then
    systemctl --user status "$SERVICE_NAME" --no-pager || true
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
  if [[ -n "$DESKTOP_AUTOSTART_FILE" && -f "$DESKTOP_AUTOSTART_FILE" ]]; then
    ok "Desktop autostart: ${DESKTOP_AUTOSTART_FILE}"
  fi
}

do_uninstall() {
  info "Stopping InfoFlow compute agent..."
  stop_daemon
  if has_systemd_system && [[ -f "$SERVICE_FILE" ]]; then
    systemctl disable "$SERVICE_NAME" >/dev/null 2>&1 || true
    rm -f "$SERVICE_FILE"
    systemctl daemon-reload >/dev/null 2>&1 || true
  elif has_systemd_user && [[ -f "$SERVICE_FILE" ]]; then
    systemctl --user disable "$SERVICE_NAME" >/dev/null 2>&1 || true
    rm -f "$SERVICE_FILE"
    systemctl --user daemon-reload >/dev/null 2>&1 || true
  fi
  if [[ -n "$DESKTOP_AUTOSTART_FILE" ]]; then
    rm -f "$DESKTOP_AUTOSTART_FILE"
  fi
  rm -f "$INSTALL_BIN" "${INSTALL_BIN}.bak" "$PID_FILE"
  if [[ "$IS_CUSTOM_CONFIG" -eq 0 ]]; then
    rm -f "$CONFIG_PATH"
    if [[ -d "$CONFIG_DIR" ]]; then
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
  ok "InfoFlow compute agent uninstalled."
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
  mkdir -p "$(dirname "$dest")"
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

  local meta_url="${master}/api/v1/agent/releases/latest?agent_kind=compute&os=linux&arch=${arch}"
  info "Querying latest compute release from ${meta_url}..."
  local resp
  resp="$(curl --proto "$curl_proto" --proto-redir "$curl_proto" -fsSL "$meta_url")" || fail "Failed to fetch release metadata from ${meta_url}"

  local dl_url expected_sha version
  dl_url="$(json_get "$resp" "data.download_url")"
  expected_sha="$(json_get "$resp" "data.release.sha256")"
  version="$(json_get "$resp" "data.release.version")"

  [[ -n "$dl_url" ]] || fail "Master returned no download_url for compute linux/${arch}. Upload an infoflow-compute-agent release first."
  local expected_prefix="${master}/api/v1/agent/releases/"
  if [[ "$dl_url" != "${expected_prefix}"* ]]; then
    fail "Refusing to download binary from untrusted URL '${dl_url}' (expected prefix '${expected_prefix}')."
  fi
  [[ "$expected_sha" =~ ^[0-9a-fA-F]{64}$ ]] || fail "Master returned invalid SHA-256 checksum for release."

  mkdir -p "$(dirname "$dest")"
  info "Downloading infoflow-compute-agent v${version:-unknown} (linux/${arch})..."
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

ARCH="$(detect_arch)"
[[ "$(uname -s)" == "Linux" ]] || fail "This installer supports Linux only (use install-compute.ps1 on Windows)."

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
  printf "\n${C_BOLD}${C_CYAN}=== InfoFlow Compute Node Agent Installer (Linux) ===${C_RESET}\n\n"
fi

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
    fail "Authorization code is required via INFOFLOW_AUTH_CODE env var. Generate one in InfoFlow -> Nodes -> Auth Codes."
  fi
  AUTH_CODE="$(prompt_var "Master Authorization Code (INFOFLOW_AUTH_CODE, starts with ifac_): " "" 1)"
fi
[[ -n "$AUTH_CODE" ]] || fail "Authorization code cannot be empty."

DEFAULT_NAME="$(hostname 2>/dev/null || echo 'linux-compute')"
if [[ -z "$NODE_NAME" ]]; then
  if [[ "$ASSUME_YES" -eq 1 ]]; then
    NODE_NAME="$DEFAULT_NAME"
  else
    NODE_NAME="$(prompt_var "Compute Node Name [${DEFAULT_NAME}]: " "$DEFAULT_NAME")"
  fi
fi

if [[ "$IS_ROOT" -eq 1 && "$DESKTOP_AUTOSTART" == "yes" ]]; then
  fail "Refusing to write desktop autostart entry under a user home directory while running as root/sudo. Use a system service manager (systemd) or re-run without sudo for user-mode install."
fi

if [[ "$DESKTOP_AUTOSTART" == "auto" ]]; then
  if [[ "$IS_ROOT" -eq 0 ]] && has_desktop && ! has_systemd; then
    if [[ "$ASSUME_YES" -eq 0 ]]; then
      ans="$(prompt_var "Install desktop autostart entry? [Y/n]: " "Y")"
      if [[ "${ans,,}" == "n"* ]]; then
        DESKTOP_AUTOSTART="no"
      else
        DESKTOP_AUTOSTART="yes"
      fi
    else
      DESKTOP_AUTOSTART="no"
    fi
  else
    DESKTOP_AUTOSTART="no"
  fi
fi

# Stop any previous instance before replacing binary
stop_daemon

if [[ -n "$LOCAL_BINARY" ]]; then
  install_local_binary "$LOCAL_BINARY" "$INSTALL_BIN"
else
  download_binary "$MASTER_URL" "$ARCH" "$INSTALL_BIN"
fi

PREEXISTED_CONFIG=0
if [[ -e "$CONFIG_PATH" ]]; then
  PREEXISTED_CONFIG=1
fi

if [[ ! -d "$CONFIG_DIR" ]]; then
  mkdir -p "$CONFIG_DIR"
  if [[ "$IS_CUSTOM_CONFIG" -eq 0 ]]; then
    chmod 0700 "$CONFIG_DIR"
  fi
elif [[ "$IS_CUSTOM_CONFIG" -eq 0 ]]; then
  chmod 0700 "$CONFIG_DIR"
fi

ENROLL_ARGS=(
  enroll
  --master "$MASTER_URL"
  --name "$NODE_NAME"
  --config "$CONFIG_PATH"
)

info "Binding compute node '${NODE_NAME}' to ${MASTER_URL}..."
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
ok "Compute node bound and config saved at ${CONFIG_PATH}."

start_daemon

if [[ "$DESKTOP_AUTOSTART" == "yes" ]]; then
  if has_systemd; then
    info "systemd already manages '${SERVICE_NAME}' (including the local GUI on http://127.0.0.1:19820); skipping XDG autostart to avoid a duplicate server."
  else
    install_desktop_autostart
  fi
fi

printf "\n${C_GREEN}${C_BOLD}Compute agent installation complete!${C_RESET}\n"
printf "  Node name : %s\n" "$NODE_NAME"
printf "  Master    : %s\n" "$MASTER_URL"
printf "  Binary    : %s\n" "$INSTALL_BIN"
printf "  Config    : %s\n" "$CONFIG_PATH"
printf "  Local GUI : http://127.0.0.1:19820 (headless: ssh -L 19820:127.0.0.1:19820 <host>)\n\n"
