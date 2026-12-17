#!/usr/bin/env bash
# Status for Q-Bench VM services — ports, health, systemd/pid, logs.
set -uo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DATA_DIR="${QBENCH_DATA_DIR:-/var/lib/qbench}"
if [[ ! -d "$DATA_DIR" && -n "${HOME:-}" && -d "$HOME/qbench-data" ]]; then DATA_DIR="$HOME/qbench-data"; fi
if [[ ! -d "$DATA_DIR" ]]; then DATA_DIR="$ROOT/data"; fi
LOG_DIR="${QBENCH_LOG_DIR:-$DATA_DIR/logs}"
PUBLIC_PORT="${QBENCH_PUBLIC_PORT:-3000}"
UI_PORT="${QBENCH_UI_PORT:-3001}"
BACKEND_PORT="${QBENCH_BACKEND_PORT:-8080}"
BACKEND_URL="http://127.0.0.1:${BACKEND_PORT}"
UI_URL="http://127.0.0.1:${UI_PORT}"
PUBLIC_ORIGIN="${QBENCH_PUBLIC_ORIGIN:-}"
if [[ -z "$PUBLIC_ORIGIN" ]]; then
  host=$(hostname -f 2>/dev/null || hostname 2>/dev/null || hostname -I 2>/dev/null | awk '{print $1}' || echo "localhost")
  PUBLIC_ORIGIN="https://$host:$PUBLIC_PORT"
fi

echo "== Q-Bench VM status =="
echo "Data: $DATA_DIR  Logs: $LOG_DIR  Public: $PUBLIC_ORIGIN"
echo ""

if command -v systemctl >/dev/null 2>&1 && systemctl list-units --all 2>/dev/null | grep -q qbench; then
  echo "--- systemd ---"
  systemctl status qbench-backend qbench-ui qbench-proxy 2>&1 | head -n 80 || true
else
  echo "--- pids (fallback) ---"
  for name in backend ui proxy; do
    pidfile="$LOG_DIR/${name}.pid"
    if [[ -f "$pidfile" ]]; then
      pid=$(cat "$pidfile" 2>/dev/null || echo "?")
      if kill -0 "$pid" 2>/dev/null; then echo "$name: running pid $pid"; else echo "$name: pidfile $pidfile stale (pid $pid not running)"; fi
    else echo "$name: no pidfile ($pidfile)"; fi
  done
fi
echo ""
echo "--- ports ---"
for p in "$PUBLIC_PORT" "$UI_PORT" "$BACKEND_PORT"; do
  if command -v ss >/dev/null 2>&1; then ss -ltnp "sport = :$p" 2>/dev/null | cat || echo "port $p: ss no listener"
  elif command -v lsof >/dev/null 2>&1; then lsof -nP -iTCP:"$p" -sTCP:LISTEN 2>/dev/null | cat || echo "port $p: lsof no listener"
  else echo "port $p: no ss/lsof to check"; fi
done
echo ""
echo "--- healthz (loopback) ---"
curl -fs "$BACKEND_URL/healthz" 2>&1 | head -n 5 && echo "backend $BACKEND_URL/healthz: ok" || echo "backend $BACKEND_URL/healthz: FAIL (see $LOG_DIR/backend.log)"
curl -fs -o /dev/null "$UI_URL" 2>&1 && echo "ui $UI_URL: ok" || echo "ui $UI_URL: FAIL (see $LOG_DIR/ui.log)"
echo ""
echo "--- public origin (through proxy) ---"
TLS_FLAG=""
[[ "$PUBLIC_ORIGIN" == https://* ]] && TLS_FLAG="-k"
curl -fs ${TLS_FLAG} "$PUBLIC_ORIGIN/healthz" 2>&1 | head -n 5 && echo "public $PUBLIC_ORIGIN/healthz: ok" || echo "public $PUBLIC_ORIGIN/healthz: FAIL (proxy $LOG_DIR/proxy.log, firewall/NAT?)"
curl -fs ${TLS_FLAG} "$PUBLIC_ORIGIN/api/v1/schema" >/dev/null 2>&1 && echo "public $PUBLIC_ORIGIN/api/v1/schema: ok (no CORS, same-origin)" || echo "public $PUBLIC_ORIGIN/api/v1/schema: FAIL"
echo ""
echo "--- docker ---"
docker info 2>&1 | head -n 5 || echo "docker: not reachable (runs will queue/fail)"
docker image inspect "${QBENCH_QDRANT_IMAGE:-qdrant/qdrant:v1.13.4}" >/dev/null 2>&1 && echo "qdrant image ${QBENCH_QDRANT_IMAGE:-qdrant/qdrant:v1.13.4}: present" || echo "qdrant image missing (pull on next start.vm.sh)"
df -h "$DATA_DIR" 2>/dev/null | tail -n1 || true
echo ""
echo "Logs: $LOG_DIR/backend.log $LOG_DIR/ui.log $LOG_DIR/proxy.log  (./logs.vm.sh to tail)"
