#!/usr/bin/env bash
# Q-Bench VM production launcher — one-command build/start on approved Nutanix Linux VM.
# See PRD §1-10 for architecture, security, and operational requirements. This script is
# idempotent and safe to re-run; it never deletes datasets/reports on startup.
#
#   git clone <repo> && cd q-bench && ./start.vm.sh
#   https://<VM-host-or-IP>:3000  ← TLS-terminated single origin (proxy on :3000)
#   UI   → 127.0.0.1:3001 (next start, loopback only)
#   API  → 127.0.0.1:8080 (Go, loopback only) via /api/v1 + /healthz through proxy
#
# Options:
#   --dry-run   check prerequisites only, do not build/start
#   --install   (future) allow approved-package installs; no-op until supported image is supplied
#   QBENCH_PUBLIC_ORIGIN=https://vm.example.com:3000  override discovered URL
#   QBENCH_DATA_DIR=/var/lib/qbench  persistent data outside repo (datasets+runs)
#   QBENCH_* passed to backend unchanged (LLM, Docker, etc.)
#
# Persistent data, logs, and TLS must be provided by VM admin before org-wide use.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PUBLIC_PORT="${QBENCH_PUBLIC_PORT:-3000}"
UI_PORT="${QBENCH_UI_PORT:-3001}"
BACKEND_PORT="${QBENCH_BACKEND_PORT:-8080}"
UI_URL="http://127.0.0.1:${UI_PORT}"
BACKEND_URL="http://127.0.0.1:${BACKEND_PORT}"
DRY_RUN=false
for arg in "$@"; do case "$arg" in --dry-run) DRY_RUN=true ;; --install) echo "note: --install requested but no approved package source is configured yet; run manual installs per docs." >&2 ;; *) echo "unknown arg: $arg (supported: --dry-run --install)" >&2; exit 2 ;; esac; done

# ---- 1. OS / arch / permissions check (FR-2.1) ----
echo "== Q-Bench VM preflight =="
OS_ID="unknown"
OS_VERSION="unknown"
if [[ -f /etc/os-release ]]; then
  # shellcheck disable=SC1091
  . /etc/os-release
  OS_ID="${ID:-unknown}"
  OS_VERSION="${VERSION_ID:-unknown}"
  echo "Detected OS: ${PRETTY_NAME:-$ID $VERSION_ID} arch=$(uname -m) user=$(whoami)"
else
  echo "Detected OS: $(uname -s) $(uname -r) arch=$(uname -m) — /etc/os-release not found"
fi
# Target is the standard Nutanix Linux VM image; exact image/distro/version must be supplied
# before OS-specific bootstrap is finalized. Until then, fail on clearly unsupported hosts
# rather than guessing a package manager.
if [[ "$(uname -s)" != "Linux" ]]; then
  cat >&2 <<'EOF'
error: start.vm.sh targets the approved Nutanix Linux VM image. This host is not Linux.
If you are on macOS, use ./start.local.sh (or ./start.sh on Darwin) for local development.
For Linux, provide the exact standard Nutanix image name/distro/version/arch to finalize OS checks.
EOF
  exit 1
fi
if [[ "$OS_ID" == "unknown" ]]; then
  echo "warning: cannot determine OS ID from /etc/os-release; continuing with generic Linux checks. Provide approved Nutanix image to finalize." >&2
else
  echo "note: approved Nutanix Linux VM image check: detected $OS_ID $OS_VERSION. If this is not the approved image, stop and verify prerequisites before installing dependencies." >&2
fi

# ---- 2. Tool checks (FR-2.2) ----
echo "Checking required tools..."
MISSING=()
for cmd in git node npm go docker curl; do
  if ! command -v "$cmd" >/dev/null 2>&1; then MISSING+=("$cmd"); fi
done
# port-inspection utility: ss (preferred), netstat, lsof, fuser
if ! command -v ss >/dev/null 2>&1 && ! command -v netstat >/dev/null 2>&1 && ! command -v lsof >/dev/null 2>&1 && ! command -v fuser >/dev/null 2>&1; then
  MISSING+=("ss|netstat|lsof|fuser (any one for port checks)")
