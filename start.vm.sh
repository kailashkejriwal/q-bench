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

# ---- Preflight: backend schema must exist (service reads config/schema.json from backend/ WorkingDirectory) ----
if [[ ! -f "$ROOT/backend/config/schema.json" ]]; then
  cat >&2 <<EOF
error: backend schema not found at $ROOT/backend/config/schema.json (expected relative config/schema.json from backend/ WorkingDirectory)
This file is required for the backend to start (it reads config.SchemaPath default config/schema.json relative to backend/).
Fix: ensure checkout is complete (git status) and backend/config/schema.json exists from git; do not move the backend binary. WorkingDirectory for the backend service is $ROOT/backend so config/schema.json resolves there.
EOF
  exit 1
fi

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

# ---- Helpers: Linuxbrew (reuse /data/linuxbrew, never invent URL, never sudo) ----
detect_brew() {
  # Reuse existing prefixes: QBENCH_BREW_PREFIX, /data/linuxbrew, /home/linuxbrew/.linuxbrew, $HOMEBREW_PREFIX
  local candidates=()
  if [[ -n "${HOMEBREW_PREFIX:-}" && -x "$HOMEBREW_PREFIX/bin/brew" ]]; then echo "$HOMEBREW_PREFIX/bin/brew"; return 0; fi
  if [[ -n "${QBENCH_BREW_PREFIX:-}" && -x "$QBENCH_BREW_PREFIX/bin/brew" ]]; then echo "$QBENCH_BREW_PREFIX/bin/brew"; return 0; fi
  for p in "/data/linuxbrew" "/home/linuxbrew/.linuxbrew" "/opt/homebrew" "/usr/local/Homebrew"; do
    if [[ -x "$p/bin/brew" ]]; then echo "$p/bin/brew"; return 0; fi
  done
  if command -v brew >/dev/null 2>&1; then command -v brew; return 0; fi
  return 1
}
bootstrap_brew_if_needed() {
  local brew_bin
  if brew_bin="$(detect_brew)"; then
    echo "Linuxbrew: found $brew_bin (reusing existing prefix, not reinstalling)"
    # Prefer /data for cache if /data exists
    if [[ -d "/data" ]]; then
      export HOMEBREW_CACHE="${HOMEBREW_CACHE:-/data/.brew-cache}"
      mkdir -p "$HOMEBREW_CACHE" 2>/dev/null || true
    fi
    eval "$("$brew_bin" shellenv)" 2>/dev/null || true
    return 0
  fi
  local approved="${QBENCH_APPROVED_BREW_INSTALLER:-}"
  if [[ -z "$approved" ]]; then
    cat >&2 <<EOF
Blocker: Linuxbrew not found and no Nutanix-approved installer source is configured (QBENCH_APPROVED_BREW_INSTALLER is unset).
Required versions: Node >=$REPO_NODE_MIN (rec $REPO_NODE_RECOMMENDED), Go >=$REPO_GO_MIN from $ROOT/backend/go.mod and docs/VM_APPROVED_RUNTIMES.md.
Do not invent an installer URL or pipe arbitrary download into shell.
Safe next step:
  1) Ask Nutanix infra for the approved Linuxbrew bootstrap tarball/script for $OS_ID $OS_VERSION $ARCH (internal source, not public brew.sh).
  2) Set QBENCH_APPROVED_BREW_INSTALLER=/path/to/approved-brew-installer and re-run with --install (installs to QBENCH_BREW_PREFIX=/data/linuxbrew, never via sudo).
  3) Or install Linuxbrew manually from approved internal source and ensure "brew --version" works, then re-run --dry-run.
See docs/VM_APPROVED_RUNTIMES.md. If approved source unknown, report blocker, do not guess.
EOF
    return 2
  fi
  if [[ "$ALLOW_INSTALL" != "true" ]]; then
    cat >&2 <<EOF
Approved Linuxbrew source is set (QBENCH_APPROVED_BREW_INSTALLER=$approved) but --install not given — no privileged changes without explicit request.
Next step: re-run with ./start.vm.sh --install to bootstrap Linuxbrew to QBENCH_BREW_PREFIX=/data/linuxbrew (as invoking user, never sudo).
EOF
    return 2
  fi
  # Check disk before bootstrap
  check_disk_space || return 1
  local prefix="${QBENCH_BREW_PREFIX:-/data/linuxbrew}"
  if [[ ! -w "$(dirname "$prefix")" && ! -d "$prefix" ]]; then
    # Prefer /data but fallback if not writable
    if has_writable_dir "/data"; then prefix="/data/linuxbrew"
    elif has_writable_dir "$HOME"; then prefix="$HOME/.linuxbrew"
    else echo "error: cannot create brew prefix $prefix (parent not writable). Set QBENCH_BREW_PREFIX to writable path (prefer /data)." >&2; return 1; fi
  fi
  echo "Bootstrapping Linuxbrew from approved source $approved to $prefix (as invoking user, never sudo, prefer /data) ..."
  if [[ -f "$approved" ]]; then
    mkdir -p "$prefix" 2>/dev/null || { echo "error: cannot create $prefix" >&2; return 1; }
    # Approved source is expected to be a tarball of the brew prefix or an installer script that accepts --prefix
    if [[ "$approved" == *.tar.gz || "$approved" == *.tar.xz || "$approved" == *.tgz ]]; then
      tar -xzf "$approved" -C "$prefix" --strip-components=1 2>&1 || tar -xJf "$approved" -C "$prefix" --strip-components=1 2>&1 || return 1
    else
      # Installer script: run with --prefix, never piped via curl|sh, as invoking user
      bash "$approved" --prefix="$prefix" 2>&1 || return 1
    fi
    export HOMEBREW_PREFIX="$prefix"
    export PATH="$prefix/bin:$PATH"
    export HOMEBREW_CACHE="${HOMEBREW_CACHE:-/data/.brew-cache}"
    mkdir -p "$HOMEBREW_CACHE" 2>/dev/null || true
    eval "$("$prefix/bin/brew" shellenv)" 2>/dev/null || true
    echo "Linuxbrew bootstrapped to $prefix from $approved (source: Nutanix-approved internal). Verify with brew --version."
    return 0
  else
    cat >&2 <<EOF
