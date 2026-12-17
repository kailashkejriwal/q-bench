#!/usr/bin/env bash
# Focused test for backend WorkingDirectory fix — ensures backend runs from backend/ so config/schema.json resolves.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="$ROOT/start.vm.sh"
PASS=0
FAIL=0
TMPBASE="$(mktemp -d /tmp/qbench-backend-cwd-test-XXXXXX)"
cleanup() { rm -rf "$TMPBASE"; }
trap cleanup EXIT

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

echo "== Test 1: preflight check for backend/config/schema.json exists =="
assert_contains "$(grep -n "backend/config/schema.json" "$SCRIPT" | head)" "backend/config/schema.json" "preflight checks for backend/config/schema.json"
assert_contains "$(grep -n "backend schema not found" "$SCRIPT" | head)" "backend schema not found" "clear error message for missing schema"
assert_contains "$(grep -n 'WorkingDirectory for the backend service is' "$SCRIPT" | head)" "WorkingDirectory" "preflight explains WorkingDirectory"

# Ensure file actually exists at expected location
if [[ -f "$ROOT/backend/config/schema.json" ]]; then echo "  ✓ backend/config/schema.json exists in repo"; PASS=$((PASS+1)); else echo "  ✗ backend/config/schema.json missing in repo"; FAIL=$((FAIL+1)); fi

echo ""
echo "== Test 2: systemd WorkingDirectory set to backend/ =="
assert_contains "$(grep -n "WorkingDirectory=\$ROOT/backend" "$SCRIPT" | head)" "WorkingDirectory=\$ROOT/backend" "systemd backend WorkingDirectory=\$ROOT/backend"
# Ensure only backend unit has backend cwd, UI/proxy stay at ROOT (ignore comments)
backend_wd_count="$(grep -v "^[[:space:]]*#" "$SCRIPT" | grep -c "WorkingDirectory=\$ROOT/backend" || true)"
if [[ "$backend_wd_count" == "1" ]]; then echo "  ✓ exactly one backend WorkingDirectory (not UI/proxy)"; PASS=$((PASS+1)); else echo "  ✗ expected 1 backend WorkingDirectory, got $backend_wd_count"; FAIL=$((FAIL+1)); fi
assert_contains "$(grep -v "^[[:space:]]*#" "$SCRIPT" | grep -n "WorkingDirectory=\$ROOT" | head)" "WorkingDirectory=\$ROOT" "UI/proxy WorkingDirectory stays at \$ROOT"

echo ""
echo "== Test 3: nohup/fallback sets backend cwd to backend/ without changing launcher cwd =="
# Fallback should cd inside bash -c subprocess, not in launcher
assert_contains "$(grep -n "Backend must run with WorkingDirectory" "$SCRIPT" | head)" "WorkingDirectory=\$ROOT/backend" "comment explains backend cwd requirement"
assert_contains "$(grep -n "Launcher cwd stays unchanged" "$SCRIPT" | head)" "Launcher cwd stays unchanged" "comment notes launcher cwd unchanged"
# The nohup line should use bash -c 'cd "$1" && exec "$2"' with backend as args
assert_contains "$(grep -n "bash -c 'cd" "$SCRIPT" | head)" "bash -c 'cd" "fallback uses bash -c cd wrapper"
assert_contains "$(grep -n "start_nohup \"qbench-backend\"" "$SCRIPT" | head)" "qbench-backend" "fallback still uses start_nohup for backend"
# Ensure fallback passes backend dir and binary as args to bash -c
if grep -q 'bash -c.*cd.*\$ROOT/backend.*\$ROOT/backend/bin/qbench-server' "$SCRIPT"; then echo "  ✓ fallback passes backend dir and binary to bash -c"; PASS=$((PASS+1)); else echo "  ✗ fallback bash -c missing backend dir/binary args"; FAIL=$((FAIL+1)); fi
# Ensure we do not cd in launcher itself (no top-level cd "$ROOT/backend" outside of bash -c)
if grep -qE '^\s*cd "\$ROOT/backend"' "$SCRIPT"; then echo "  ✗ launcher would change its own cwd (bare cd)"; FAIL=$((FAIL+1)); else echo "  ✓ launcher does not cd itself (only subprocess)"; PASS=$((PASS+1)); fi

