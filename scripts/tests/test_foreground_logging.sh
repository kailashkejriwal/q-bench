#!/usr/bin/env bash
# Focused test for foreground backend-only logging — verifies start.vm.sh streams only backend logs,
# suppresses UI/proxy, handles signals gracefully, creates no log/pid files, and emits NAI diagnostics redacted.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="$ROOT/start.vm.sh"
LLM_GO="$ROOT/backend/internal/llm/llm.go"
AUTH_GO="$ROOT/backend/internal/api/auth.go"
CHAT_GO="$ROOT/backend/internal/api/chat.go"
STATUS_SH="$ROOT/status.vm.sh"
STOP_SH="$ROOT/stop.vm.sh"
PASS=0
FAIL=0

assert_contains() {
  local haystack="$1" needle="$2" msg="$3"
  if echo "$haystack" | grep -qF "$needle"; then echo "  ✓ $msg"; PASS=$((PASS+1))
  else echo "  ✗ $msg — missing '$needle' in: $haystack"; FAIL=$((FAIL+1)); fi
}
assert_not_contains() {
  local haystack="$1" needle="$2" msg="$3"
  if ! echo "$haystack" | grep -qF "$needle"; then echo "  ✓ $msg"; PASS=$((PASS+1))
  else echo "  ✗ $msg — unexpected '$needle' in: $haystack"; FAIL=$((FAIL+1)); fi
}
assert_file_absent() {
  local path="$1" msg="$2"
  if [[ ! -e "$path" ]]; then echo "  ✓ $msg"; PASS=$((PASS+1))
  else echo "  ✗ $msg — still exists: $path"; FAIL=$((FAIL+1)); fi
}
assert_file_contains() {
  local file="$1" needle="$2" msg="$3"
  if grep -qF "$needle" "$file" 2>/dev/null; then echo "  ✓ $msg"; PASS=$((PASS+1))
  else echo "  ✗ $msg — missing '$needle' in $file"; FAIL=$((FAIL+1)); fi
}
assert_file_not_contains() {
  local file="$1" needle="$2" msg="$3"
  if ! grep -qF "$needle" "$file" 2>/dev/null; then echo "  ✓ $msg"; PASS=$((PASS+1))
  else echo "  ✗ $msg — unexpected '$needle' in $file"; FAIL=$((FAIL+1)); fi
}

echo "== Test 1: foreground attached, no detached manager =="
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" | grep -v "^[[:space:]]*echo" || true)" "nohup" "no nohup in code"
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" | grep -v "^[[:space:]]*echo" || true)" "disown" "no disown in code"
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" || true)" "systemd" "no systemd in code (except maybe comments)"
assert_not_contains "$(cat "$SCRIPT")" "systemctl daemon-reload" "no systemctl daemon-reload"
assert_not_contains "$(cat "$SCRIPT")" "systemctl enable" "no systemctl enable"
assert_contains "$(grep -n "foreground" "$SCRIPT" | head)" "foreground" "mentions foreground mode"
assert_contains "$(grep -n "CHILD_PIDS" "$SCRIPT" | head)" "CHILD_PIDS" "tracks CHILD_PIDS array"
assert_contains "$(grep -n "wait.*BACKEND_PID" "$SCRIPT" | head)" "wait" "waits on backend PID"

echo ""
echo "== Test 2: only backend logs visible, UI/proxy suppressed =="
assert_contains "$(grep -n "Backend logs" "$SCRIPT" | head)" "Backend logs" "announces backend logs streaming"
assert_contains "$(grep -n "only backend" "$SCRIPT" | head)" "only backend" "states only backend visible"
assert_contains "$(grep -n "suppressed" "$SCRIPT" | head)" "suppressed" "states UI/proxy suppressed"
# UI/proxy must be redirected to /dev/null via start_suppressed helper
if grep -q '>/dev/null 2>&1 &' "$SCRIPT" && grep -q 'start_suppressed.*qbench-ui' "$SCRIPT" && grep -q 'start_suppressed.*qbench-proxy' "$SCRIPT"; then echo "  ✓ UI and proxy suppressed to /dev/null via start_suppressed"; PASS=$((PASS+1)); else echo "  ✗ UI/proxy not suppressed to /dev/null"; FAIL=$((FAIL+1)); fi
# Backend must NOT be suppressed — it should not have >/dev/null on its line, but should be tracked
if grep -q 'qbench-server.*&' "$SCRIPT" && ! grep -q 'qbench-server.*>/dev/null' "$SCRIPT"; then echo "  ✓ backend not suppressed (streams to terminal)"; PASS=$((PASS+1)); else echo "  ✗ backend suppression incorrect"; FAIL=$((FAIL+1)); fi
# Ensure backend is the only foreground-streaming log
assert_contains "$(grep -n "Backend logs (only backend)" "$SCRIPT" | head)" "Backend logs (only backend)" "explicit backend-only header"

