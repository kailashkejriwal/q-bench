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

### Nutanix Linux VM — one-command production

Target is the approved Nutanix corporate Linux VM image (`https://<VM>:3000` via TLS proxy to loopback backends). Generic Linux checks without guessing a package manager; provide exact image/distro/version/arch to finalize OS bootstrap.

```bash
git clone <repo> && cd q-bench
./start.vm.sh               # build (npm ci + next build + go build) + start, print https://<VM>:3000
./start.vm.sh --dry-run     # preflight only
./status.vm.sh              # ports/health/docker/logs
./logs.vm.sh                # tail logs (redacted)
./stop.vm.sh                # stop all (idempotent, never deletes datasets/reports)
```

Full prerequisites (VM NIC/route/firewall/NAT by admin, trusted cert with IP/DNS SAN, SSO or pilot VPN allowlist, outbound NAI `https://tokens.corp.nutanix.com/...` reachable) and architecture are in `docs/VM_DEPLOYMENT.md`. `start.vm.sh` cannot configure Prism/upstream network — admin must open inbound TCP `3000` to Nutanix network/VPN.

### Wrapper `start.sh`

Documented dispatch: macOS → `start.local.sh` (next dev), Linux → `start.vm.sh` (production proxy). Prefer calling the explicit script to avoid ambiguity.

## Architecture modes

- **Local (`start.local.sh`):** `next dev` on `localhost:3000`, Go on `:8080` (all interfaces via `QBENCH_ADDR=:8080`), CORS `localhost:3000`, foreground Go + background UI.
- **VM (`start.vm.sh`):** `next start` on `127.0.0.1:3001` + Go on `127.0.0.1:8080` (loopback only) behind `scripts/vm-proxy.mjs` TLS terminator on `:3000` (`proxy_buffering off` for SSE). Browser uses relative `/api/v1`. Persistent `QBENCH_DATA_DIR` outside clone (`/var/lib/qbench` → `~/qbench-data` → `./data`), pinned `qdrant/qdrant:v1.13.4`, `QBENCH_PUBLIC_ORIGIN` (`https://<VM>:3000` validated), systemd if available else nohup pidfiles surviving SSH exit.

Never run `next dev` for the team VM mode — use production build/start.

## Environment

All `QBENCH_*` pass through to backend (see `backend/README.md` Configuration). NuToken is per-user via UI `type="password"` → `POST /api/v1/auth/session` → HttpOnly Secure `qbench_session` (memory-only, 30m idle 8h absolute), never in env/files/logs/prompts/reports. `QBENCH_LLM_ENABLED=true` only with approved non-secret `QBENCH_LLM_API_BASE`/`QBENCH_LLM_MODEL`; each user still submits their own token. Plain HTTP only for isolated local dev, never org-wide.

## Project layout

- `app/` — Next.js Nutanix-branded UI (`app/page.tsx` chat-first, `app/runs`, `components/Wizard.tsx` stepper, `lib/api.ts` relative base)
- `backend/` — Go service (`cmd/qbench-server`, `internal/config` `QBENCH_PUBLIC_ORIGIN`/`CORS`, `internal/api` CORS/SSE, `internal/auth/session`, `internal/executor.Local`, `internal/runs`)
- `scripts/vm-proxy.mjs` — VM TLS proxy (`:3000` → loopback UI/API, no buffering)
- `start.local.sh` / `start.vm.sh` / `stop.vm.sh` / `status.vm.sh` / `logs.vm.sh` — lifecycle (see `docs/VM_DEPLOYMENT.md`)
- `docs/VM_DEPLOYMENT.md` — full VM prerequisites, one-command flow, verification from second machine, security, troubleshooting
- `docs/sparse-hybrid-implementation.md` — sparse/hybrid track

## Development

```bash
npm run typecheck && npm test && npm run build   # 13 routes (UI, API mock), jsdom + Vitest
cd backend && go vet ./... && go test -race ./...  # 9 pkgs, Docker/Qdrant faked
```

## Support

Supported OS for VM is the standard Nutanix Linux image (image name/distro/version/arch TBD before OS-specific installs finalized). Do not claim support for arbitrary Linux; on unsupported OS `start.vm.sh` fails with actionable instructions. For pilot with self-signed cert, `curl -k https://<VM>:3000/healthz`; provision trusted cert (IP SAN if IP, else DNS SAN) before org-wide rollout.