Blocker: approved Linuxbrew source QBENCH_APPROVED_BREW_INSTALLER=$approved is not a local file and no verified artifactory fetch is configured.
Do not pipe arbitrary download. Provide a local approved tarball/script path and re-run with --install.
EOF
    return 2
  fi
}
brew_install_formula_if_needed() {
  local formula="$1" tap="${2:-}"
  local brew_bin
  brew_bin="$(detect_brew)" || return 0
  if "$brew_bin" list "$formula" >/dev/null 2>&1; then echo "brew $formula already installed"; return 0; fi
  # Derive version check: for node@20, go
  echo "brew install $formula from approved tap ${tap:-default} (as invoking user, never sudo) ..."
  check_disk_space || return 1
  if [[ -n "$tap" ]]; then
    if ! "$brew_bin" tap | grep -q "$tap"; then
      local approved_tap="${QBENCH_APPROVED_BREW_TAP:-}"
      if [[ -z "$approved_tap" && "$tap" != "homebrew/core" ]]; then
        echo "warning: tap $tap not approved and QBENCH_APPROVED_BREW_TAP unset — using approved internal artifact tarball instead; not adding unapproved tap." >&2
        return 1
      fi
      "$brew_bin" tap "$tap" 2>&1 || return 1
    fi
  fi
  run_with_timeout 300 "$brew_bin" install "$formula" 2>&1 || return 1
  echo "brew $formula installed (source: approved Linuxbrew)."
  return 0
}

# ---- Helpers: host DNF (Rocky/RHEL approved repo only, minimum privilege) ----
ensure_host_pkg_if_missing() {
  local pkg="$1" bin="$2"
  if command -v "$bin" >/dev/null 2>&1; then return 0; fi
  # Only on Rocky/RHEL with dnf, and only with explicitly approved repo
  if [[ "$OS_ID" != "rocky" && "$OS_ID" != "rhel" && "$OS_ID" != "almalinux" ]]; then
    echo "error: host package $pkg missing (provides $bin) but OS $OS_ID is not Rocky/RHEL — no approved dnf path for this image. Install $pkg from approved source for $OS_ID manually (see docs/VM_APPROVED_RUNTIMES.md)." >&2
    return 1
  fi
  local repo="${QBENCH_APPROVED_DNF_REPO:-}"
  if [[ -z "$repo" ]]; then
    cat >&2 <<EOF
Blocker: host package $pkg missing and no approved Rocky/RHEL DNF repo is configured (QBENCH_APPROVED_DNF_REPO is unset).
This repo requires $bin for $pkg on $OS_ID $OS_VERSION.
Do not add unapproved public repositories.
Safe next step:
  1) Ask Nutanix infra for the approved DNF repo name containing $pkg for $OS_ID $OS_VERSION (internal mirror, not public).
  2) Set QBENCH_APPROVED_DNF_REPO=<approved-repo> and re-run with --install (will run: sudo dnf install --enablerepo=<approved-repo> $pkg with minimum privilege), or install manually: sudo dnf install --enablerepo=<approved-repo> $pkg and re-run --dry-run.
See docs/VM_APPROVED_RUNTIMES.md.
EOF
    return 2
  fi
  if [[ "$ALLOW_INSTALL" != "true" ]]; then
    cat >&2 <<EOF
Approved DNF repo for host package $pkg is set (QBENCH_APPROVED_DNF_REPO=$repo) but --install not given — no host changes without explicit request.
Next step: re-run with ./start.vm.sh --install to run: sudo dnf install --enablerepo=$repo $pkg (minimum privilege), or install manually.
EOF
    return 2
  fi
  if ! command -v sudo >/dev/null 2>&1; then
    echo "error: sudo not available to install host package $pkg via dnf; install manually: dnf install --enablerepo=$repo $pkg (as privileged user)." >&2
    return 1
  fi
  echo "Installing host package $pkg via approved DNF repo $repo (minimum privilege: sudo dnf --enablerepo=$repo) ..."
  check_disk_space || return 1
  sudo dnf install -y --enablerepo="$repo" "$pkg" 2>&1 || return 1
  echo "Host package $pkg installed from $repo."
  return 0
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
# ---- 1. OS compatibility: report distro/arch, never hard-fail on unlisted images ----
# Rocky 8.10 x86_64 and similar are treated as untested warnings, not blockers. The script continues
# when actual requirements pass (arch/libc, tools, Node/Go versions, Docker, disk/temp). Fail only
# for demonstrated incompatibility or missing mandatory prerequisite.
ARCH="$(uname -m)"
echo "Detected: $OS_ID $OS_VERSION arch $ARCH — will validate actual capabilities (not allowlist)"
# Deprecation: QBENCH_APPROVED_IMAGE_ID / QBENCH_APPROVED_OS_ALLOWLIST are no longer mandatory.
# If set, they are treated as advisory for reporting only; unlisted images proceed with warning.
if [[ -n "${QBENCH_APPROVED_IMAGE_ID:-}" ]]; then
  echo "note: QBENCH_APPROVED_IMAGE_ID=$QBENCH_APPROVED_IMAGE_ID is set (legacy advisory only; no longer blocks)." >&2