echo ""
echo "== Test 3: signal handling — Ctrl-C, SIGTERM, SIGHUP, SSH closure =="
assert_contains "$(grep -n "trap.*INT" "$SCRIPT" | head)" "INT" "traps SIGINT (Ctrl-C)"
assert_contains "$(grep -n "trap.*TERM" "$SCRIPT" | head)" "TERM" "traps SIGTERM"
assert_contains "$(grep -n "trap.*HUP" "$SCRIPT" | head)" "HUP" "traps SIGHUP (SSH closure)"
assert_contains "$(grep -n "handle_signal" "$SCRIPT" | head)" "handle_signal" "defines handle_signal"
assert_contains "$(grep -n "cleanup_children" "$SCRIPT" | head)" "cleanup_children" "defines cleanup_children"
assert_contains "$(grep -n "only children" "$SCRIPT" | head)" "only children" "states only children are stopped"
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" || true)" "killall" "no broad killall"
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" || true)" "pkill -9" "no broad pkill -9 in start script"
# Check graceful: TERM then wait then KILL (kill defaults to TERM, so check either form)
if grep -q "kill.*TERM\|kill \"\$pid\"" "$SCRIPT"; then echo "  ✓ graceful TERM first"; PASS=$((PASS+1)); else echo "  ✗ graceful TERM first — missing kill TERM handling"; FAIL=$((FAIL+1)); fi
assert_contains "$(grep -n "kill -9" "$SCRIPT" | head)" "kill -9" "then force KILL after grace period"
assert_contains "$(grep -n "Shutting down" "$SCRIPT" | head)" "Shutting down" "logs shutdown reason"

echo ""
echo "== Test 4: no log files, log directories, or PID files created =="
assert_not_contains "$(cat "$SCRIPT")" "BACKEND_LOG=" "no BACKEND_LOG variable"
assert_not_contains "$(cat "$SCRIPT")" "UI_LOG=" "no UI_LOG variable"
assert_not_contains "$(cat "$SCRIPT")" "PROXY_LOG=" "no PROXY_LOG variable"
assert_not_contains "$(cat "$SCRIPT")" "PIDFILE=" "no PIDFILE variable"
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" || true)" "LOG_DIR=" "no LOG_DIR for service logs"
assert_not_contains "$(cat "$SCRIPT")" "mkdir -p.*LOG_DIR" "no mkdir LOG_DIR"
assert_not_contains "$(cat "$SCRIPT")" ">>.*\.log" "no appending to log files"
assert_not_contains "$(cat "$SCRIPT")" ".pid" "no pid file handling"
# Should still create DATA_DIR/datasets/runs but not logs
assert_contains "$(grep -n "mkdir -p.*DATA_DIR" "$SCRIPT" | head)" "mkdir -p" "still creates DATA_DIR"
assert_contains "$(grep -n "datasets" "$SCRIPT" | head)" "datasets" "still handles datasets"
assert_contains "$(grep -n "runs" "$SCRIPT" | head)" "runs" "still handles runs"
# Must not delete existing logs/datasets/runs/certs on startup (ignore comments)
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" || true)" "rm -rf.*logs" "never deletes logs"
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" || true)" "rm -rf.*DATA_DIR" "never deletes data dir"
assert_not_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" || true)" "docker.*prune" "never runs docker prune in code"

echo ""
echo "== Test 5: logs.vm.sh removed and docs updated =="
assert_file_absent "$ROOT/logs.vm.sh" "logs.vm.sh removed"
assert_file_not_contains "$ROOT/docs/VM_DEPLOYMENT.md" "logs.vm.sh" "VM deployment docs no longer reference logs.vm.sh"
assert_file_not_contains "$ROOT/README.md" "logs.vm.sh" "README no longer references logs.vm.sh"
assert_file_not_contains "$ROOT/backend/README.md" "logs.vm.sh" "backend README no longer references logs.vm.sh as lifecycle (now correctly describes foreground)"
# status/stop should not reference logs.vm.sh
assert_file_not_contains "$STATUS_SH" "logs.vm.sh" "status.vm.sh no longer references logs.vm.sh"
assert_file_not_contains "$STOP_SH" "logs.vm.sh" "stop.vm.sh no longer references logs.vm.sh"
# status should mention foreground
assert_file_contains "$STATUS_SH" "foreground" "status.vm.sh mentions foreground mode"
assert_file_contains "$STATUS_SH" "Logs: foreground only" "status correctly says logs are foreground only"

