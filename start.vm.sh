#!/usr/bin/env bash
# Q-Bench VM production launcher — one-command build/start on approved Nutanix Linux VM.
# See PRD §1-10 + docs/VM_DEPLOYMENT.md + docs/VM_APPROVED_RUNTIMES.md for requirements.
# Idempotent and safe to re-run; never deletes datasets/reports on startup.
#
#   git clone <repo> && cd q-bench && ./start.vm.sh
#   https://<VM-host-or-IP>:3000  ← TLS-terminated single origin (proxy on :3000)
#   UI   → 127.0.0.1:3001 (next start, loopback only)
#   API  → 127.0.0.1:8080 (Go, loopback only) via /api/v1 + /healthz through proxy
#
# Options:
#   --dry-run   check prerequisites only, do not build/start
#   --install   allow approved runtime installs into QBENCH_RUNTIME_DIR (requires approved source)
#   QBENCH_PUBLIC_ORIGIN=https://vm.example.com:3000  override discovered URL
#   QBENCH_DATA_DIR=/var/lib/qbench  persistent data outside repo (datasets+runs)
#   QBENCH_RUNTIME_DIR=/data/qbench-runtimes  separate location for approved runtimes (prefer /data)
#   QBENCH_TMP_DIR=/data/tmp  temp/build caches when / is low
#   QBENCH_* passed to backend unchanged (LLM, Docker, etc.)
#
# Git is always run as the invoking user (not via sudo) with bounded timeouts so SSH agent/key is used.
# For missing/outdated Node/Go, only a Nutanix-approved installer source is used, installed into
# QBENCH_RUNTIME_DIR without replacing system runtimes. If that source is unknown, script stops
# with exact blocker and next step instead of guessing URLs or piping arbitrary scripts.
# This script never configures Prism, firewall rules, NAT, SSH tunnels, or port forwarding — those
# remain diagnostics/instructions only. TLS/auth/secrets behavior is preserved.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PUBLIC_PORT="${QBENCH_PUBLIC_PORT:-3000}"
UI_PORT="${QBENCH_UI_PORT:-3001}"
BACKEND_PORT="${QBENCH_BACKEND_PORT:-8080}"
UI_URL="http://127.0.0.1:${UI_PORT}"
BACKEND_URL="http://127.0.0.1:${BACKEND_PORT}"
DRY_RUN=false
ALLOW_INSTALL=false
for arg in "$@"; do case "$arg" in --dry-run) DRY_RUN=true ;; --install) ALLOW_INSTALL=true ;; *) echo "unknown arg: $arg (supported: --dry-run --install)" >&2; exit 2 ;; esac; done

# ---- Repo requirements derived from checked-out metadata (do not hardcode separately) ----
REPO_GO_MIN="$(grep -E '^go [0-9.]+' "$ROOT/backend/go.mod" | awk '{print $2}' || echo "1.21")"
REPO_NODE_MIN="18.17.0" # Next 16.5.2 requires >=18.17
REPO_NODE_RECOMMENDED="20.9.0"
REPO_NPM_MIN="8.0.0"
# Approved sources are external to repo — see docs/VM_APPROVED_RUNTIMES.md; no URLs are invented here.
QBENCH_RUNTIME_DIR="${QBENCH_RUNTIME_DIR:-/data/qbench-runtimes}"
QBENCH_TMP_DIR="${QBENCH_TMP_DIR:-}"
# Timeouts for Git/network (seconds)
GIT_TIMEOUT="${QBENCH_GIT_TIMEOUT:-15}"
CURL_TIMEOUT="${QBENCH_CURL_TIMEOUT:-10}"

# ---- Helpers: never run Git via sudo; use invoking user's SSH agent ----
# If script is invoked via sudo, Git must still run as $SUDO_USER so their SSH key/agent is used.
GIT_AS_USER_CMD=()
if [[ "${EUID:-$(id -u)}" -eq 0 && -n "${SUDO_USER:-}" && "$SUDO_USER" != "root" ]]; then
  # Preserve SSH_AUTH_SOCK for agent forwarding; HOME for ~/.ssh; avoid sudo git
  GIT_AS_USER_CMD=(sudo -u "$SUDO_USER" env "SSH_AUTH_SOCK=${SSH_AUTH_SOCK:-}" "HOME=$(eval echo ~"$SUDO_USER")")
  echo "note: running via sudo as $SUDO_USER — Git will run as $SUDO_USER to use their SSH key/agent (never via sudo git)." >&2