fi
if [[ -n "${QBENCH_APPROVED_OS_ALLOWLIST:-}" ]]; then
  echo "note: QBENCH_APPROVED_OS_ALLOWLIST=$QBENCH_APPROVED_OS_ALLOWLIST is set (legacy advisory only; not enforced)." >&2
fi
# Capability checks — fail only for demonstrated incompatibility:
# 1) arch must be x86_64 or aarch64 (Node/Go binaries for Q-Bench are built for these)
SUPPORTED_ARCHES="x86_64 aarch64"
if ! echo " $SUPPORTED_ARCHES " | grep -q " $ARCH "; then
  cat >&2 <<EOF
error: incompatible architecture: $ARCH — supported: $SUPPORTED_ARCHES (Node/Go/Qdrant binaries for Q-Bench are not available for $ARCH).
Remediation: provision an x86_64 VM (recommended) or provide $ARCH-compatible Node/Go binaries via QBENCH_APPROVED_* tarballs and re-run. Never reinstall Linux via this script.
EOF
  exit 1
fi
# 2) libc (glibc) version check — Node 18.17+/Go 1.26.4 require glibc >=2.28 (Rocky 8.10 has 2.28)
LIBC_VER="unknown"
if command -v ldd >/dev/null 2>&1; then LIBC_VER="$(ldd --version 2>&1 | head -n1 | grep -oE '[0-9]+\.[0-9]+' | head -n1 || echo "unknown")"; fi
if [[ "$LIBC_VER" != "unknown" ]]; then
  if [[ "$(printf "%s\n%s\n" "$LIBC_VER" "2.28" | sort -V | head -n1)" == "$LIBC_VER" && "$LIBC_VER" != "2.28" ]]; then
    cat >&2 <<EOF
error: incompatible libc: glibc $LIBC_VER detected (via ldd), but Node >=$REPO_NODE_MIN / Go >=$REPO_GO_MIN require glibc >=2.28 (Rocky 8.10 provides 2.28, Rocky 9.4 provides 2.34).
Remediation: upgrade to a VM with glibc >=2.28 (Rocky 8.10+, RHEL 8.6+) or provide compatible statically-linked binaries via approved tarballs. Never reinstall Linux via this script.
EOF
    exit 1
  fi
  echo "Capability: glibc $LIBC_VER ok (>=2.28)"
else
  echo "note: ldd not found — skipping glibc version check; actual Node/Go execution will be validated." >&2
fi
# 3) untested image warning (includes Rocky 8.10 x86_64) — informational only
KNOWN_TESTED="rocky:9.4 rhel:9.4 rocky:9 rhel:9"
if ! echo " $KNOWN_TESTED " | grep -q " $OS_ID:$OS_VERSION " && ! echo " $KNOWN_TESTED " | grep -q " $OS_ID:${OS_VERSION%%.*} "; then
  echo "warning: $OS_ID $OS_VERSION arch $ARCH is not in the tested list ($KNOWN_TESTED) — treating as untested, proceeding because runtime capabilities (arch/libc, tools, Node/Go, Docker, disk) will be validated. See docs/VM_APPROVED_RUNTIMES.md for tested images." >&2
  # Example: rocky 8.10 x86_64 will hit this warning but continue when its glibc/tools pass.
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

# ---- 2. Host prerequisites (Rocky/RHEL approved repo only, minimum privilege) ----
echo "Checking host prerequisites (approved Rocky/RHEL dnf only, never via guess)..."
for pair in "git:git" "curl:curl" "tar:tar" "xz:xz"; do
  pkg="${pair%%:*}" bin="${pair##*:}"
  ensure_host_pkg_if_missing "$pkg" "$bin" || exit $?
done
# port-inspection utility: try each, install only via approved repo if missing
if ! command -v ss >/dev/null 2>&1 && ! command -v netstat >/dev/null 2>&1 && ! command -v lsof >/dev/null 2>&1 && ! command -v fuser >/dev/null 2>&1; then
  # Prefer iproute (ss) on Rocky
  ensure_host_pkg_if_missing "iproute" "ss" || ensure_host_pkg_if_missing "lsof" "lsof" || {
    echo "error: port tool missing (ss|netstat|lsof|fuser) and no approved dnf repo configured." >&2
    echo "Manual recovery: sudo dnf install --enablerepo=\$QBENCH_APPROVED_DNF_REPO iproute or lsof, or set QBENCH_APPROVED_DNF_REPO and re-run with --install." >&2
    exit 1
  }
fi

# ---- 2a. Linuxbrew: detect/reuse prefix, bootstrap only from approved source ----
echo "Checking Linuxbrew (prefer /data/linuxbrew, preserve system runtimes, never sudo)..."
# Prefer /data for brew prefix/cache if not already configured
if [[ -z "${HOMEBREW_PREFIX:-}" && -z "${QBENCH_BREW_PREFIX:-}" && -d "/data" ]] && has_writable_dir "/data"; then
  export QBENCH_BREW_PREFIX="${QBENCH_BREW_PREFIX:-/data/linuxbrew}"
  export HOMEBREW_CACHE="${HOMEBREW_CACHE:-/data/.brew-cache}"
  mkdir -p "$HOMEBREW_CACHE" 2>/dev/null || true
  echo "Preferring Linuxbrew prefix $QBENCH_BREW_PREFIX and cache $HOMEBREW_CACHE on /data"