echo ""
echo "== Test 6: startup failures cleanup and return useful error =="
assert_contains "$(grep -n "qbench-backend failed to start" "$SCRIPT" | head)" "qbench-backend failed" "backend startup failure detected"
assert_contains "$(grep -n "qbench-ui failed to start" "$SCRIPT" | head)" "qbench-ui failed" "UI startup failure detected"
assert_contains "$(grep -n "qbench-proxy failed to start" "$SCRIPT" | head)" "qbench-proxy failed" "proxy startup failure detected"
assert_contains "$(grep -n "cleanup_children" "$SCRIPT" | head)" "cleanup_children" "cleanup on failure"
# Check that failure paths trap - EXIT and exit 1
if grep -q "trap - EXIT" "$SCRIPT" && grep -q "exit 1" "$SCRIPT"; then echo "  ✓ failure paths cleanup and exit 1"; PASS=$((PASS+1)); else echo "  ✗ failure paths missing cleanup/exit"; FAIL=$((FAIL+1)); fi
# Check that backend dying during health check is caught
assert_contains "$(grep -n "backend died during startup" "$SCRIPT" | head)" "backend died" "detects backend death during health wait"
assert_contains "$(grep -n "ui.*died during startup" "$SCRIPT" | head)" "died during startup" "detects UI/proxy death during health wait"

echo ""
echo "== Test 7: NAI diagnostics — method/endpoint, Origin, model, status, correlation ID, bounded body, redacted, not forwarding Origin =="
# Check llm.go diagnostics
assert_file_contains "$LLM_GO" "[NAI]" "llm.go emits [NAI] diagnostics"
assert_file_contains "$LLM_GO" "method" "logs method"
assert_file_contains "$LLM_GO" "status=" "logs status"
assert_file_contains "$LLM_GO" "model=" "logs selected model"
assert_file_contains "$LLM_GO" "corr=" "logs correlation ID"
assert_file_contains "$LLM_GO" "body=" "logs bounded body"
assert_file_contains "$LLM_GO" "Origin header: not forwarded" "logs Origin not forwarded note"
assert_file_contains "$LLM_GO" "Do not forward browser Origin" "explicitly documents not forwarding Origin"
assert_file_contains "$LLM_GO" "Redact" "redacts tokens"
assert_file_contains "$LLM_GO" "boundedBody" "has boundedBody helper"
assert_file_contains "$LLM_GO" "correlationID" "has correlationID helper"
assert_file_contains "$LLM_GO" "extractModel" "has extractModel helper"
# Check that Origin header is never set on outbound request
assert_file_not_contains "$LLM_GO" "req.Header.Set.*Origin" "never sets Origin on outbound NAI request"
# Check auth/chat log inbound Origin but not forward
assert_file_contains "$AUTH_GO" "inbound POST /api/v1/auth/session Origin" "authCreate logs inbound Origin"
assert_file_contains "$AUTH_GO" "not forwarded to NAI" "authCreate notes not forwarded"
assert_file_contains "$CHAT_GO" "inbound" "chat handlers log inbound Origin"
assert_file_contains "$CHAT_GO" "not forwarded to NAI" "chat notes not forwarded"
# Ensure redaction in diagnostics
assert_file_contains "$LLM_GO" "Bearer" "handles Bearer redaction"
# Ensure no logging of prompts/cookies directly
assert_file_not_contains "$LLM_GO" "Authorization.*token" "does not log raw Authorization with token"
# Check status/stop updated
assert_file_contains "$ROOT/docs/VM_DEPLOYMENT.md" "Backend NAI diagnostics" "docs mention NAI diagnostics"
assert_file_contains "$ROOT/docs/VM_DEPLOYMENT.md" "Origin presence" "docs mention Origin presence"
assert_file_contains "$ROOT/docs/VM_DEPLOYMENT.md" "redacted" "docs mention redacted"

echo ""
echo "== Test 8: no orphaned services after foreground exit — only children tracked are killed =="
# Ensure cleanup only kills CHILD_PIDS, not unrelated
assert_contains "$(grep -n "for pid in.*CHILD_PIDS" "$SCRIPT" | head)" "CHILD_PIDS" "cleanup iterates CHILD_PIDS only"
assert_not_contains "$(cat "$SCRIPT")" "kill -9 -1" "no kill of all processes"
assert_not_contains "$(cat "$SCRIPT")" "pkill -f" "no broad pkill in start script (stop script is narrow)"
# Ensure stop.vm.sh is narrow and checks cmdline
assert_file_contains "$STOP_SH" "kill_by_port" "stop checks ports via kill_by_port"
assert_file_contains "$STOP_SH" "cmdline mismatch" "stop verifies cmdline to avoid killing unrelated"
assert_file_contains "$STOP_SH" "Skipping pid" "stop skips unrelated pids"

echo ""
echo "== Summary: $PASS passed, $FAIL failed =="
if [[ "$FAIL" -ne 0 ]]; then exit 1; else exit 0; fi
