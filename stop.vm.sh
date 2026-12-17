#!/usr/bin/env bash
# Stop Q-Bench VM services — idempotent, safe to repeat.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DATA_DIR="${QBENCH_DATA_DIR:-/var/lib/qbench}"
if [[ ! -d "$DATA_DIR" && -n "${HOME:-}" && -d "$HOME/qbench-data" ]]; then DATA_DIR="$HOME/qbench-data"; fi
LOG_DIR="${QBENCH_LOG_DIR:-$DATA_DIR/logs}"
if [[ -d /run/systemd/system ]] && command -v systemctl >/dev/null 2>&1 && systemctl list-units --all 2>/dev/null | grep -q qbench; then
  echo "Stopping systemd units qbench-proxy qbench-ui qbench-backend..."
  sudo systemctl stop qbench-proxy qbench-ui qbench-backend 2>/dev/null || systemctl --user stop qbench-proxy qbench-ui qbench-backend 2>/dev/null || true
  echo "Stopped (systemd)."
  exit 0
fi
echo "Stopping fallback nohup services (pids in $LOG_DIR)..."
for name in proxy ui backend; do
  pidfile="$LOG_DIR/${name}.pid"
  if [[ -f "$pidfile" ]]; then
    pid=$(cat "$pidfile" 2>/dev/null || echo "")
    if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
      echo "Stopping $name pid $pid..."
      kill -TERM "$pid" 2>/dev/null || true
      for _ in $(seq 1 5); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
      kill -0 "$pid" 2>/dev/null && kill -KILL "$pid" 2>/dev/null || true
      echo "$name stopped."
    else
      echo "$name not running (pidfile $pidfile stale)."
    fi
    rm -f "$pidfile"
  else
    echo "$name pidfile not found ($pidfile)."
  fi
  # Also try pkill for orphaned children
  pkill -f "qbench-server" 2>/dev/null || true
  pkill -f "vm-proxy.mjs" 2>/dev/null || true
  pkill -f "next-server" 2>/dev/null || true
done
echo "Stop complete. Data in $DATA_DIR preserved (datasets/runs not deleted)."
