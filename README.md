# Q-Bench — Qdrant benchmarking configurator (Nutanix-branded, browser-only)

Next.js chat-first UI + Go backend that runs Qdrant in Docker per benchmark, streams SSE, and stores reports. See `backend/README.md` for API, datasets, and report details. Chat assistant docs in that README’s “Chat assistant” section.

## Quick start

### Mac / local development (preserved workflow)

```bash
./start.local.sh            # next dev on http://localhost:3000 + Go on :8080
# or compatibility wrapper (Darwin → local, Linux → VM):
./start.sh
```

Local uses `NEXT_PUBLIC_BENCH_API_BASE=http://localhost:8080/api/v1` direct, `logs/ui.log`, foregrounded Go. See `start.local.sh` header and `backend/README.md` Configuration table.

### Nutanix Linux VM — one-command bootstrap (single command checks, installs, builds, starts, verifies)

Tested **recommended** Nutanix VM images are `nutanix-rocky-9.4-x86_64-2026.2` / `nutanix-rhel-9.4-x86_64-2026.2` (`x86_64`, `dnf`+`systemd`, `/data` preferred — see `docs/VM_APPROVED_RUNTIMES.md` for tested list). `start.vm.sh` **detects and reports** distro/version/arch but does **not** hard-fail on unlisted images: e.g., Rocky 8.10 x86_64 proceeds with an *untested warning* when actual capabilities pass (`glibc >=2.28`, `x86_64`/`aarch64`, Node/Go/Docker/disk/temp OK). It fails only for a **demonstrated incompatibility** (unsupported arch, incompatible libc) or missing mandatory prerequisite, with a specific remediation, and never installs or replaces Linux. Dependency installation is separate from OS name and uses only configured trusted sources (never invent URLs / never add unapproved repos).

```bash
git clone <repo> && cd q-bench   # prefer /data/q-bench when / is low (auto-detected)
./start.vm.sh               # checks OS/arch, Git (as you, timeout 15s), disk/writable, Linuxbrew (/data/linuxbrew) + Node>=18.17/rec20.9 + Go>=1.26.4 (from package-lock.json/go.mod) via approved brew/dnf/internal artifact (never sudo for brew/git/npm/go), builds (npm ci + next build, go build), starts proxy/backend/UI, verifies https://<VM>:3000/healthz
./start.vm.sh --dry-run     # check-only: prerequisites, disk, Git, runtimes, brew, docker
./start.vm.sh --install     # allow approved user-space installs into /data/qbench-runtimes (still no system replace, needs QBENCH_APPROVED_* source if not already present)
./status.vm.sh              # ports/health/docker (diagnostics only, never configures firewall/NAT)
./stop.vm.sh                # stop all (idempotent, never deletes datasets/reports/volumes, no prune; primary is Ctrl-C in start terminal)
```

One-command flow is idempotent and mostly no-op on rerun (detects already-healthy services, skips ports). Host prerequisites only via explicitly approved `dnf --enablerepo=<QBENCH_APPROVED_DNF_REPO>` with minimum privilege; if approval/source/privilege missing, script stops with exact `sudo dnf install --enablerepo=…` command. Never deletes user files, benchmark data, reports, or Colima disks. See `docs/VM_DEPLOYMENT.md` for architecture + manual recovery path and `docs/VM_APPROVED_RUNTIMES.md` for exact supported image/source configuration (if `TBD`, blocker is reported, not guessed).

### Wrapper `start.sh`

Documented dispatch: macOS → `start.local.sh` (next dev), Linux → `start.vm.sh` (production proxy). Prefer calling the explicit script to avoid ambiguity.

## Architecture modes

- **Local (`start.local.sh`):** `next dev` on `localhost:3000`, Go on `:8080` (all interfaces via `QBENCH_ADDR=:8080`), CORS `localhost:3000`, foreground Go + background UI.
- **VM (`start.vm.sh`):** `next start` on `127.0.0.1:3001` + Go on `127.0.0.1:8080` (loopback only) behind `scripts/vm-proxy.mjs` TLS terminator on `:3000` (`proxy_buffering off` for SSE). Browser uses relative `/api/v1`. Linuxbrew at `/data/linuxbrew` (reused, bootstrapped only from `QBENCH_APPROVED_BREW_INSTALLER`), Node/Go via approved `brew` or internal tarball into `/data/qbench-runtimes` (never system replace, never `sudo` for user ops), caches on `/data` (`/data/.npm-cache`, `/data/.gocache`, `/data/tmp`) when `/` low, persistent `QBENCH_DATA_DIR` outside clone (`/var/lib/qbench` → `~/qbench-data` → `./data`), pinned `qdrant/qdrant:v1.13.4`, `QBENCH_PUBLIC_ORIGIN` (`https://<VM>:3000` validated), foreground mode: backend logs stream to terminal only, UI/proxy suppressed (no log/pid files, no systemd/nohup, Ctrl-C/SIGHUP graceful cleanup). Never `prune` volumes.