fi
git_as_user() {
  if ((${#GIT_AS_USER_CMD[@]})); then "${GIT_AS_USER_CMD[@]}" git "$@"; else git "$@"; fi
}
# Bounded timeout wrapper: prefers `timeout`, falls back to gtimeout (macOS), else runs without timeout with warning.
run_with_timeout() {
  local secs="$1"; shift
  if command -v timeout >/dev/null 2>&1; then timeout "$secs" "$@"
  elif command -v gtimeout >/dev/null 2>&1; then gtimeout "$secs" "$@"
  else echo "warning: timeout(1) not found; running without bounded timeout (install coreutils/timeout for VM)." >&2; "$@"; fi
}
check_git_access() {
  # Must be a git repo; check remote reachable with bounded timeout and actionable errors.
  if ! git -C "$ROOT" rev-parse --git-dir >/dev/null 2>&1; then
    echo "warning: $ROOT is not a git checkout (no .git); skipping Git remote check (clone via git clone <repo> && cd q-bench)." >&2
    return 0
  fi
  local remote_url
  remote_url="$(git_as_user -C "$ROOT" config --get remote.origin.url 2>/dev/null || echo "")"
  if [[ -z "$remote_url" ]]; then
    echo "note: no git remote.origin.url; skipping remote reachability check." >&2
    return 0
  fi
  echo "Checking Git remote access (as $(whoami), timeout ${GIT_TIMEOUT}s): $remote_url"
  local out rc
  out="$(run_with_timeout "$GIT_TIMEOUT" git_as_user ls-remote --heads "$remote_url" 2>&1 | head -n 20 || true)"
  rc=$?
  if [[ $rc -eq 124 ]]; then
    cat >&2 <<EOF
error: Git remote check timed out after ${GIT_TIMEOUT}s: $remote_url
This is a network or auth stall — not a hang. Check VM outbound network, proxy, or SSH connectivity.
Next step: retry with GIT_SSH_COMMAND="ssh -vvv" git ls-remote "$remote_url" (bounded 15s), verify SSH agent forwarding (ssh-add -l) and that VM can reach the git host. Do not retry indefinitely.
EOF
    return 1
  fi
  if [[ $rc -ne 0 ]]; then
    # Classify auth vs network
    if echo "$out" | grep -qiE "Permission denied|authentication failed|could not read Username|publickey|Host key verification failed|permission denied \(publickey\)"; then
      cat >&2 <<EOF
error: Git authentication failed for $remote_url
Details: $out
Next step: ensure your SSH key is loaded (ssh-add -l), agent forwarded (SSH_AUTH_SOCK=$SSH_AUTH_SOCK), and key is authorized on the git host. Run Git as your user (not sudo) so the agent is used. Test: ssh -T git@github.com (or host) and retry git fetch with --dry-run.
EOF
    elif echo "$out" | grep -qiE "Could not resolve host|unable to access|Failed to connect|Connection refused|timed out|Network is unreachable|Temporary failure in name resolution"; then
      cat >&2 <<EOF
error: Git network failure for $remote_url
Details: $out
Next step: check VM DNS/proxy (env http_proxy/https_proxy), outbound firewall, and that VM can reach the git host. Retry: curl -v $remote_url (timeout ${CURL_TIMEOUT}s). Do not invent git URLs.
EOF
    else
      cat >&2 <<EOF
error: Git remote unreachable for $remote_url (exit $rc)
Details: $out
Next step: verify remote URL (git remote -v), network, and auth as above; run with GIT_SSH_COMMAND="ssh -vvv" for details.
EOF
    fi
    return 1
  fi
  echo "Git remote reachable (bounded check passed)."
  return 0
}

# ---- Helpers: disk/writable + /data preference ----
kb_available() {
  local path="$1"
  # df -k avail in 1024 blocks; fallback to 0 if path missing
  df -k "$path" 2>/dev/null | awk 'NR==2{print $4}' || echo 0
}
has_writable_dir() {
  local d="$1"
  [[ -d "$d" ]] && touch "$d/.qbench-write-test" 2>/dev/null && rm -f "$d/.qbench-write-test" 2>/dev/null
}
ensure_writable_or_fail() {
  local path="$1" label="$2"
  if ! has_writable_dir "$path"; then
    if ! mkdir -p "$path" 2>/dev/null; then
      echo "error: $label $path is not writable and cannot be created. Check ownership (chown \$USER) and permissions (chmod 755) or set QBENCH_DATA_DIR/QBENCH_TMP_DIR to a writable location." >&2
      return 1
    fi
    if ! has_writable_dir "$path"; then
      echo "error: $label $path is not writable after creation. Check ownership/permissions." >&2
      return 1
    fi
  fi
  return 0
}
check_disk_space() {
  # Fail fast on full filesystem; never silently continue or delete user data.
  local root_avail_k data_avail_k tmp_avail_k
  root_avail_k="$(kb_available "/")"
  local data_path="${QBENCH_DATA_DIR:-/data}"
  if [[ -d "/data" ]]; then data_avail_k="$(kb_available "/data")"; else data_avail_k="$root_avail_k"; fi
  tmp_avail_k="$(kb_available "${TMPDIR:-/tmp}")"
  local root_need_k=$((1 * 1024 * 1024)) # 1GiB min on /
  local data_need_k=$((5 * 1024 * 1024)) # 5GiB min for datasets/build caches when present
  local tmp_need_k=$((1 * 1024 * 1024))
  local failed=false
  if (( root_avail_k < root_need_k )); then
    echo "error: low disk on / : ${root_avail_k} KiB available, need >= ${root_need_k} KiB (1 GiB). Never deleting user data." >&2
    if [[ -d "/data" ]]; then
      echo "  Prefer /data for checkout, build caches, and temp files: move checkout to /data/q-bench or set QBENCH_DATA_DIR=/data/qbench-data and QBENCH_TMP_DIR=/data/tmp (which has ${data_avail_k} KiB)." >&2
    else
      echo "  Free space on / (docker prune, remove old builds) or attach/mount /data and retry. Not silently continuing." >&2
    fi
    failed=true
  fi
  if [[ -d "$data_path" ]] && (( data_avail_k < data_need_k )); then
    echo "warning: low disk on $data_path : ${data_avail_k} KiB available, recommended >= ${data_need_k} KiB for datasets/builds. Free space or set QBENCH_DATA_DIR to a larger volume." >&2
  fi
  if (( tmp_avail_k < tmp_need_k )); then
    echo "warning: low disk on ${TMPDIR:-/tmp} : ${tmp_avail_k} KiB available, need >= ${tmp_need_k} KiB. Set TMPDIR=/data/tmp or QBENCH_TMP_DIR=/data/tmp if /data is available." >&2
  fi
  if [[ "$failed" == "true" ]]; then
    echo "Refusing to continue on full filesystem — free space as above and re-run (idempotent)." >&2
    return 1
  fi
  # Prefer /data for temp/caches when / is low but /data is healthy
  if [[ -d "/data" ]] && (( root_avail_k < 2 * 1024 * 1024 )) && (( data_avail_k > 4 * 1024 * 1024 )); then
    echo "note: / has low free space (${root_avail_k} KiB) but /data has ${data_avail_k} KiB; preferring /data for build caches/temp (QBENCH_TMP_DIR=/data/tmp, NPM_CONFIG_CACHE, GOCACHE)." >&2
    if [[ -z "${QBENCH_TMP_DIR:-}" ]]; then QBENCH_TMP_DIR="/data/tmp"; fi
  fi
  return 0
}

# ---- Approved runtime installer guard (no invented URLs, no piping arbitrary scripts) ----
# Derive required versions from repo: package.json engines or Next peer, go.mod. Installer source must be
# Nutanix-approved and supplied via env/file (QBENCH_APPROVED_NODE_INSTALLER, QBENCH_APPROVED_GO_INSTALLER,
# or docs/VM_APPROVED_RUNTIMES.md). Installs go into QBENCH_RUNTIME_DIR (default /data/qbench-runtimes) without
# replacing system runtimes or adding unapproved apt/yum repos.
verify_or_install_runtime() {
  local kind="$1" # node|go
  local have_ver="$2" # e.g., 18.20.3 or 1.22.1
  local need_min="$3" # e.g., 18.17.0 or 1.26.4
  local approved_src_var="$4" # env var name holding approved installer path/URL
  local approved_src="${!approved_src_var:-}"
  # Also check file docs/VM_APPROVED_RUNTIMES.md for guidance; if file missing we treat as unknown source.
  local doc="$ROOT/docs/VM_APPROVED_RUNTIMES.md"
  if ! command -v git >/dev/null 2>&1; then :; fi # already checked; keep for shellcheck
  # Simple version compare: sort -V
  local cmp
  cmp="$(printf "%s\n%s\n" "$need_min" "$have_ver" | sort -V | head -n1)"
  if [[ "$cmp" == "$need_min" ]]; then
    # have >= need (since need is smallest), ok
    # Actually need <= have means need is first after sort
    # Check: if need is first, have >= need
    echo "$kind $have_ver meets required >= $need_min"
    return 0
  fi
  # Outdated/missing case — need_ver > have_ver
  if [[ "$have_ver" == "missing" ]]; then
    echo "error: $kind is missing (required >= $need_min, recommended $REPO_NODE_RECOMMENDED for Node, $REPO_GO_MIN for Go)." >&2
  else
    echo "error: $kind $have_ver is outdated (required >= $need_min)." >&2
  fi
  if [[ -z "$approved_src" ]]; then
    cat >&2 <<EOF
Blocker: no Nutanix-approved installer source is configured for $kind ($approved_src_var is unset).
This repo requires $kind >= $need_min (from package.json/go.mod and verified VM guidance). No system runtime will be replaced and no unapproved repository will be added.
Do not invent package URLs or pipe arbitrary scripts.
Safe next step:
  1) Ask Nutanix infra for the approved $kind installer/source for $need_min (internal artifactory, not public internet).
  2) Set $approved_src_var=/path/or/url/to/approved-installer (must be Nutanix-approved, not invented) and re-run with --install, or install manually into $QBENCH_RUNTIME_DIR.
  3) Alternatively, install $kind $need_min manually from your approved Nutanix image package source and ensure "node --version" / "go version" meets the requirement.
See $doc for required versions and how to provide the approved source. If the approved image is unknown, stop and request the exact image name/distro/version/arch — do not guess.
EOF
    return 2
  fi
  # If installer source is set but we are not in --install mode, explain and stop (no privileged changes without clear requirement)
  if [[ "$ALLOW_INSTALL" != "true" ]]; then
    cat >&2 <<EOF
Approved source for $kind is set ($approved_src_var=$approved_src) but --install not given — no privileged changes will be made without explicit request.
Next step: re-run with ./start.vm.sh --install to install $kind $need_min into $QBENCH_RUNTIME_DIR (separate location, not replacing system runtime), or install manually and re-run --dry-run to verify.
Approved source must be Nutanix-approved; not piping arbitrary scripts.
EOF
    return 2
  fi
  # --install path: install into separate configurable location without replacing system runtimes
  echo "Installing $kind $need_min from approved source into $QBENCH_RUNTIME_DIR (never replacing system $kind) ..."
  mkdir -p "$QBENCH_RUNTIME_DIR" 2>/dev/null || { echo "error: cannot create $QBENCH_RUNTIME_DIR (check ownership/permissions or set QBENCH_RUNTIME_DIR to writable location, prefer /data)." >&2; return 1; }
  # The approved source must be a file path or internal URL that is already approved; we do not add apt repos here.
  # If it's a file (tarball/dir), extract/copy; if it's a URL, we would fetch only from approved host with timeout.
  # We intentionally do not invent logic for arbitrary URLs — fail with guidance if source is not a local file.
  if [[ -f "$approved_src" ]]; then
    # Example: approved Node tarball node-v20.11.0-linux-x64.tar.xz or Go tarball go1.22.1.linux-amd64.tar.gz
    local dest="$QBENCH_RUNTIME_DIR/$kind-$need_min"
    mkdir -p "$dest"
    echo "Extracting $approved_src to $dest (as invoking user, not via sudo) ..."
    if [[ "$approved_src" == *.tar.gz || "$approved_src" == *.tgz ]]; then tar -xzf "$approved_src" -C "$dest" --strip-components=1 2>&1 || return 1
    elif [[ "$approved_src" == *.tar.xz ]]; then tar -xJf "$approved_src" -C "$dest" --strip-components=1 2>&1 || return 1
    else cp -a "$approved_src" "$dest/" 2>&1 || return 1
    fi
    export PATH="$dest/bin:$PATH"
    echo "$kind installed to $dest; updated PATH for this run (system $kind untouched). Verify with $kind --version and persist via QBENCH_RUNTIME_DIR in shell profile if desired."
    return 0
  else
    cat >&2 <<EOF
Blocker: approved source $approved_src_var=$approved_src is not a local file and no verified Nutanix artifactory fetch is configured in this repo yet.
Do not pipe arbitrary scripts via curl|bash. Provide a local approved tarball/file path for $kind $need_min and re-run with --install, or install manually.
See $doc — if the approved source is unknown, request it from Nutanix infra with exact version $need_min, do not guess.
EOF
    return 2
  fi
}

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
# Additional known-good marker: /data is expected on approved Nutanix VM image (if missing, warn not fail)
if [[ ! -d "/data" ]]; then
  echo "note: /data not found — approved Nutanix VM image typically provides /data for checkout/build caches/temp when / is low. Create /data or set QBENCH_DATA_DIR/QBENCH_TMP_DIR explicitly; builds will use / fallback with disk-space checks." >&2