fi
bootstrap_brew_if_needed || exit $?
# Ensure brew caches also prefer /data
if [[ -d "/data" && -n "${HOMEBREW_PREFIX:-}" ]]; then
  export HOMEBREW_CACHE="${HOMEBREW_CACHE:-/data/.brew-cache}"
  export HOMEBREW_TEMP="${HOMEBREW_TEMP:-/data/tmp}"
  mkdir -p "$HOMEBREW_CACHE" "$HOMEBREW_TEMP" 2>/dev/null || true
fi

# ---- 2b. Node / npm / Go version checks — derive from repo, use brew or approved artifact, no bare npm install ----
echo "Checking Node/Go against repo lockfiles (preserve system runtimes, no sudo)..."
LOCK_NODE_VER="$(grep -E '"node":' "$ROOT/package.json" 2>/dev/null | head || true)"
REPO_NPM_LOCK_VER="$(grep -E '"lockfileVersion"' "$ROOT/package-lock.json" 2>/dev/null | head || true)"
echo "Repo lockfiles: node deps next@$REPO_NODE_MIN (rec $REPO_NODE_RECOMMENDED), go $REPO_GO_MIN, lockfile $REPO_NPM_LOCK_VER"
NODE_VER="missing"
if command -v node >/dev/null 2>&1; then NODE_VER="$(node -v | sed 's/^v//' || echo "missing")"; fi
NPM_VER="missing"
if command -v npm >/dev/null 2>&1; then NPM_VER="$(npm -v 2>/dev/null || echo "missing")"; fi
GO_VER_STR="missing"
if command -v go >/dev/null 2>&1; then GO_VER_STR="$(go version | grep -oE 'go1\.[0-9]+\.[0-9]+' | sed 's/go//' | head -n1 || echo "missing")"; fi
echo "Versions: node ${NODE_VER} npm ${NPM_VER} go ${GO_VER_STR} required: node >=${REPO_NODE_MIN} (rec ${REPO_NODE_RECOMMENDED}), go >=${REPO_GO_MIN}"

install_node_via_brew_or_artifact() {
  local have="$1" need="$2"
  # Try Linuxbrew formulae first (approved taps only, never sudo)
  if command -v brew >/dev/null 2>&1; then
    if brew list node@20 >/dev/null 2>&1; then echo "brew node@20 already installed"; return 0; fi
    if brew_install_formula_if_needed "node@20" "homebrew/core"; then
      export PATH="$(brew --prefix node@20)/bin:$PATH"
      return 0
    fi
  fi
  verify_or_install_runtime "node" "$have" "$need" "QBENCH_APPROVED_NODE_INSTALLER"
}
install_go_via_brew_or_artifact() {
  local have="$1" need="$2"
  if command -v brew >/dev/null 2>&1; then
    if brew list go >/dev/null 2>&1; then
      local bv; bv="$(go version 2>/dev/null | grep -oE 'go1\.[0-9]+\.[0-9]+' | sed 's/go//' | head -n1 || echo "missing")"
      if [[ "$(printf "%s\n%s\n" "$need" "$bv" | sort -V | head -n1)" == "$need" ]]; then echo "brew go $bv meets $need"; return 0; fi
    fi
    if brew_install_formula_if_needed "go" "homebrew/core"; then
      export PATH="$(brew --prefix go)/bin:$PATH"
      return 0
    fi
  fi
  verify_or_install_runtime "go" "$have" "$need" "QBENCH_APPROVED_GO_INSTALLER"
}

NODE_RC=0
if [[ "$NODE_VER" == "missing" ]]; then
  check_disk_space || exit 1
  install_node_via_brew_or_artifact "missing" "$REPO_NODE_RECOMMENDED" || NODE_RC=$?
  if [[ $NODE_RC -ne 0 ]]; then exit $NODE_RC; fi
  NODE_VER="$(node -v | sed 's/^v//' || echo "missing")"
elif [[ "$(printf "%s\n%s\n" "$REPO_NODE_MIN" "$NODE_VER" | sort -V | head -n1)" != "$REPO_NODE_MIN" ]]; then
  check_disk_space || exit 1
  install_node_via_brew_or_artifact "$NODE_VER" "$REPO_NODE_RECOMMENDED" || NODE_RC=$?
  if [[ $NODE_RC -ne 0 ]]; then exit $NODE_RC; fi
fi
if ! command -v npm >/dev/null 2>&1; then
  echo "error: npm missing (node ${NODE_VER} present but npm not). Install approved Node bundle that includes npm $REPO_NPM_MIN+ (see docs/VM_APPROVED_RUNTIMES.md, QBENCH_APPROVED_NODE_INSTALLER, or brew node@20)." >&2
  exit 1
fi

GO_RC=0
if [[ "$GO_VER_STR" == "missing" ]]; then
  check_disk_space || exit 1
  install_go_via_brew_or_artifact "missing" "$REPO_GO_MIN" || GO_RC=$?
  if [[ $GO_RC -ne 0 ]]; then exit $GO_RC; fi
  GO_VER_STR="$(go version | grep -oE 'go1\.[0-9]+\.[0-9]+' | sed 's/go//' | head -n1 || echo "missing")"
elif [[ "$(printf "%s\n%s\n" "$REPO_GO_MIN" "$GO_VER_STR" | sort -V | head -n1)" != "$REPO_GO_MIN" ]]; then
  check_disk_space || exit 1
  install_go_via_brew_or_artifact "$GO_VER_STR" "$REPO_GO_MIN" || GO_RC=$?
  if [[ $GO_RC -ne 0 ]]; then exit $GO_RC; fi