fi
if ((${#MISSING[@]})); then
  echo "error: missing required tools: ${MISSING[*]}" >&2
  echo "Install from approved package sources for the supported Nutanix image only. On unsupported OS/version, do not guess a package manager — follow docs for that image." >&2
  echo "Example (only if your image uses apt and approved mirrors): sudo apt update && sudo apt install -y git nodejs npm golang docker.io curl iproute2" >&2
  exit 1
fi

# Version checks
echo "Versions: node $(node -v) npm $(npm -v) go $(go version)"
# Node >=18 required for Next 16.x; repo expects ≥20.9 ideally
NODE_MAJOR=$(node -v | sed -E 's/v([0-9]+).*/\1/')
if (( NODE_MAJOR < 18 )); then
  echo "error: Node $NODE_MAJOR is too old; Next 16 requires Node >=18.17 (recommended >=20.9). Install approved Node for the Nutanix image." >&2
  exit 1
fi
# Go version from go.mod (e.g., go 1.26.4)
GO_MOD_VER=$(grep -E '^go [0-9.]+' "$ROOT/backend/go.mod" | awk '{print $2}' || echo "1.21")
GO_VER=$(go version | grep -oE 'go1\.[0-9]+(\.[0-9]+)?' | sed 's/go1\./1./' | head -n1 || echo "unknown")
echo "Go required: $GO_MOD_VER, installed: $(go version)"
# Simple major check: require go 1.2x; exact patch not critical for script, build will fail if too old
command -v openssl >/dev/null 2>&1 || echo "warning: openssl not found; self-signed TLS cert generation will be skipped (provide QBENCH_TLS_CERT/KEY for https)." >&2

if [[ "$DRY_RUN" == "true" ]]; then
  echo "Dry-run: preflight passed (OS $OS_ID $OS_VERSION, tools ok). No build/start performed."
  exit 0
fi

# ---- 3. Persistent dirs outside repo (FR-2.5, FR-6) ----
# Prefer /var/lib/qbench if writable/creatable (requires appropriate permissions), else $HOME/qbench-data, else ./data
DEFAULT_DATA_DIR="/var/lib/qbench"
if [[ -n "${QBENCH_DATA_DIR:-}" ]]; then
  DATA_DIR="$QBENCH_DATA_DIR"
elif mkdir -p "$DEFAULT_DATA_DIR" 2>/dev/null && touch "$DEFAULT_DATA_DIR/.qbench-write-test" 2>/dev/null && rm -f "$DEFAULT_DATA_DIR/.qbench-write-test"; then
  DATA_DIR="$DEFAULT_DATA_DIR"
elif [[ -n "${HOME:-}" ]]; then
  DATA_DIR="$HOME/qbench-data"
  echo "note: $DEFAULT_DATA_DIR not writable; using $DATA_DIR for persistent data. Set QBENCH_DATA_DIR to override." >&2
else
  DATA_DIR="$ROOT/data"
  echo "warning: falling back to $DATA_DIR inside repo clone; datasets/reports will be lost on re-clone. Set QBENCH_DATA_DIR to a persistent path." >&2
fi
LOG_DIR="${QBENCH_LOG_DIR:-$DATA_DIR/logs}"
mkdir -p "$DATA_DIR" "$LOG_DIR" "$DATA_DIR/datasets" "$DATA_DIR/runs"
chmod 750 "$DATA_DIR" 2>/dev/null || true
chmod 750 "$LOG_DIR" 2>/dev/null || true
echo "Data dir: $DATA_DIR (persistent, outside repo clone)"
echo "Log dir:  $LOG_DIR"
# Never delete datasets/reports on startup (FR-2.5)

# ---- 4. Port and runtime checks (FR-2.6) ----
port_in_use() {
  local p="$1"
  if command -v ss >/dev/null 2>&1; then ss -ltn "sport = :$p" 2>/dev/null | grep -q LISTEN
  elif command -v lsof >/dev/null 2>&1; then lsof -nP -iTCP:"$p" -sTCP:LISTEN >/dev/null 2>&1
  elif command -v netstat >/dev/null 2>&1; then netstat -ltn 2>/dev/null | grep -q ":$p "
  elif command -v fuser >/dev/null 2>&1; then fuser "$p/tcp" >/dev/null 2>&1
  else return 1; fi
}
for p in "$PUBLIC_PORT" "$UI_PORT" "$BACKEND_PORT"; do
  if port_in_use "$p"; then
    echo "error: port $p is already in use. Stop that process or set QBENCH_PUBLIC_PORT/QBENCH_UI_PORT/QBENCH_BACKEND_PORT." >&2
    exit 1
  fi
done
docker info >/dev/null 2>&1 || { echo "warning: Docker not reachable; benchmark runs will fail until docker is running." >&2; }
QDRANT_IMAGE="${QBENCH_QDRANT_IMAGE:-qdrant/qdrant:v1.13.4}"
if ! docker image inspect "$QDRANT_IMAGE" >/dev/null 2>&1; then
  echo "Pulling pinned Qdrant image $QDRANT_IMAGE from approved registry..."
  if ! docker pull "$QDRANT_IMAGE" 2>&1; then
    echo "warning: could not pull $QDRANT_IMAGE; runs will fail until image is available. Check registry access and disk space." >&2
  fi
fi
# Disk space check (informational)
df -h "$DATA_DIR" 2>/dev/null | tail -n1 || true

# ---- 5. Build UI and backend reproducibly (FR-2.4) ----
echo "Installing UI dependencies (npm ci from lockfile)..."
if [[ -f "$ROOT/package-lock.json" ]]; then
  (cd "$ROOT" && npm ci)
else
  echo "warning: no package-lock.json; running npm install (prefer npm ci with lockfile for reproducible builds)." >&2
  (cd "$ROOT" && npm install)
fi
echo "Building UI for production (next build)..."
# VM mode must use relative same-origin API path, not localhost, to avoid browser CORS
export NEXT_PUBLIC_BENCH_API_BASE="${NEXT_PUBLIC_BENCH_API_BASE:-/api/v1}"
echo "NEXT_PUBLIC_BENCH_API_BASE=$NEXT_PUBLIC_BENCH_API_BASE (relative same-origin, no CORS)"
(cd "$ROOT" && npm run build)

echo "Building Go backend..."
(cd "$ROOT/backend" && go build -o bin/qbench-server ./cmd/qbench-server)

# ---- 6. Discover public origin and TLS (FR-3, §7) ----
discover_host() {
  # Prefer explicit QBENCH_PUBLIC_HOST, then QBENCH_PUBLIC_ORIGIN host, then hostname -f, then primary IP
  if [[ -n "${QBENCH_PUBLIC_HOST:-}" ]]; then echo "$QBENCH_PUBLIC_HOST"; return; fi
  if [[ -n "${QBENCH_PUBLIC_ORIGIN:-}" ]]; then
    echo "$QBENCH_PUBLIC_ORIGIN" | sed -E 's|https?://||; s|:.*||; s|/.*||'
    return
  fi
  local h=""
  h=$(hostname -f 2>/dev/null || hostname 2>/dev/null || echo "")
  if [[ -n "$h" && "$h" != "localhost" && "$h" != "localhost.localdomain" ]]; then echo "$h"; return; fi
  # Primary IP via route
  local ip=""
  if command -v ip >/dev/null 2>&1; then ip=$(ip route get 1.1.1.1 2>/dev/null | grep -oE 'src [0-9.]+' | awk '{print $2}' | head -n1); fi
  if [[ -z "$ip" ]] && command -v hostname >/dev/null 2>&1; then ip=$(hostname -I 2>/dev/null | awk '{print $1}'); fi
  if [[ -n "$ip" && "$ip" != "127.0.0.1" && "$ip" != "::1" ]]; then echo "$ip"; return; fi
  echo "localhost"
}
DISCOVERED_HOST=$(discover_host)
# Never select loopback or container-only interface as public URL (FR-6)
if [[ "$DISCOVERED_HOST" == "127.0.0.1" || "$DISCOVERED_HOST" == "localhost" ]]; then
  echo "warning: discovered host is loopback ($DISCOVERED_HOST); public URL will not be reachable from other machines. Set QBENCH_PUBLIC_ORIGIN=https://<VM-host-or-IP>:${PUBLIC_PORT} explicitly." >&2
fi
# TLS cert handling: use provided certs, else generate self-signed pilot cert with SAN for host and IP
CERT_DIR="${QBENCH_TLS_CERT_DIR:-$DATA_DIR/certs}"
QBENCH_TLS_CERT="${QBENCH_TLS_CERT:-$CERT_DIR/tls.crt}"
QBENCH_TLS_KEY="${QBENCH_TLS_KEY:-$CERT_DIR/tls.key}"
TLS_MODE="http"
if [[ -f "$QBENCH_TLS_CERT" && -f "$QBENCH_TLS_KEY" ]]; then
  TLS_MODE="https"
  echo "TLS: using cert $QBENCH_TLS_CERT key $QBENCH_TLS_KEY"
elif command -v openssl >/dev/null 2>&1 && [[ "$DISCOVERED_HOST" != "localhost" ]]; then
  echo "TLS: no cert at $QBENCH_TLS_CERT; generating self-signed pilot cert for $DISCOVERED_HOST (replace with trusted cert for org-wide use)..."
  mkdir -p "$CERT_DIR"
  DISCOVERED_IP=""
  if command -v hostname >/dev/null 2>&1; then DISCOVERED_IP=$(hostname -I 2>/dev/null | awk '{print $1}'); fi
  SAN="DNS:$DISCOVERED_HOST"
  if [[ -n "$DISCOVERED_IP" && "$DISCOVERED_IP" != "127.0.0.1" ]]; then SAN="$SAN,IP:$DISCOVERED_IP"; fi
  SAN="$SAN,IP:127.0.0.1,DNS:localhost"
  openssl req -x509 -nodes -days 365 -newkey rsa:2048 \
    -keyout "$QBENCH_TLS_KEY" -out "$QBENCH_TLS_CERT" \
    -subj "/CN=$DISCOVERED_HOST/O=Q-Bench Pilot" \
    -addext "subjectAltName=$SAN" 2>/dev/null && TLS_MODE="https" && chmod 640 "$QBENCH_TLS_KEY" "$QBENCH_TLS_CERT" 2>/dev/null || true
  if [[ "$TLS_MODE" == "https" ]]; then echo "TLS: generated self-signed cert $QBENCH_TLS_CERT (SAN $SAN) — not browser-trusted; provision trusted cert for org use." >&2
  else echo "TLS: self-signed generation failed; falling back to http (isolated dev only, not org-wide)." >&2
  fi
else
  echo "TLS: no cert and openssl unavailable; serving http on :$PUBLIC_PORT. Org-wide use must use https with trusted cert (IP SAN if IP)." >&2
fi
if [[ "$TLS_MODE" == "https" && -z "${QBENCH_PUBLIC_ORIGIN:-}" ]]; then
  PUBLIC_ORIGIN="https://$DISCOVERED_HOST:$PUBLIC_PORT"
elif [[ "$TLS_MODE" == "http" && -z "${QBENCH_PUBLIC_ORIGIN:-}" ]]; then
  PUBLIC_ORIGIN="http://$DISCOVERED_HOST:$PUBLIC_PORT"
else
  PUBLIC_ORIGIN="${QBENCH_PUBLIC_ORIGIN:-https://$DISCOVERED_HOST:$PUBLIC_PORT}"
fi
echo "Public origin: $PUBLIC_ORIGIN (TLS $TLS_MODE, discovered host $DISCOVERED_HOST)"

# ---- 7. Start backend, UI, proxy with supervision (FR-2.7) ----
# Use systemd if available and running as appropriate; else fallback to nohup pid files that survive SSH exit.
USE_SYSTEMD=false
if [[ -d /run/systemd/system ]] && command -v systemctl >/dev/null 2>&1 && systemctl is-system-running >/dev/null 2>&1; then
  if [[ "${EUID:-$(id -u)}" -eq 0 ]]; then USE_SYSTEMD=true; echo "Service manager: systemd (system)"; else echo "Service manager: systemd available but not root; using fallback nohup (pids in $LOG_DIR). For systemd user units, run with sudo or configure user systemd." >&2; fi
else
  echo "Service manager: fallback nohup (pid files in $LOG_DIR, survive SSH exit via nohup/disown)"
fi

BACKEND_LOG="$LOG_DIR/backend.log"
UI_LOG="$LOG_DIR/ui.log"
PROXY_LOG="$LOG_DIR/proxy.log"
BACKEND_PIDFILE="$LOG_DIR/backend.pid"
UI_PIDFILE="$LOG_DIR/ui.pid"
PROXY_PIDFILE="$LOG_DIR/proxy.pid"

# Forward QBENCH_* env to backend unchanged; set VM-specific defaults
export QBENCH_ADDR="${QBENCH_ADDR:-127.0.0.1:${BACKEND_PORT}}"
export QBENCH_CORS_ORIGINS="${QBENCH_CORS_ORIGINS:-$PUBLIC_ORIGIN}"
export QBENCH_PUBLIC_ORIGIN="$PUBLIC_ORIGIN"
export QBENCH_DATA_DIR="$DATA_DIR"
# Do not expose backend on public interface when behind proxy (FR-3)
if [[ "$QBENCH_ADDR" != "127.0.0.1:"* && "$QBENCH_ADDR" != "localhost:"* && "$QBENCH_ADDR" != "[::1]:"* ]]; then
  echo "warning: QBENCH_ADDR=$QBENCH_ADDR is not loopback; backend will be exposed beyond proxy. Use 127.0.0.1:${BACKEND_PORT} behind proxy." >&2
fi
export QBENCH_BACKEND_URL="$BACKEND_URL"
export QBENCH_UI_URL="$UI_URL"
export QBENCH_PUBLIC_PORT="$PUBLIC_PORT"
export QBENCH_TLS_CERT QBENCH_TLS_KEY
# Secure cookie must be false for http pilot fallback, true for https org use
if [[ "$TLS_MODE" == "http" ]]; then export QBENCH_SESSION_COOKIE_SECURE="false"; fi

# Prevent accidental Docker TCP exposure (FR security)
if [[ -n "${DOCKER_HOST:-}" ]] && [[ "$DOCKER_HOST" == tcp://* ]]; then
  echo "warning: DOCKER_HOST=$DOCKER_HOST exposes Docker daemon on TCP; restrict to unix socket on this VM." >&2
fi

start_nohup() {
  local name="$1" pidfile="$2" log="$3"; shift 3
  if [[ -f "$pidfile" ]] && kill -0 "$(cat "$pidfile" 2>/dev/null)" 2>/dev/null; then
    echo "$name already running (pid $(cat "$pidfile"))"
    return 0
  fi
  echo "Starting $name: $* (log $log)"
  nohup "$@" >"$log" 2>&1 &
  local pid=$!
  echo "$pid" >"$pidfile"
  disown || true
  sleep 1
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "error: $name failed to start; see $log" >&2
    tail -n 50 "$log" >&2 || true
    return 1
  fi
  echo "$name started pid $pid"
}

if [[ "$USE_SYSTEMD" == "true" ]]; then
  # Systemd units (system-wide) — idempotent reload
  cat > /etc/systemd/system/qbench-backend.service <<EOF
[Unit]
Description=Q-Bench Go API (loopback ${QBENCH_ADDR})
After=network.target docker.service
Requires=docker.service
[Service]
Type=simple
WorkingDirectory=$ROOT/backend
Environment=QBENCH_ADDR=${QBENCH_ADDR}
Environment=QBENCH_DATA_DIR=${DATA_DIR}
Environment=QBENCH_CORS_ORIGINS=${QBENCH_CORS_ORIGINS}
Environment=QBENCH_PUBLIC_ORIGIN=${PUBLIC_ORIGIN}
Environment=QBENCH_LLM_ENABLED=${QBENCH_LLM_ENABLED:-false}
Environment=QBENCH_LLM_API_BASE=${QBENCH_LLM_API_BASE:-https://tokens.corp.nutanix.com/enterpriseai/gateway/v1}
Environment=QBENCH_LLM_MODEL=${QBENCH_LLM_MODEL:-muse-spark-816b}
EnvironmentFile=-/etc/qbench/env
ExecStart=$ROOT/backend/bin/qbench-server
Restart=on-failure
RestartSec=5
StandardOutput=append:$BACKEND_LOG
StandardError=append:$BACKEND_LOG
ReadWritePaths=$DATA_DIR $LOG_DIR
[Install]
WantedBy=multi-user.target
EOF
  cat > /etc/systemd/system/qbench-ui.service <<EOF
[Unit]
Description=Q-Bench Next.js UI (loopback ${UI_URL})
After=qbench-backend.service
[Service]
Type=simple
WorkingDirectory=$ROOT
Environment=NEXT_PUBLIC_BENCH_API_BASE=/api/v1
Environment=PORT=${UI_PORT}
Environment=HOSTNAME=127.0.0.1
Environment=QBENCH_BACKEND_URL=${BACKEND_URL}
ExecStart=/usr/bin/env npm run start -- -p ${UI_PORT} -H 127.0.0.1
Restart=on-failure
StandardOutput=append:$UI_LOG
StandardError=append:$UI_LOG
[Install]
WantedBy=multi-user.target
EOF
  cat > /etc/systemd/system/qbench-proxy.service <<EOF
[Unit]
Description=Q-Bench TLS proxy :${PUBLIC_PORT} → UI+API
After=qbench-ui.service qbench-backend.service
[Service]
Type=simple
WorkingDirectory=$ROOT
Environment=QBENCH_PUBLIC_PORT=${PUBLIC_PORT}
Environment=QBENCH_UI_URL=${UI_URL}
Environment=QBENCH_BACKEND_URL=${BACKEND_URL}
Environment=QBENCH_TLS_CERT=${QBENCH_TLS_CERT}
Environment=QBENCH_TLS_KEY=${QBENCH_TLS_KEY}
ExecStart=/usr/bin/node $ROOT/scripts/vm-proxy.mjs
Restart=on-failure
StandardOutput=append:$PROXY_LOG
StandardError=append:$PROXY_LOG
[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable --now qbench-backend qbench-ui qbench-proxy
  echo "systemd services enabled and started"
else
  # Fallback: nohup with pid files, survives shell exit
  start_nohup "qbench-backend" "$BACKEND_PIDFILE" "$BACKEND_LOG" env QBENCH_ADDR="$QBENCH_ADDR" QBENCH_CORS_ORIGINS="$QBENCH_CORS_ORIGINS" QBENCH_PUBLIC_ORIGIN="$PUBLIC_ORIGIN" QBENCH_DATA_DIR="$DATA_DIR" "$ROOT/backend/bin/qbench-server"
  # Pass through LLM env if set
  start_nohup "qbench-ui" "$UI_PIDFILE" "$UI_LOG" env NEXT_PUBLIC_BENCH_API_BASE=/api/v1 PORT="$UI_PORT" HOSTNAME=127.0.0.1 QBENCH_BACKEND_URL="$BACKEND_URL" npm run start -- -p "$UI_PORT" -H 127.0.0.1
  start_nohup "qbench-proxy" "$PROXY_PIDFILE" "$PROXY_LOG" node "$ROOT/scripts/vm-proxy.mjs"
fi

# NAI gateway reachability report (FR-4)
if [[ "${QBENCH_LLM_ENABLED:-false}" == "true" ]]; then
  echo "Chat assistant: live NAI enabled (gateway ${QBENCH_LLM_API_BASE:-default} model ${QBENCH_LLM_MODEL:-default}) — each user must still submit their own NuToken via UI/session."
  # Prove outbound TLS works without disabling verification; expect 401 anonymously
  if curl -fs --max-time 5 "${QBENCH_LLM_API_BASE:-https://tokens.corp.nutanix.com/enterpriseai/gateway/v1}/models" >/dev/null 2>&1; then
    echo "NAI gateway: unexpectedly reachable without auth (check gateway); user NuToken still required."
  else
    echo "NAI gateway: not anonymously reachable (expected 401); backend will validate per-user NuToken via NAI on POST /api/v1/auth/session."
  fi
else
  echo "Chat assistant: disabled (set QBENCH_LLM_ENABLED=true with approved gateway settings to enable live NAI). UI remains usable for manual configuration."
fi

# ---- 8. Wait for health checks, then print URL/status/logs (FR-2.8, FR-6) ----
echo "Waiting for services to become healthy..."
HEALTH_OK=false
for _ in $(seq 1 90); do
  BACKEND_HEALTH=false; UI_HEALTH=false
  if curl -fs "$BACKEND_URL/healthz" >/dev/null 2>&1; then BACKEND_HEALTH=true; fi
  if curl -fs "$UI_URL" >/dev/null 2>&1; then UI_HEALTH=true; fi
  if [[ "$BACKEND_HEALTH" == "true" && "$UI_HEALTH" == "true" ]]; then HEALTH_OK=true; break; fi
  sleep 1
done
if [[ "$HEALTH_OK" != "true" ]]; then
  echo "warning: backend/UI did not become healthy within 90s. Check $BACKEND_LOG $UI_LOG and docker status; proxy may still be starting." >&2
fi
# Public origin check via proxy (must succeed before printing URL)
PUBLIC_OK=false
CURL_TLS_FLAG=""
if [[ "$TLS_MODE" == "https" ]]; then
  # Self-signed in pilot needs -k; trusted cert should verify without -k — try strict first
  if curl -fs --max-time 5 "$PUBLIC_ORIGIN/healthz" >/dev/null 2>&1; then PUBLIC_OK=true
  elif curl -kfs --max-time 5 "$PUBLIC_ORIGIN/healthz" >/dev/null 2>&1; then PUBLIC_OK=true; CURL_TLS_FLAG="-k (self-signed)"; echo "note: public origin $PUBLIC_ORIGIN/healthz requires -k (self-signed); replace with trusted cert for org use." >&2
  fi
  # Also check API via proxy
  if [[ "$PUBLIC_OK" == "true" ]] && ! curl -kfs --max-time 5 "$PUBLIC_ORIGIN/api/v1/schema" >/dev/null 2>&1; then echo "warning: proxy /api/v1 not yet serving via $PUBLIC_ORIGIN (check $PROXY_LOG)" >&2; PUBLIC_OK=false; fi
else
  if curl -fs --max-time 5 "$PUBLIC_ORIGIN/healthz" >/dev/null 2>&1; then PUBLIC_OK=true; fi
fi

echo ""
if [[ "$PUBLIC_OK" == "true" ]]; then
  printf '\033[1;32mQ-Bench VM is running. Open %s in an authorized browser. Backend %s (loopback only) and UI %s proxied via :%s.\033[0m\n' "$PUBLIC_ORIGIN" "$BACKEND_URL" "$UI_URL" "$PUBLIC_PORT"
else
  printf '\033[1;33mServices starting; public origin %s not yet healthy — check firewall/NAT and proxy logs. Backend %s UI %s\033[0m\n' "$PUBLIC_ORIGIN" "$BACKEND_URL" "$UI_URL"
  echo "VM network prerequisites: VM NIC, route, firewall/security policy, and any NAT/port-forward must be configured by admin; start.vm.sh cannot configure Prism/upstream rules." >&2
  if [[ "$TLS_MODE" == "http" ]]; then echo "Plain http is for isolated local dev only; org-wide use requires https with trusted cert containing IP SAN or DNS SAN." >&2; fi
  echo "If you used a raw IP, cert must contain that IP as SAN; otherwise use internal DNS resolving to the VM." >&2
fi
echo "Status: $( [[ "$USE_SYSTEMD" == "true" ]] && echo "systemctl status qbench-backend qbench-ui qbench-proxy" || echo "./status.vm.sh" )"
echo "Logs:   $BACKEND_LOG $UI_LOG $PROXY_LOG  (also ./logs.vm.sh)"
echo "Data:   $DATA_DIR/{datasets,runs} (persistent, survives restarts/upgrades)"
echo "Stop:   $( [[ "$USE_SYSTEMD" == "true" ]] && echo "sudo systemctl stop qbench-proxy qbench-ui qbench-backend  or ./stop.vm.sh" || echo "./stop.vm.sh" )"
echo "Concurrency: QBENCH_MAX_CONCURRENT_RUNS=${QBENCH_MAX_CONCURRENT_RUNS:-1} (queued beyond limit)"
echo "Access control: $( [[ -n "${QBENCH_SSO_ENABLED:-}" ]] && echo "corporate SSO" || echo "restricted network/VPN allowlist — do not advertise org-wide until SSO configured (PRD §7)" )"
if [[ -n "$CURL_TLS_FLAG" ]]; then echo "TLS: self-signed cert in use ($QBENCH_TLS_CERT) — browsers will warn until trusted cert is provisioned."; fi
echo ""
echo "Verify from a second machine (not localhost on VM): curl $CURL_TLS_FLAG $PUBLIC_ORIGIN/healthz && curl $CURL_TLS_FLAG $PUBLIC_ORIGIN/api/v1/schema | head"
