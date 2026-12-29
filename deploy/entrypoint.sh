#!/bin/sh
set -eu

DATA_DIR="${RAILWAY_VOLUME_MOUNT_PATH:-/app/data}"
DATA_DIR="${DATA_DIR%/}"
if [ -z "$DATA_DIR" ]; then
  DATA_DIR="/app/data"
fi

# When a custom Railway volume mount path is active, redirect default /app/data/* dirs onto it
# while still honoring any explicit operator override outside /app/data.
if [ -n "${RAILWAY_VOLUME_MOUNT_PATH:-}" ] && [ "$DATA_DIR" != "/app/data" ]; then
  if [ -z "${INFOFLOW_UPLOAD_DIR:-}" ] || [ "${INFOFLOW_UPLOAD_DIR}" = "/app/data/uploads" ]; then
    export INFOFLOW_UPLOAD_DIR="$DATA_DIR/uploads"
  fi
  if [ -z "${INFOFLOW_BACKUP_DIR:-}" ] || [ "${INFOFLOW_BACKUP_DIR}" = "/app/data/backups" ]; then
    export INFOFLOW_BACKUP_DIR="$DATA_DIR/backups"
  fi
  if [ -z "${INFOFLOW_REPORT_DIR:-}" ] || [ "${INFOFLOW_REPORT_DIR}" = "/app/data/reports" ]; then
    export INFOFLOW_REPORT_DIR="$DATA_DIR/reports"
  fi
  if [ -z "${INFOFLOW_AGENT_RELEASES_DIR:-}" ] || [ "${INFOFLOW_AGENT_RELEASES_DIR}" = "/app/data/agent-releases" ]; then
    export INFOFLOW_AGENT_RELEASES_DIR="$DATA_DIR/agent-releases"
  fi
else
  export INFOFLOW_UPLOAD_DIR="${INFOFLOW_UPLOAD_DIR:-$DATA_DIR/uploads}"
  export INFOFLOW_BACKUP_DIR="${INFOFLOW_BACKUP_DIR:-$DATA_DIR/backups}"
  export INFOFLOW_REPORT_DIR="${INFOFLOW_REPORT_DIR:-$DATA_DIR/reports}"
  export INFOFLOW_AGENT_RELEASES_DIR="${INFOFLOW_AGENT_RELEASES_DIR:-$DATA_DIR/agent-releases}"
fi

# Railway mounts persistent volumes as root:root.
# Initialize data subdirectories, fix ownership without following symlinks, and drop privileges to non-root infoflow.
if [ "$(id -u)" = "0" ]; then
  mkdir -p \
    "$DATA_DIR" \
    "$INFOFLOW_UPLOAD_DIR" \
    "$INFOFLOW_BACKUP_DIR" \
    "$INFOFLOW_REPORT_DIR" \
    "$INFOFLOW_AGENT_RELEASES_DIR"
  chown -h infoflow:infoflow \
    "$DATA_DIR" \
    "$INFOFLOW_UPLOAD_DIR" \
    "$INFOFLOW_BACKUP_DIR" \
    "$INFOFLOW_REPORT_DIR" \
    "$INFOFLOW_AGENT_RELEASES_DIR"
  exec su-exec infoflow /app/infoflow "$@"
fi

exec /app/infoflow "$@"