fi

# ---- 1a. Git access check (bounded, as invoking user) ----
check_git_access || { echo "Git access check failed — see actionable error above. Not proceeding to builds to avoid wasted work." >&2; exit 1; }

# ---- 1b. Disk/writable checks (prefer /data when / low; never delete user data) ----
# Configure temp/build cache locations before any npm/go work: prefer /data when / is low.
# This must happen before npm ci / go build which write to caches/temp.
if [[ -n "${QBENCH_TMP_DIR:-}" ]]; then
  mkdir -p "$QBENCH_TMP_DIR" 2>/dev/null || true
  if has_writable_dir "$QBENCH_TMP_DIR"; then
    export TMPDIR="$QBENCH_TMP_DIR"
    export TMP="$QBENCH_TMP_DIR"
    export TEMP="$QBENCH_TMP_DIR"
    echo "Using QBENCH_TMP_DIR=$QBENCH_TMP_DIR for temp/build caches (prefer /data when / low)"
  else echo "warning: QBENCH_TMP_DIR=$QBENCH_TMP_DIR not writable; using system temp." >&2
  fi
elif [[ -d "/data" ]] && has_writable_dir "/data"; then
  # Auto-prefer /data/tmp if /data exists and is writable and will be checked for space
  :
fi
check_disk_space || exit 1
# Show writable locations
for p in "/" "${QBENCH_DATA_DIR:-/var/lib/qbench}" "${TMPDIR:-/tmp}"; do
  if [[ -d "$p" ]]; then kb_available "$p" >/dev/null 2>&1 || true; fi