fi

# Docker daemon access (never grant public UI Docker access; check before builds)
if ! command -v docker >/dev/null 2>&1; then
  echo "error: docker not found (required for Qdrant per-run containers, pinned $QDRANT_IMAGE). Install from approved Nutanix image source only (not guessing apt/yum)." >&2
  echo "  Manual recovery: ask Nutanix infra for approved Docker for $OS_ID $OS_VERSION; verify with: docker info" >&2
  exit 1
fi
if ! run_with_timeout 10 docker info >/dev/null 2>&1; then
  echo "error: docker daemon not accessible (docker info failed). Start docker: sudo systemctl start docker (as privileged user) and ensure your user is in docker group; do not expose docker TCP." >&2
  exit 1
fi
command -v openssl >/dev/null 2>&1 || echo "warning: openssl not found; self-signed TLS cert generation will be skipped (provide QBENCH_TLS_CERT/KEY for https)." >&2

if [[ "$DRY_RUN" == "true" ]]; then
  echo "Dry-run: preflight passed (OS $OS_ID $OS_VERSION, tools ok, disk ok, Git ok, brew ok). No build/start performed."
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
# Never delete user data — only create dirs, never rm -rf DATA_DIR
# Foreground mode: do not create log files, log directories, or PID files. Only persistent data dirs are created.
mkdir -p "$DATA_DIR" "$DATA_DIR/datasets" "$DATA_DIR/runs"
# Ensure writable before building (fail with actionable, not silent)
ensure_writable_or_fail "$DATA_DIR" "data dir" || exit 1
ensure_writable_or_fail "$DATA_DIR/datasets" "datasets dir" || exit 1
ensure_writable_or_fail "$DATA_DIR/runs" "runs dir" || exit 1
chmod 750 "$DATA_DIR" 2>/dev/null || true
echo "Data dir: $DATA_DIR (persistent, outside repo clone, never deleted on startup)"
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

# ---- 4. Port and runtime checks (FR-2.6) — idempotent, never delete user data ----
port_in_use() {
  local p="$1"
  if command -v ss >/dev/null 2>&1; then ss -ltn "sport = :$p" 2>/dev/null | grep -q LISTEN
  elif command -v lsof >/dev/null 2>&1; then lsof -nP -iTCP:"$p" -sTCP:LISTEN >/dev/null 2>&1
  elif command -v netstat >/dev/null 2>&1; then netstat -ltn 2>/dev/null | grep -q ":$p "
  elif command -v fuser >/dev/null 2>&1; then fuser "$p/tcp" >/dev/null 2>&1
  else return 1; fi
}
# Idempotent rerun: if services already healthy, don't fail on ports-in-use — verify and exit mostly no-op
already_running=false
if run_with_timeout 5 curl -fs "$BACKEND_URL/healthz" >/dev/null 2>&1 && run_with_timeout 5 curl -fs "$UI_URL" >/dev/null 2>&1; then
  echo "Q-Bench services already running (healthz ok) — re-running is safe and mostly no-op; verifying build and health..."
  already_running=true
fi
if [[ "$already_running" != "true" ]]; then
  for p in "$PUBLIC_PORT" "$UI_PORT" "$BACKEND_PORT"; do
    if port_in_use "$p"; then
      echo "error: port $p is already in use by non-Q-Bench process. Stop that process or set QBENCH_PUBLIC_PORT/QBENCH_UI_PORT/QBENCH_BACKEND_PORT." >&2
      echo "Manual recovery: lsof -i :$p or ss -ltnp sport = :$p to find owner; do not run broad docker prune (never deletes user data/volumes)." >&2
      exit 1
    fi
  done
fi
# Docker daemon access check (never grant public UI Docker access)
QDRANT_IMAGE="${QBENCH_QDRANT_IMAGE:-qdrant/qdrant:v1.13.4}"
if ! run_with_timeout 10 docker info >/dev/null 2>&1; then
  cat >&2 <<EOF
error: docker daemon not accessible (docker info failed after 10s).
Never grant the public UI Docker access; daemon is for per-benchmark Qdrant only (pinned $QDRANT_IMAGE).
Manual recovery: sudo systemctl start docker (as privileged user), ensure user in docker group (sudo usermod -aG docker \$USER && newgrp docker), verify with docker info. Do not run docker prune --all (never deletes user volumes).
EOF
  if [[ "$DRY_RUN" == "true" ]]; then echo "dry-run: docker daemon check would fail here (non-fatal for dry-run)." >&2
  else exit 1
  fi
fi
if ! docker image inspect "$QDRANT_IMAGE" >/dev/null 2>&1; then
  check_disk_space || exit 1
  echo "Pulling pinned Qdrant image $QDRANT_IMAGE from approved registry (never deletes user volumes)..."
  if ! run_with_timeout 120 docker pull "$QDRANT_IMAGE" 2>&1; then
    cat >&2 <<EOF
error: failed to pull $QDRANT_IMAGE (timeout or network/registry failure after 120s).
Manual recovery: check VM can reach approved registry, free disk (df -h $DATA_DIR), retry: docker pull $QDRANT_IMAGE. Do not run prune that deletes datasets.
EOF
    exit 1
  fi
fi
# Storage checks before builds (do not proceed when / or /data low)
check_disk_space || exit 1
df -h "$DATA_DIR" 2>/dev/null | tail -n1 || true
df -h "${TMPDIR:-/tmp}" 2>/dev/null | tail -n1 || true

