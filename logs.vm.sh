#!/usr/bin/env bash
# Tail Q-Bench VM logs — redacts tokens/cookies before printing.
set -uo pipefail
DATA_DIR="${QBENCH_DATA_DIR:-/var/lib/qbench}"
if [[ ! -d "$DATA_DIR" && -n "${HOME:-}" && -d "$HOME/qbench-data" ]]; then DATA_DIR="$HOME/qbench-data"; fi
if [[ ! -d "$DATA_DIR" ]]; then DATA_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/data"; fi
LOG_DIR="${QBENCH_LOG_DIR:-$DATA_DIR/logs}"
if command -v journalctl >/dev/null 2>&1 && journalctl -u qbench-backend --no-pager -n 5 >/dev/null 2>&1; then
  echo "Tailing journalctl -u qbench-* (systemd) — redact manually; tokens never logged by backend." >&2
  exec journalctl -u qbench-backend -u qbench-ui -u qbench-proxy -f --no-pager
fi
echo "Tailing $LOG_DIR/*.log (redacting Authorization/Cookie/X-NuToken)" >&2
# Redact sensitive headers if they ever appear in logs
tail -F "$LOG_DIR"/*.log 2>/dev/null | sed -E 's/(Authorization: Bearer) [^ ]+/\1 [redacted]/g; s/(Cookie:.*qbench_session=)[^; ]+/\1[redacted]/g; s/(X-NuToken: )[^ ]+/\1[redacted]/g' || {
  echo "No logs at $LOG_DIR — check $LOG_DIR/backend.log $LOG_DIR/ui.log $LOG_DIR/proxy.log" >&2
  ls -l "$LOG_DIR" 2>&1 | cat
}
