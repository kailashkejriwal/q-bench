#!/usr/bin/env bash
# Stop Q-Bench VM services — idempotent, safe to repeat. Foreground mode: primary stop is Ctrl-C in start.vm.sh terminal.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DATA_DIR="${QBENCH_DATA_DIR:-/var/lib/qbench}"
if [[ ! -d "$DATA_DIR" && -n "${HOME:-}" && -d "$HOME/qbench-data" ]]; then DATA_DIR="$HOME/qbench-data"; fi
echo "Q-Bench foreground mode: primary stop is Ctrl-C in the ./start.vm.sh terminal (graceful, children only)."
echo "If that terminal is lost, this script attempts to stop leaked children by port ownership — never deletes datasets/runs/logs."
PUBLIC_PORT="${QBENCH_PUBLIC_PORT:-3000}"
UI_PORT="${QBENCH_UI_PORT:-3001}"
BACKEND_PORT="${QBENCH_BACKEND_PORT:-8080}"
stopped=false
# Find PIDs listening on Q-Bench ports via ss/lsof and kill only if they match expected commands
kill_by_port() {
  local port="$1" pattern="$2" label="$3"
  local pids=""
  if command -v lsof >/dev/null 2>&1; then
    pids=$(lsof -nP -iTCP:"$port" -sTCP:LISTEN -t 2>/dev/null || true)
  elif command -v ss >/dev/null 2>&1; then
    # ss -ltnp shows pid in "users:(("... pid=1234 ..."))" — extract pid= numbers
    pids=$(ss -ltnp "sport = :$port" 2>/dev/null | grep -oE 'pid=[0-9]+' | cut -d= -f2 || true)
  fi
  for pid in $pids; do
    if [[ -z "$pid" ]]; then continue; fi
    # Verify cmdline matches expected pattern to avoid killing unrelated processes
    if ps -p "$pid" -o args= 2>/dev/null | grep -qE "$pattern"; then
      echo "Stopping $label pid $pid (port $port)..."
      kill -TERM "$pid" 2>/dev/null || true
      for _ in $(seq 1 5); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
      kill -0 "$pid" 2>/dev/null && kill -KILL "$pid" 2>/dev/null || true
      echo "$label stopped."
      stopped=true
    else
      echo "Skipping pid $pid on port $port (not $label; cmdline mismatch) — not killing unrelated process." >&2
    fi
  done
}
kill_by_port "$BACKEND_PORT" "qbench-server" "backend"
kill_by_port "$UI_PORT" "next-server|npm.*start" "ui"
kill_by_port "$PUBLIC_PORT" "vm-proxy\.mjs|node.*vm-proxy" "proxy"
if [[ "$stopped" == "false" ]]; then
  echo "No Q-Bench processes found on ports $PUBLIC_PORT/$UI_PORT/$BACKEND_PORT. If services are still running, use Ctrl-C in the start.vm.sh terminal."
fi
echo "Stop complete. Data in $DATA_DIR preserved (datasets/runs not deleted, no logs deleted)."
