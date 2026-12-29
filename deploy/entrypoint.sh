#!/bin/sh
set -eu

DATA_DIR="${RAILWAY_VOLUME_MOUNT_PATH:-/app/data}"

# Railway mounts persistent volumes as root:root.
# Initialize data subdirectories, fix ownership, and drop privileges to non-root infoflow.
if [ "$(id -u)" = "0" ]; then
  mkdir -p \
    "$DATA_DIR/uploads" \
    "$DATA_DIR/backups" \
    "$DATA_DIR/reports" \
    "$DATA_DIR/agent-releases"
  chown infoflow:infoflow \
    "$DATA_DIR" \
    "$DATA_DIR/uploads" \
    "$DATA_DIR/backups" \
    "$DATA_DIR/reports" \
    "$DATA_DIR/agent-releases"
  exec su-exec infoflow /app/infoflow "$@"
fi

exec /app/infoflow "$@"