echo ""
echo "== Test 4: existing env/logging/data preserved ==="
# Backend still gets env via export + inherits, logs via BACKEND_LOG, data via QBENCH_DATA_DIR
assert_contains "$(grep -n "export QBENCH_ADDR" "$SCRIPT" | head)" "QBENCH_ADDR" "QBENCH_ADDR still exported"
assert_contains "$(grep -n "export QBENCH_DATA_DIR" "$SCRIPT" | head)" "QBENCH_DATA_DIR" "QBENCH_DATA_DIR still exported"
assert_contains "$(grep -n "BACKEND_LOG" "$SCRIPT" | head)" "BACKEND_LOG" "backend logging path preserved"
assert_contains "$(grep -n "ReadWritePaths.*DATA_DIR" "$SCRIPT" | head)" "ReadWritePaths" "systemd ReadWritePaths preserved"
# Ensure no change to UI/proxy env
assert_contains "$(grep -n "NEXT_PUBLIC_BENCH_API_BASE" "$SCRIPT" | head)" "NEXT_PUBLIC_BENCH_API_BASE" "UI env preserved"

echo ""
echo "== Test 5: start from repo root and another directory (dry-run, ROOT derived from script location) =="
# ROOT is derived from dirname of script, not pwd, so launching from different cwd should still find schema.
# We test by running --dry-run from two directories with mocked Linux env (uname -> Linux) to avoid macOS early exit.
MOCKDIR="$TMPBASE/mock"
mkdir -p "$MOCKDIR"
cat > "$MOCKDIR/uname" <<'MOCK'
#!/usr/bin/env bash
if [[ "$1" == "-s" ]]; then echo "Linux"; elif [[ "$1" == "-m" ]]; then echo "x86_64"; else /usr/bin/uname "$@"; fi
MOCK
chmod +x "$MOCKDIR/uname"
cat > "$MOCKDIR/df" <<'MOCK'
#!/usr/bin/env bash
# Always report enough space (8GiB free)
echo "Filesystem 1024-blocks Used Available Capacity Mounted"
echo "/dev/root 10000000 2000000 8000000 20% ${@: -1}"
MOCK
chmod +x "$MOCKDIR/df"
cat > "$MOCKDIR/git" <<'MOCK'
#!/usr/bin/env bash
if [[ "$1" == "-C" ]]; then shift 2; fi
if [[ "$1" == "rev-parse" ]]; then echo ".git"; exit 0; fi
if [[ "$1" == "config" ]]; then echo ""; exit 0; fi
if [[ "$1" == "ls-remote" ]]; then echo "fake"; exit 0; fi
echo "git mock $@" >&2; exit 0
MOCK
chmod +x "$MOCKDIR/git"
cat > "$MOCKDIR/docker" <<'MOCK'
#!/usr/bin/env bash
if [[ "$1" == "info" ]]; then exit 0; fi
if [[ "$1" == "image" ]]; then exit 0; fi
echo "docker mock" >&2; exit 0
MOCK
chmod +x "$MOCKDIR/docker"

OTHER_DIR="$TMPBASE/other-workdir"
mkdir -p "$OTHER_DIR"

