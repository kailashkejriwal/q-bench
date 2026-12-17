#!/usr/bin/env bash
# Q-Bench local development launcher — Mac / localhost with next dev.
# Preserves the original ./start.sh behavior for existing local workflows.
# For the shared Nutanix VM production mode, use ./start.vm.sh (https://<VM>:3000, proxy, loopback backends).
#
#   UI_PORT=3000 BACKEND_PORT=8080 ./start.local.sh
#   QBENCH_LLM_ENABLED=true ./start.local.sh      # live NAI chat assistant (opt-in)
#
# Every QBENCH_* variable set in the environment is passed to the backend unchanged; see
# backend/README "Chat assistant" for the LLM settings. The NuToken is never configured here: enter it
# in the UI, which keeps it in memory and sends it only to this backend.
set -euo pipefail

: "${QBENCH_LLM_ENABLED:=false}"
export QBENCH_LLM_ENABLED

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI_PORT="${UI_PORT:-3000}"
BACKEND_PORT="${BACKEND_PORT:-8080}"
UI_URL="http://localhost:${UI_PORT}"
BACKEND_URL="http://localhost:${BACKEND_PORT}"
LOG_DIR="${ROOT}/logs"
UI_LOG="${LOG_DIR}/ui.log"

for cmd in go npm docker curl; do
  command -v "$cmd" >/dev/null || { echo "error: '$cmd' is required but not installed." >&2; exit 1; }
done
for port in "$UI_PORT" "$BACKEND_PORT"; do
  if lsof -nP -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
    echo "error: port $port is already in use. Stop that process or set UI_PORT/BACKEND_PORT." >&2
    exit 1
  fi
done
docker info >/dev/null 2>&1 || echo "warning: Docker is not reachable; benchmark runs will fail until it is running." >&2

if [[ "$QBENCH_LLM_ENABLED" == "true" ]]; then
  echo "Chat assistant: live NAI (gateway ${QBENCH_LLM_API_BASE:-default}, default model ${QBENCH_LLM_MODEL:-default})."
else
  echo "Chat assistant: disabled. Set QBENCH_LLM_ENABLED=true to use live NAI."
fi

echo "Building backend..."
(cd "$ROOT/backend" && go build -o bin/qbench-server ./cmd/qbench-server)

mkdir -p "$LOG_DIR"
UI_PID=""
WATCH_PID=""
cleanup() {
  trap - EXIT INT TERM
  [[ -n "$WATCH_PID" ]] && kill "$WATCH_PID" 2>/dev/null || true
  if [[ -n "$UI_PID" ]] && kill -0 "$UI_PID" 2>/dev/null; then
    echo "Stopping UI..."
    pkill -TERM -P "$UI_PID" 2>/dev/null || true
    kill -TERM "$UI_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT INT TERM

echo "Starting UI in the background (logs: ${UI_LOG})..."
(cd "$ROOT" && NEXT_PUBLIC_BENCH_API_BASE="${BACKEND_URL}/api/v1" exec npx next dev -p "$UI_PORT") >"$UI_LOG" 2>&1 &
UI_PID=$!

# Announce once both services answer; runs alongside the backend so its logs stay in the foreground.
(
  for _ in $(seq 1 120); do
    if curl -fs "${BACKEND_URL}/healthz" >/dev/null 2>&1 && curl -fs -o /dev/null "$UI_URL" 2>/dev/null; then
      printf '\n\033[1;32mq-bench is running. Access the UI on %s. Backend is running on %s. Happy q-benchmarking!\033[0m\n\n' "$UI_URL" "$BACKEND_URL"
      exit 0
    fi
    if ! kill -0 "$UI_PID" 2>/dev/null; then
      echo "error: the UI exited during startup; see ${UI_LOG}" >&2
      exit 1
    fi
    sleep 1
  done
  echo "warning: services did not become ready within 120s; check ${UI_LOG} and the backend logs above." >&2
) &
WATCH_PID=$!

cd "$ROOT/backend"
QBENCH_ADDR="${QBENCH_ADDR:-:${BACKEND_PORT}}" \
QBENCH_CORS_ORIGINS="${QBENCH_CORS_ORIGINS:-${UI_URL},http://127.0.0.1:${UI_PORT}}" \
  ./bin/qbench-server