# ---- 5. Build UI and backend reproducibly (lockfile-backed, no bare npm install) ----
echo "Installing UI dependencies (lockfile-backed: npm ci)..."
if [[ -f "$ROOT/package-lock.json" ]]; then
  check_disk_space || exit 1
  echo "Running: npm ci --prefix $ROOT (source: $ROOT/package-lock.json, cache ${NPM_CONFIG_CACHE:-}, as invoking user, never sudo)"
  if ((${#GIT_AS_USER_CMD[@]})); then "${GIT_AS_USER_CMD[@]}" env NPM_CONFIG_CACHE="${NPM_CONFIG_CACHE:-}" npm ci --prefix "$ROOT"
  else (cd "$ROOT" && npm ci); fi
else
  cat >&2 <<EOF
error: package-lock.json missing in $ROOT — cannot run bare npm install (repository specifies lockfile-backed npm ci).
Manual recovery: ensure checkout is complete (git status), restore package-lock.json from git (git checkout HEAD -- package-lock.json), or re-clone. Do not guess package manager.
EOF
  exit 1
fi
echo "Building UI for production (next build, lockfile-backed)..."
check_disk_space || exit 1
export NEXT_PUBLIC_BENCH_API_BASE="${NEXT_PUBLIC_BENCH_API_BASE:-/api/v1}"
echo "NEXT_PUBLIC_BENCH_API_BASE=$NEXT_PUBLIC_BENCH_API_BASE (relative same-origin, no CORS, build caches on /data when / low)"
(cd "$ROOT" && npm run build)

echo "Building Go backend (backend command as defined by repo)..."
check_disk_space || exit 1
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
QBENCH_ALLOW_LOOPBACK_ORIGINS="${QBENCH_ALLOW_LOOPBACK_ORIGINS:-true}"
export QBENCH_ALLOW_LOOPBACK_ORIGINS
echo "Public origin: $PUBLIC_ORIGIN (TLS $TLS_MODE, discovered host $DISCOVERED_HOST)"
echo "CORS: canonical public origin=$PUBLIC_ORIGIN (QBENCH_PUBLIC_ORIGIN, unchanged) | loopback forwarding origins enabled=$QBENCH_ALLOW_LOOPBACK_ORIGINS (QBENCH_ALLOW_LOOPBACK_ORIGINS=true to allow https://127.0.0.1:3000/https://localhost:<port> via local port forward; strict parsed exact host, no substring, no *, credentials preserved)"

# ---- 7. Start backend, UI, proxy with supervision (FR-2.7) ----
# ---- 7. Foreground backend-only logging supervisor (no detached, no log/pid files) ----
# This script stays attached to the terminal and streams only the Go backend logs.
# UI and proxy run as suppressed children (stdout/stderr to /dev/null). Backend runs
# with output to this terminal. No nohup/disown/systemd, no log files/pid files.
# On Ctrl-C, SIGTERM, SIGHUP, or SSH closure, only children started here are stopped.
# Startup failures clean up already-started children and return a useful error.
# Do not create or delete log files/dirs, datasets, runs, or certs.

# Forward QBENCH_* env to backend unchanged; set VM-specific defaults
export QBENCH_ADDR="${QBENCH_ADDR:-127.0.0.1:${BACKEND_PORT}}"
export QBENCH_CORS_ORIGINS="${QBENCH_CORS_ORIGINS:-$PUBLIC_ORIGIN}"
export QBENCH_PUBLIC_ORIGIN="$PUBLIC_ORIGIN"
# Loopback forwarding origins for local port forwarding/development (e.g., https://127.0.0.1:3000 via ssh -L)
# Canonical public origin remains $PUBLIC_ORIGIN; this separate flag allows loopback only (localhost/127.0.0.1/[::1] http/https any port) via strict parsed checks, not substring.
export QBENCH_ALLOW_LOOPBACK_ORIGINS="${QBENCH_ALLOW_LOOPBACK_ORIGINS:-true}"
export QBENCH_DATA_DIR="$DATA_DIR"
# Do not expose backend on public interface when behind proxy
if [[ "$QBENCH_ADDR" != "127.0.0.1:"* && "$QBENCH_ADDR" != "localhost:"* && "$QBENCH_ADDR" != "[::1]:"* ]]; then
  echo "warning: QBENCH_ADDR=$QBENCH_ADDR is not loopback; backend will be exposed beyond proxy. Use 127.0.0.1:${BACKEND_PORT} behind proxy." >&2
fi
export QBENCH_BACKEND_URL="$BACKEND_URL"
export QBENCH_UI_URL="$UI_URL"
export QBENCH_PUBLIC_PORT="$PUBLIC_PORT"
export QBENCH_TLS_CERT QBENCH_TLS_KEY
# Secure cookie must be false for http pilot fallback, true for https org use
if [[ "$TLS_MODE" == "http" ]]; then export QBENCH_SESSION_COOKIE_SECURE="false"; fi

# Prevent accidental Docker TCP exposure
if [[ -n "${DOCKER_HOST:-}" ]] && [[ "$DOCKER_HOST" == tcp://* ]]; then
  echo "warning: DOCKER_HOST=$DOCKER_HOST exposes Docker daemon on TCP; restrict to unix socket on this VM." >&2
fi

# Deprecated LLM flag — always enabled, but honor env for backwards compat and normalize
if [[ "${QBENCH_LLM_ENABLED:-true}" != "true" ]]; then
  echo "note: QBENCH_LLM_ENABLED=${QBENCH_LLM_ENABLED} is deprecated; chat is always enabled. Treating as enabled." >&2
  export QBENCH_LLM_ENABLED="true"
else
  export QBENCH_LLM_ENABLED="true"
fi
if [[ -n "${QBENCH_LOG_LEVEL:-}" ]]; then export QBENCH_LOG_LEVEL; fi
if [[ -n "${QBENCH_MAX_CONCURRENT_RUNS:-}" ]]; then export QBENCH_MAX_CONCURRENT_RUNS; fi
if [[ -n "${QBENCH_SSO_ENABLED:-}" ]]; then export QBENCH_SSO_ENABLED; fi
export QBENCH_LLM_API_BASE="${QBENCH_LLM_API_BASE:-https://tokens.corp.nutanix.com/enterpriseai/gateway/v1}"
export QBENCH_LLM_MODEL="${QBENCH_LLM_MODEL:-muse-spark-816b}"
export QBENCH_LLM_MAX_TOKENS="${QBENCH_LLM_MAX_TOKENS:-4096}"

CHILD_PIDS=()
CLEANING_UP=false

cleanup_children() {
  if [[ "$CLEANING_UP" == "true" ]]; then return 0; fi
  CLEANING_UP=true
  local pid
  for pid in "${CHILD_PIDS[@]}"; do
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
    fi
  done
  # Give children a moment to exit gracefully
  local waited=0
  while (( waited < 5 )); do
    local alive=false
    for pid in "${CHILD_PIDS[@]}"; do
      if kill -0 "$pid" 2>/dev/null; then alive=true; break; fi
    done
    if [[ "$alive" == "false" ]]; then break; fi
    sleep 1
    waited=$((waited+1))
  done
  # Force kill any still alive
  for pid in "${CHILD_PIDS[@]}"; do
    if kill -0 "$pid" 2>/dev/null; then
      kill -9 "$pid" 2>/dev/null || true
    fi
  done
  # Do not delete logs/datasets/runs/certs — only stop processes we started
}

handle_signal() {
  local sig="$1"
  echo "" >&2
  if [[ "$sig" == "HUP" ]]; then
    echo "Shutting down Q-Bench (hangup/SSH closed) — stopping children only..." >&2
  else
    echo "Shutting down Q-Bench (signal $sig) — stopping children only..." >&2
  fi
  cleanup_children
  # Do not kill unrelated processes; exit cleanly
  exit 0
}

trap 'handle_signal INT' INT
trap 'handle_signal TERM' TERM
trap 'handle_signal HUP' HUP
# Ensure cleanup on any exit path (including startup failure) without killing unrelated processes
trap 'cleanup_children' EXIT

echo "Starting Q-Bench in foreground mode (backend logs to this terminal, UI/proxy suppressed)..."
echo "Press Ctrl-C to stop all services gracefully."

# Helper to start suppressed child and track PID
start_suppressed() {
  local name="$1"; shift
  echo "Starting $name (suppressed, no log file)..."
  # UI/proxy must not pollute backend log stream: redirect both stdout/stderr to /dev/null
  "$@" >/dev/null 2>&1 &
  local pid=$!
  CHILD_PIDS+=("$pid")
  sleep 1
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "error: $name failed to start (pid $pid exited immediately)." >&2
    echo "Manual recovery: check $name configuration, ports $UI_PORT/$PUBLIC_PORT, and run 'npm run build' output above." >&2
    cleanup_children
    trap - EXIT
    return 1
  fi
  echo "$name started (pid $pid, suppressed)"
}

# Start UI and proxy first, suppressed
if ! start_suppressed "qbench-ui" env NEXT_PUBLIC_BENCH_API_BASE=/api/v1 PORT="$UI_PORT" HOSTNAME=127.0.0.1 QBENCH_BACKEND_URL="$BACKEND_URL" npm run start -- -p "$UI_PORT" -H 127.0.0.1; then
  echo "error: qbench-ui failed to start — cleaning up and exiting." >&2
  trap - EXIT
  exit 1
fi
if ! start_suppressed "qbench-proxy" node "$ROOT/scripts/vm-proxy.mjs"; then
  echo "error: qbench-proxy failed to start — cleaning up and exiting." >&2
  trap - EXIT
  cleanup_children
  exit 1
fi

# NAI gateway reachability report — diagnostics only, never disables verification
# Live chat is always enabled (QBENCH_LLM_ENABLED is deprecated).
echo "Chat assistant: live NAI enabled (gateway ${QBENCH_LLM_API_BASE} model ${QBENCH_LLM_MODEL}) — always enabled; each user must still submit their own NuToken via UI/session."
if run_with_timeout 5 curl -fs "${QBENCH_LLM_API_BASE}/models" >/dev/null 2>&1; then
  echo "NAI gateway: unexpectedly reachable without auth (check gateway); user NuToken still required."
else
  echo "NAI gateway: not anonymously reachable (expected 401); backend will validate per-user NuToken via NAI on POST /api/v1/auth/session."
fi

# Start backend in background initially so we can health-check before entering foreground wait
# Backend must run with WorkingDirectory=$ROOT/backend so relative config/schema.json resolves.
# Launcher cwd stays unchanged (cd happens inside bash -c subprocess).
echo "Starting qbench-backend (logs will stream below)..."
bash -c 'cd "$1" && exec "$2"' _ "$ROOT/backend" "$ROOT/backend/bin/qbench-server" &
BACKEND_PID=$!
CHILD_PIDS+=("$BACKEND_PID")
sleep 1
if ! kill -0 "$BACKEND_PID" 2>/dev/null; then
  echo "error: qbench-backend failed to start (pid $BACKEND_PID exited immediately)." >&2
  echo "Manual recovery: check backend binary at $ROOT/backend/bin/qbench-server, config at $ROOT/backend/config/schema.json, and port $BACKEND_PORT." >&2
  trap - EXIT
  cleanup_children
  exit 1
fi
echo "qbench-backend started (pid $BACKEND_PID, streaming to this terminal)"
echo ""

# ---- 8. Wait for health checks (before entering foreground wait) ----
echo "Waiting for services to become healthy..."
HEALTH_OK=false
for _ in $(seq 1 90); do
  BACKEND_HEALTH=false; UI_HEALTH=false
  if run_with_timeout 5 curl -fs "$BACKEND_URL/healthz" >/dev/null 2>&1; then BACKEND_HEALTH=true; fi
  if run_with_timeout 5 curl -fs "$UI_URL" >/dev/null 2>&1; then UI_HEALTH=true; fi
  if [[ "$BACKEND_HEALTH" == "true" && "$UI_HEALTH" == "true" ]]; then HEALTH_OK=true; break; fi
  # If any child died during wait, abort with cleanup
  if ! kill -0 "$BACKEND_PID" 2>/dev/null; then
    echo "error: qbench-backend died during startup (pid $BACKEND_PID)." >&2
    trap - EXIT
    cleanup_children
    exit 1
  fi
  ui_alive=false
  for pid in "${CHILD_PIDS[@]}"; do
    if [[ "$pid" != "$BACKEND_PID" ]] && kill -0 "$pid" 2>/dev/null; then ui_alive=true; fi
  done
  if [[ "$ui_alive" == "false" ]]; then
    echo "error: qbench-ui or qbench-proxy died during startup." >&2
    trap - EXIT
    cleanup_children
    exit 1
  fi
  sleep 1
done
if [[ "$HEALTH_OK" != "true" ]]; then
  echo "warning: backend/UI did not become healthy within 90s. Check docker status and 'curl $BACKEND_URL/healthz'; proxy may still be starting." >&2
  # Do not exit — allow foreground backend to continue and emit diagnostics
fi
# Public origin check via proxy (must succeed before printing URL) — diagnostics only
PUBLIC_OK=false
CURL_TLS_FLAG=""
if [[ "$TLS_MODE" == "https" ]]; then
  if run_with_timeout 5 curl -fs "$PUBLIC_ORIGIN/healthz" >/dev/null 2>&1; then PUBLIC_OK=true
  elif run_with_timeout 5 curl -kfs "$PUBLIC_ORIGIN/healthz" >/dev/null 2>&1; then PUBLIC_OK=true; CURL_TLS_FLAG="-k (self-signed)"; echo "note: public origin $PUBLIC_ORIGIN/healthz requires -k (self-signed); replace with trusted cert for org use." >&2
  fi
  if [[ "$PUBLIC_OK" == "true" ]] && ! run_with_timeout 5 curl -kfs "$PUBLIC_ORIGIN/api/v1/schema" >/dev/null 2>&1; then echo "warning: proxy /api/v1 not yet serving via $PUBLIC_ORIGIN" >&2; PUBLIC_OK=false; fi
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
  printf '\033[1;33mServices starting; public origin %s not yet healthy — check firewall/NAT. Backend %s UI %s\033[0m\n' "$PUBLIC_ORIGIN" "$BACKEND_URL" "$UI_URL"
  echo "VM network prerequisites: VM NIC, route, firewall/security policy, and any NAT/port-forward must be configured by admin; start.vm.sh cannot configure Prism/upstream rules." >&2
  if [[ "$TLS_MODE" == "http" ]]; then echo "Plain http is for isolated local dev only; org-wide use requires https with trusted cert containing IP SAN or DNS SAN." >&2; fi
  echo "If you used a raw IP, cert must contain that IP as SAN; otherwise use internal DNS resolving to the VM." >&2
fi
echo "Foreground mode: backend logs stream below. Press Ctrl-C to stop all services."
echo "Status: ./status.vm.sh (or check curl $PUBLIC_ORIGIN/healthz)"
echo "Data:   $DATA_DIR/{datasets,runs} (persistent, survives restarts/upgrades, never deleted on startup)"
echo "Stop:   Ctrl-C in this terminal (graceful, children only) or ./stop.vm.sh from another shell"
echo "Concurrency: QBENCH_MAX_CONCURRENT_RUNS=${QBENCH_MAX_CONCURRENT_RUNS:-1} (queued beyond limit)"
echo "Access control: $( [[ -n "${QBENCH_SSO_ENABLED:-}" ]] && echo "corporate SSO" || echo "restricted network/VPN allowlist — do not advertise org-wide until SSO configured (PRD §7)" )"
if [[ -n "$CURL_TLS_FLAG" ]]; then echo "TLS: self-signed cert in use ($QBENCH_TLS_CERT) — browsers will warn until trusted cert is provisioned."; fi
echo ""
echo "Verify from a second machine (not localhost on VM): curl $CURL_TLS_FLAG $PUBLIC_ORIGIN/healthz && curl $CURL_TLS_FLAG $PUBLIC_ORIGIN/api/v1/schema | head"
echo ""
echo "--- Backend logs (only backend) ---"

# Remove EXIT trap that would double-cleanup on wait exit; handle wait explicitly
trap - EXIT
# Foreground wait: stream backend logs until it exits or signal arrives
# UI/proxy remain suppressed in background
wait "$BACKEND_PID"
BACKEND_EXIT=$?
echo "" >&2
echo "Backend exited with code $BACKEND_EXIT — cleaning up UI/proxy..." >&2
cleanup_children
exit "$BACKEND_EXIT"