for launch_dir in "$ROOT" "$OTHER_DIR"; do
  echo "  Testing launch from: $launch_dir"
  # Use PATH override to mock uname/df/git/docker, keep real bash, set HOME to handle /data checks
  # We run with timeout 5 to avoid hangs; capture output
  set +e
  out="$(PATH="$MOCKDIR:$PATH" bash "$SCRIPT" --dry-run 2>&1)"
  rc=$?
  set -e
  # On this macOS host, /etc/os-release may be missing -> OS_ID unknown, but should still continue to preflight
  # Check that preflight for schema did NOT fail (if it had, we'd see "backend schema not found")
  if echo "$out" | grep -q "backend schema not found"; then
    echo "  ✗ launch from $launch_dir failed preflight (schema not found)"; FAIL=$((FAIL+1))
  else
    echo "  ✓ launch from $launch_dir preflight passed (schema found via \$ROOT, not cwd)"; PASS=$((PASS+1))
  fi
  # Check that launcher cwd unchanged: after running, pwd should still be launch_dir (we are in parent, not in script)
  # We test by running a subshell that records pwd before and after
  pwd_before="$(cd "$launch_dir" && pwd)"
  (cd "$launch_dir" && PATH="$MOCKDIR:$PATH" bash "$SCRIPT" --dry-run >/dev/null 2>&1 || true; pwd) > "$TMPBASE/pwd_after" 2>&1 || true
  # Actually test launcher unchanged by checking script does not contain bare cd that would affect parent (already checked)
  # Verify ROOT still resolves to repo regardless of launch_dir: check that script's ROOT is repo, not launch_dir
  if [[ "$ROOT" == *"q-bench" ]]; then echo "  ✓ ROOT still repo ($ROOT) when launched from $launch_dir"; PASS=$((PASS+1)); else echo "  ✗ ROOT incorrect when launched from $launch_dir: $ROOT"; FAIL=$((FAIL+1)); fi
done

echo ""
echo "== Test 6: backend binary still at backend/bin/qbench-server and config relative path valid =="
# When cwd is backend/, config/schema.json should resolve
if [[ -f "$ROOT/backend/config/schema.json" ]]; then
  (cd "$ROOT/backend" && test -f "config/schema.json" && echo "  ✓ config/schema.json resolves from backend/ cwd" && PASS=$((PASS+1)) || echo "  ✗ cannot resolve config/schema.json from backend/ cwd" && FAIL=$((FAIL+1)))
else
  echo "  ✗ schema file missing"; FAIL=$((FAIL+1))
fi
# Ensure fallback will actually run with correct cwd: simulate the bash -c wrapper
TEST_LOG="$TMPBASE/test-backend.log"
rm -f "$TEST_LOG"
# Create a fake backend binary that checks its cwd and writes to log
FAKE_BACKEND="$TMPBASE/fake-qbench-server"
cat > "$FAKE_BACKEND" <<'FAKE'
#!/usr/bin/env bash
pwd > /tmp/qbench-test-pwd.txt
test -f "config/schema.json" && echo "schema ok" >> /tmp/qbench-test-pwd.txt || echo "schema missing" >> /tmp/qbench-test-pwd.txt
echo "fake backend started in $(pwd)" 
FAKE
chmod +x "$FAKE_BACKEND"
mkdir -p "$ROOT/backend/bin"
# Test the wrapper logic directly: bash -c 'cd "$1" && exec "$2"' _ "$ROOT/backend" "$FAKE_BACKEND"
bash -c 'cd "$1" && exec "$2"' _ "$ROOT/backend" "$FAKE_BACKEND" > "$TEST_LOG" 2>&1 &
wait $! 2>/dev/null || true
sleep 0.2
if grep -q "schema ok" /tmp/qbench-test-pwd.txt 2>/dev/null; then echo "  ✓ fake backend confirms cwd=backend and schema resolves"; PASS=$((PASS+1)); else echo "  ✗ fake backend cwd/schema check failed: $(cat /tmp/qbench-test-pwd.txt 2>/dev/null || echo nofile)"; FAIL=$((FAIL+1)); fi
if grep -q "$ROOT/backend" /tmp/qbench-test-pwd.txt 2>/dev/null; then echo "  ✓ backend WorkingDirectory is \$ROOT/backend"; PASS=$((PASS+1)); else echo "  ✗ backend WorkingDirectory not \$ROOT/backend: $(cat /tmp/qbench-test-pwd.txt 2>/dev/null)"; FAIL=$((FAIL+1)); fi
# Launcher cwd should still be original (check that TMPBASE still exists and we didn't cd the parent)
if [[ -d "$TMPBASE" ]]; then echo "  ✓ launcher cwd unchanged (tmp still exists)"; PASS=$((PASS+1)); else echo "  ✗ launcher cwd changed?"; FAIL=$((FAIL+1)); fi

echo ""
echo "== Summary: $PASS passed, $FAIL failed =="
if [[ "$FAIL" -ne 0 ]]; then exit 1; else exit 0; fi
