#!/usr/bin/env bash
# Tail Q-Bench VM logs — redacts tokens/cookies before printing.
set -uo pipefail
DATA_DIR="${QBENCH_DATA_DIR:-/var/lib/qbench}"
if [[ ! -d "$DATA_DIR" && -n "${HOME:-}" && -d "$HOME/qbench-data" ]]; then DATA_DIR="$HOME/qbench-data"; fi
if [[ ! -d "$DATA_DIR" ]]; then DATA_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/data"; fi
LOG_DIR="${QBENCH_LOG_DIR:-$DATA_DIR/logs}"

# Usage: logs.vm.sh [backend|ui|proxy|--backend|--ui|--proxy|-b|-u|-p|--help]
# Default (no args) tails all; "backend" tails backend only (no UI logs).
FILTER=""
for arg in "$@"; do case "$arg" in
  backend|--backend|-b) FILTER="backend" ;;
  ui|--ui|-u) FILTER="ui" ;;
  proxy|--proxy|-p) FILTER="proxy" ;;
  --help|-h) echo "Usage: $0 [backend|ui|proxy] — e.g. $0 backend (backend only, no UI logs)"; exit 0 ;;
  *) echo "Unknown arg: $arg (usage: $0 [backend|ui|proxy])" >&2; exit 2 ;;
esac; done

if command -v journalctl >/dev/null 2>&1 && journalctl -u qbench-backend --no-pager -n 5 >/dev/null 2>&1; then
  echo "Tailing journalctl (systemd) — redact manually; tokens never logged by backend." >&2
  case "$FILTER" in
    backend) exec journalctl -u qbench-backend -f --no-pager ;;
    ui) exec journalctl -u qbench-ui -f --no-pager ;;
    proxy) exec journalctl -u qbench-proxy -f --no-pager ;;
    *) exec journalctl -u qbench-backend -u qbench-ui -u qbench-proxy -f --no-pager ;;
  esac
fi
if [[ "$FILTER" == "backend" ]]; then
  echo "Tailing $LOG_DIR/backend.log (redacting Authorization/Cookie/X-NuToken) — backend only, no UI logs" >&2
  tail -F "$LOG_DIR/backend.log" 2>/dev/null | sed -E 's/(Authorization: Bearer) [^ ]+/\1 [redacted]/g; s/(Cookie:.*qbench_session=)[^; ]+/\1[redacted]/g; s/(X-NuToken: )[^ ]+/\1[redacted]/g' || {
    echo "No backend log at $LOG_DIR/backend.log — check $LOG_DIR/backend.log" >&2; ls -l "$LOG_DIR" 2>&1 | cat; }
  exit 0
elif [[ "$FILTER" == "ui" ]]; then
  echo "Tailing $LOG_DIR/ui.log" >&2; tail -F "$LOG_DIR/ui.log" 2>/dev/null | sed -E 's/(Authorization: Bearer) [^ ]+/\1 [redacted]/g; s/(Cookie:.*qbench_session=)[^; ]+/\1[redacted]/g; s/(X-NuToken: )[^ ]+/\1[redacted]/g' || { echo "No ui log at $LOG_DIR/ui.log" >&2; ls -l "$LOG_DIR" 2>&1 | cat; }; exit 0
elif [[ "$FILTER" == "proxy" ]]; then
  echo "Tailing $LOG_DIR/proxy.log" >&2; tail -F "$LOG_DIR/proxy.log" 2>/dev/null | sed -E 's/(Authorization: Bearer) [^ ]+/\1 [redacted]/g; s/(Cookie:.*qbench_session=)[^; ]+/\1[redacted]/g; s/(X-NuToken: )[^ ]+/\1[redacted]/g' || { echo "No proxy log at $LOG_DIR/proxy.log" >&2; ls -l "$LOG_DIR" 2>&1 | cat; }; exit 0
fi
echo "Tailing $LOG_DIR/*.log (redacting Authorization/Cookie/X-NuToken)" >&2
# Redact sensitive headers if they ever appear in logs
tail -F "$LOG_DIR"/*.log 2>/dev/null | sed -E 's/(Authorization: Bearer) [^ ]+/\1 [redacted]/g; s/(Cookie:.*qbench_session=)[^; ]+/\1[redacted]/g; s/(X-NuToken: )[^ ]+/\1[redacted]/g' || {
  echo "No logs at $LOG_DIR — check $LOG_DIR/backend.log $LOG_DIR/ui.log $LOG_DIR/proxy.log" >&2
  ls -l "$LOG_DIR" 2>&1 | cat
}