Never run `next dev` for the team VM mode — use production build/start.

## Environment

All `QBENCH_*` pass through to backend (see `backend/README.md` Configuration). Live chat is always enabled (no `QBENCH_LLM_ENABLED` flag needed); `QBENCH_LLM_API_BASE`/`QBENCH_LLM_MODEL` have defaults but can be overridden. NuToken is per-user via UI `type="password"` → `POST /api/v1/auth/session` → HttpOnly Secure `qbench_session` (memory-only, 30m idle 8h absolute), never in env/files/logs/prompts/reports; each user still submits their own token. Plain HTTP only for isolated local dev, never org-wide.

## Project layout

- `app/` — Next.js Nutanix-branded UI (`app/page.tsx` chat-first, `app/runs`, `components/Wizard.tsx` stepper, `lib/api.ts` relative base)
- `backend/` — Go service (`cmd/qbench-server`, `internal/config` `QBENCH_PUBLIC_ORIGIN`/`CORS`, `internal/api` CORS/SSE, `internal/auth/session`, `internal/executor.Local`, `internal/runs`)
- `scripts/vm-proxy.mjs` — VM TLS proxy (`:3000` → loopback UI/API, no buffering)
- `start.local.sh` / `start.vm.sh` / `stop.vm.sh` / `status.vm.sh` — lifecycle (foreground, no log files; see `docs/VM_DEPLOYMENT.md`)
- `docs/VM_DEPLOYMENT.md` — full VM prerequisites, one-command flow, verification from second machine, security, troubleshooting
- `docs/sparse-hybrid-implementation.md` — sparse/hybrid track

## Development

```bash
npm run typecheck && npm test && npm run build   # 13 routes (UI, API mock), jsdom + Vitest
cd backend && go vet ./... && go test -race ./...  # 9 pkgs, Docker/Qdrant faked
```

## Support & manual recovery

**OS compatibility (capability-based, not image allowlist):** `start.vm.sh` reports distro/version/arch; unlisted images including **Rocky 8.10 x86_64** are *untested warnings, not blockers* — they proceed when `glibc >=2.28`, `x86_64`/`aarch64`, and all tool/Node/Go/Docker/disk checks pass. Tested recommended images are `nutanix-rocky-9.4-x86_64-2026.2` / `nutanix-rhel-9.4-x86_64-2026.2` (`rocky|rhel 9.4`, `x86_64`, `dnf` — `docs/VM_APPROVED_RUNTIMES.md`). A failure is for demonstrated arch/libc incompatibility or a missing mandatory prerequisite only (never install/replace Linux; never add unapproved repos). For pilot self-signed cert, `curl -k https://<VM>:3000/healthz`; provision trusted cert (IP SAN if IP, else DNS SAN) before org-wide.

**Manual recovery path (when approved source/privilege missing):**
- `QBENCH_APPROVED_BREW_INSTALLER`/`NODE_INSTALLER`/`GO_INSTALLER`/`DNF_REPO` unset → script prints exact blocker and `Set QBENCH_APPROVED_*=/path/to/approved-artifact and re-run with --install` or `sudo dnf install --enablerepo=<approved-repo> <pkg>`.
- Low disk (`/ <1GiB` or `/data <5GiB rec`) → free space or `QBENCH_DATA_DIR=/data/qbench-data QBENCH_TMP_DIR=/data/tmp` (prefers `/data` automatically).
- Git auth/network timeout (15s) → `ssh-add -l`, `GIT_SSH_COMMAND="ssh -vvv" git ls-remote` as your user (never via sudo).
- Docker daemon not accessible → `sudo systemctl start docker` + `usermod -aG docker` as privileged user, not via UI.
- No approved source documented → blocker in `docs/VM_APPROVED_RUNTIMES.md` — request from Nutanix infra with exact version from `package-lock.json`/`go.mod`, do not guess.