done

# ---- 2. Tool checks (FR-2.2) with approved-installer guard ----
echo "Checking required tools..."
MISSING=()
for cmd in git curl; do
  if ! command -v "$cmd" >/dev/null 2>&1; then MISSING+=("$cmd"); fi
done
if ((${#MISSING[@]})); then
  echo "error: missing required tools: ${MISSING[*]}" >&2
  echo "Install from approved package sources for the supported Nutanix image only. On unsupported OS/version, do not guess a package manager — follow docs/VM_APPROVED_RUNTIMES.md." >&2
  exit 1
fi
# port-inspection utility: ss (preferred), netstat, lsof, fuser
if ! command -v ss >/dev/null 2>&1 && ! command -v netstat >/dev/null 2>&1 && ! command -v lsof >/dev/null 2>&1 && ! command -v fuser >/dev/null 2>&1; then
  echo "error: missing port tool: need ss|netstat|lsof|fuser (any one for port checks)" >&2
  echo "Install from approved source for Nutanix image (iproute2 or lsof via approved repo). Not guessing." >&2
  exit 1
fi

# Node / npm / Go version checks with approved-installer fallback (no system replace, no unapproved repos)
NODE_VER="missing"
if command -v node >/dev/null 2>&1; then NODE_VER="$(node -v | sed 's/^v//' || echo "missing")"; fi
NPM_VER="missing"
if command -v npm >/dev/null 2>&1; then NPM_VER="$(npm -v 2>/dev/null || echo "missing")"; fi
GO_VER_STR="missing"
if command -v go >/dev/null 2>&1; then GO_VER_STR="$(go version | grep -oE 'go1\.[0-9]+\.[0-9]+' | sed 's/go//' | head -n1 || echo "missing")"; fi
echo "Versions: node ${NODE_VER} npm ${NPM_VER} go ${GO_VER_STR} required: node >=${REPO_NODE_MIN} (rec ${REPO_NODE_RECOMMENDED}), go >=${REPO_GO_MIN}"

# Node check
NODE_RC=0
if [[ "$NODE_VER" == "missing" ]]; then
  verify_or_install_runtime "node" "missing" "$REPO_NODE_RECOMMENDED" "QBENCH_APPROVED_NODE_INSTALLER" || NODE_RC=$?
  if [[ $NODE_RC -ne 0 ]]; then exit $NODE_RC; fi
  NODE_VER="$(node -v | sed 's/^v//' || echo "missing")"
elif [[ "$(printf "%s\n%s\n" "$REPO_NODE_MIN" "$NODE_VER" | sort -V | head -n1)" != "$REPO_NODE_MIN" ]]; then
  # NODE_VER < REPO_NODE_MIN
  verify_or_install_runtime "node" "$NODE_VER" "$REPO_NODE_RECOMMENDED" "QBENCH_APPROVED_NODE_INSTALLER" || NODE_RC=$?
  if [[ $NODE_RC -ne 0 ]]; then exit $NODE_RC; fi
fi
# npm check (if node ok but npm missing/outdated)
if ! command -v npm >/dev/null 2>&1; then
  echo "error: npm missing (node ${NODE_VER} present but npm not). Install approved Node bundle that includes npm $REPO_NPM_MIN+ (see docs/VM_APPROVED_RUNTIMES.md, QBENCH_APPROVED_NODE_INSTALLER)." >&2
  exit 1
fi

# Go check
GO_RC=0
if [[ "$GO_VER_STR" == "missing" ]]; then
  verify_or_install_runtime "go" "missing" "$REPO_GO_MIN" "QBENCH_APPROVED_GO_INSTALLER" || GO_RC=$?
  if [[ $GO_RC -ne 0 ]]; then exit $GO_RC; fi
  GO_VER_STR="$(go version | grep -oE 'go1\.[0-9]+\.[0-9]+' | sed 's/go//' | head -n1 || echo "missing")"
elif [[ "$(printf "%s\n%s\n" "$REPO_GO_MIN" "$GO_VER_STR" | sort -V | head -n1)" != "$REPO_GO_MIN" ]]; then
  verify_or_install_runtime "go" "$GO_VER_STR" "$REPO_GO_MIN" "QBENCH_APPROVED_GO_INSTALLER" || GO_RC=$?
  if [[ $GO_RC -ne 0 ]]; then exit $GO_RC; fi
fi

# Docker check (do not auto-install; privileged, requires admin)
if ! command -v docker >/dev/null 2>&1; then
  echo "error: docker not found (required for Qdrant per-run containers). Install from approved Nutanix image source only (not guessing apt/yum)." >&2
  echo "  Ask Nutanix infra for approved Docker/runtime for this image; after install verify with: docker info" >&2
  exit 1
fi
command -v openssl >/dev/null 2>&1 || echo "warning: openssl not found; self-signed TLS cert generation will be skipped (provide QBENCH_TLS_CERT/KEY for https)." >&2

if [[ "$DRY_RUN" == "true" ]]; then
  echo "Dry-run: preflight passed (OS $OS_ID $OS_VERSION, tools ok, disk ok, Git ok). No build/start performed."
  exit 0
fi

# ---- 3. Persistent dirs outside repo (FR-2.5, FR-6) with /data preference ----
# Prefer /var/lib/qbench if writable, else $HOME/qbench-data, else ./data; but also honor /data/qbench-data when / is low
DEFAULT_DATA_DIR="/var/lib/qbench"
# If caller is under / but / is low and /data is healthy, prefer /data/qbench-data even before fallback
if [[ -z "${QBENCH_DATA_DIR:-}" && -d "/data" ]] && has_writable_dir "/data" && (( $(kb_available "/") < 2*1024*1024 )) && (( $(kb_available "/data") > 4*1024*1024 )); then
  echo "note: / low but /data has space — using /data/qbench-data for persistent data (never deleting user data)." >&2
  QBENCH_DATA_DIR="/data/qbench-data"
fi
if [[ -n "${QBENCH_DATA_DIR:-}" ]]; then
  DATA_DIR="$QBENCH_DATA_DIR"
elif mkdir -p "$DEFAULT_DATA_DIR" 2>/dev/null && has_writable_dir "$DEFAULT_DATA_DIR"; then
  DATA_DIR="$DEFAULT_DATA_DIR"
elif [[ -n "${HOME:-}" ]]; then
  DATA_DIR="$HOME/qbench-data"
  echo "note: $DEFAULT_DATA_DIR not writable; using $DATA_DIR for persistent data. Set QBENCH_DATA_DIR to override." >&2
else
  DATA_DIR="$ROOT/data"
  echo "warning: falling back to $DATA_DIR inside repo clone; datasets/reports will be lost on re-clone. Set QBENCH_DATA_DIR to a persistent path (prefer /data/qbench-data)." >&2
fi
LOG_DIR="${QBENCH_LOG_DIR:-$DATA_DIR/logs}"
# Never delete user data — only create dirs, never rm -rf DATA_DIR
mkdir -p "$DATA_DIR" "$LOG_DIR" "$DATA_DIR/datasets" "$DATA_DIR/runs"
# Ensure writable before building (fail with actionable, not silent)
ensure_writable_or_fail "$DATA_DIR" "data dir" || exit 1
ensure_writable_or_fail "$LOG_DIR" "log dir" || exit 1
ensure_writable_or_fail "$DATA_DIR/datasets" "datasets dir" || exit 1
ensure_writable_or_fail "$DATA_DIR/runs" "runs dir" || exit 1
chmod 750 "$DATA_DIR" 2>/dev/null || true
chmod 750 "$LOG_DIR" 2>/dev/null || true
echo "Data dir: $DATA_DIR (persistent, outside repo clone, never deleted on startup)"
echo "Log dir:  $LOG_DIR"
# Build caches/temp: prefer /data when / low
if [[ -d "/data" ]] && has_writable_dir "/data"; then
  if [[ -z "${QBENCH_TMP_DIR:-}" && -z "${TMPDIR:-}" ]]; then
    # Only auto-set if not already set and /data is preferred
    :
  fi
  # Ensure /data/tmp exists for npm/go caches
  mkdir -p "/data/tmp" 2>/dev/null || true
  if has_writable_dir "/data/tmp"; then
    export TMPDIR="${TMPDIR:-/data/tmp}"
    export NPM_CONFIG_CACHE="${NPM_CONFIG_CACHE:-/data/.npm-cache}"
    export GOCACHE="${GOCACHE:-/data/.gocache}"
    export GOMODCACHE="${GOMODCACHE:-/data/.gomodcache}"
    echo "Build caches: TMPDIR=$TMPDIR NPM_CONFIG_CACHE=$NPM_CONFIG_CACHE GOCACHE=$GOCACHE (prefer /data when / low)"
  fi
fi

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
  if ! run_with_timeout 120 docker pull "$QDRANT_IMAGE" 2>&1; then
    echo "warning: could not pull $QDRANT_IMAGE; runs will fail until image is available. Check registry access and disk space (df -h $DATA_DIR)." >&2
  fi
fi
# Disk space check (informational after pull, but already enforced early; re-show)
df -h "$DATA_DIR" 2>/dev/null | tail -n1 || true
df -h "${TMPDIR:-/tmp}" 2>/dev/null | tail -n1 || true

# ---- 5. Build UI and backend reproducibly (FR-2.4) ----
echo "Installing UI dependencies (npm ci from lockfile)..."
if [[ -f "$ROOT/package-lock.json" ]]; then
  # Run as invoking user to preserve npm cache ownership; never via sudo
  if ((${#GIT_AS_USER_CMD[@]})); then "${GIT_AS_USER_CMD[@]}" env NPM_CONFIG_CACHE="${NPM_CONFIG_CACHE:-}" npm ci --prefix "$ROOT"
  else (cd "$ROOT" && npm ci); fi
else
  echo "warning: no package-lock.json; running npm install (prefer npm ci with lockfile for reproducible builds)." >&2
  if ((${#GIT_AS_USER_CMD[@]})); then "${GIT_AS_USER_CMD[@]}" env NPM_CONFIG_CACHE="${NPM_CONFIG_CACHE:-}" npm install --prefix "$ROOT"
  else (cd "$ROOT" && npm install); fi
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
  # Never delete user data; logs are appended, not truncated on re-run
  nohup "$@" >>"$log" 2>&1 &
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

# NAI gateway reachability report (FR-4) — diagnostics only, never disables verification
if [[ "${QBENCH_LLM_ENABLED:-false}" == "true" ]]; then
  echo "Chat assistant: live NAI enabled (gateway ${QBENCH_LLM_API_BASE:-default} model ${QBENCH_LLM_MODEL:-default}) — each user must still submit their own NuToken via UI/session."
  if run_with_timeout 5 curl -fs "${QBENCH_LLM_API_BASE:-https://tokens.corp.nutanix.com/enterpriseai/gateway/v1}/models" >/dev/null 2>&1; then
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
  if run_with_timeout 5 curl -fs "$BACKEND_URL/healthz" >/dev/null 2>&1; then BACKEND_HEALTH=true; fi
  if run_with_timeout 5 curl -fs "$UI_URL" >/dev/null 2>&1; then UI_HEALTH=true; fi
  if [[ "$BACKEND_HEALTH" == "true" && "$UI_HEALTH" == "true" ]]; then HEALTH_OK=true; break; fi
  sleep 1
done
if [[ "$HEALTH_OK" != "true" ]]; then
  echo "warning: backend/UI did not become healthy within 90s. Check $BACKEND_LOG $UI_LOG and docker status; proxy may still be starting." >&2
fi
# Public origin check via proxy (must succeed before printing URL) — diagnostics only, never configures firewall/NAT
PUBLIC_OK=false
CURL_TLS_FLAG=""
if [[ "$TLS_MODE" == "https" ]]; then
  if run_with_timeout 5 curl -fs "$PUBLIC_ORIGIN/healthz" >/dev/null 2>&1; then PUBLIC_OK=true
  elif run_with_timeout 5 curl -kfs "$PUBLIC_ORIGIN/healthz" >/dev/null 2>&1; then PUBLIC_OK=true; CURL_TLS_FLAG="-k (self-signed)"; echo "note: public origin $PUBLIC_ORIGIN/healthz requires -k (self-signed); replace with trusted cert for org use." >&2
  fi
  if [[ "$PUBLIC_OK" == "true" ]] && ! run_with_timeout 5 curl -kfs "$PUBLIC_ORIGIN/api/v1/schema" >/dev/null 2>&1; then echo "warning: proxy /api/v1 not yet serving via $PUBLIC_ORIGIN (check $PROXY_LOG)" >&2; PUBLIC_OK=false; fi
else
  if run_with_timeout 5 curl -fs "$PUBLIC_ORIGIN/healthz" >/dev/null 2>&1; then PUBLIC_OK=true; fi
fi
# Firewall/NAT diagnostics (instructions only, never auto-configure)
if [[ "$PUBLIC_OK" != "true" ]]; then
  echo "Diagnostics: check VM firewall allows inbound TCP $PUBLIC_PORT from your network/VPN (admin must configure firewall/Security Policy; this script never changes firewall/NAT/Prism)." >&2
  if command -v ss >/dev/null 2>&1; then ss -ltn "sport = :$PUBLIC_PORT" 2>&1 | head -n 5 >&2 || true
  elif command -v netstat >/dev/null 2>&1; then netstat -ltn 2>/dev/null | grep ":$PUBLIC_PORT" | head -n 5 >&2 || true
  fi
  echo "If VM is behind NAT, admin must configure port forwarding externally; SSH tunnel alternative: ssh -L $PUBLIC_PORT:localhost:$PUBLIC_PORT \$USER@<VM> then open https://localhost:$PUBLIC_PORT" >&2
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
echo "Data:   $DATA_DIR/{datasets,runs} (persistent, survives restarts/upgrades, never deleted on startup)"
echo "Stop:   $( [[ "$USE_SYSTEMD" == "true" ]] && echo "sudo systemctl stop qbench-proxy qbench-ui qbench-backend  or ./stop.vm.sh" || echo "./stop.vm.sh" )"
echo "Concurrency: QBENCH_MAX_CONCURRENT_RUNS=${QBENCH_MAX_CONCURRENT_RUNS:-1} (queued beyond limit)"
echo "Access control: $( [[ -n "${QBENCH_SSO_ENABLED:-}" ]] && echo "corporate SSO" || echo "restricted network/VPN allowlist — do not advertise org-wide until SSO configured (PRD §7)" )"
if [[ -n "$CURL_TLS_FLAG" ]]; then echo "TLS: self-signed cert in use ($QBENCH_TLS_CERT) — browsers will warn until trusted cert is provisioned."; fi
echo ""
echo "Verify from a second machine (not localhost on VM): curl $CURL_TLS_FLAG $PUBLIC_ORIGIN/healthz && curl $CURL_TLS_FLAG $PUBLIC_ORIGIN/api/v1/schema | head"
