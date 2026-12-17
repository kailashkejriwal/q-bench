# Q-Bench VM Deployment — `https://<VM>:3000` single origin

Production mode serves the Next.js UI and Go API through one TLS-terminated origin on port `3000`. Browser requests use relative `/api/v1` (no CORS, no `localhost` in bundle). Go and Next listen only on loopback (`127.0.0.1:3001` UI, `127.0.0.1:8080` API); only the proxy is on the VM network.

```
Browser https://vm:3000
  → :3000 TLS proxy (scripts/vm-proxy.mjs or nginx, proxy_buffering off)
      ├─ /             → 127.0.0.1:3001 (next start)
      ├─ /api/v1/*     → 127.0.0.1:8080 (Go) — same for /healthz
      └─ SSE /api/v1/runs/{id}/events streams without buffering
Qdrant: per-run ephemeral container qbench-<runId> on anon volume, removed after run (v1.13.4 pinned).
Data: QBENCH_DATA_DIR outside repo (default /var/lib/qbench, fallback $HOME/qbench-data) — datasets/runs persist across restarts/clones.
```

## Prerequisites — must be supplied before org-wide use

- **OS compatibility (detection, not allowlist):** `start.vm.sh` detects and reports distro/version/arch (`/etc/os-release` + `uname -m`). Unlisted images — including Rocky Linux 8.10 x86_64 — are treated as **untested warnings, not automatic blockers**; the script continues when actual requirements pass: supported arch (`x86_64`/`aarch64`), compatible `glibc >=2.28`, required commands, Node/Go versions, Docker access, disk/temp space, and other runtime capabilities. It fails only for a **demonstrated incompatibility** (e.g., unsupported arch, incompatible libc) or a missing mandatory prerequisite, with a specific remediation, and **never installs or replaces Linux**. Tested images are listed in `docs/VM_APPROVED_RUNTIMES.md`; legacy `QBENCH_APPROVED_IMAGE_ID`/`QBENCH_APPROVED_OS_ALLOWLIST` env vars are now advisory only. Dependency installation is separate from OS name and uses only configured trusted sources (see next item).
- **Runtimes (from repo, not invented):** Node `>=18.17` (rec `>=20.9`, Next 16.5.2) and Go `>=1.26.4` (`backend/go.mod`). If missing/outdated, `start.vm.sh` only installs from a Nutanix-approved source (`QBENCH_APPROVED_NODE_INSTALLER` / `QBENCH_APPROVED_GO_INSTALLER`) into `QBENCH_RUNTIME_DIR` (`/data/qbench-runtimes` by default, not replacing system runtimes). If that source is unknown, it stops with exact blocker — see `docs/VM_APPROVED_RUNTIMES.md`. Never `curl|bash` arbitrary URLs, never add unapproved repos — OS approval never bypasses package-source checks.
- **Disk & writable locations:** `start.vm.sh` checks `/` has `>=1 GiB` free and fails fast (never deletes user data or silently continues). If `/` is low but `/data` has space, it prefers `/data` for checkout (`/data/q-bench`), build caches (`/data/.npm-cache`, `/data/.gocache`, `/data/tmp` via `TMPDIR`/`QBENCH_TMP_DIR`), and persistent data (`QBENCH_DATA_DIR=/data/qbench-data`). All dirs are tested writable before builds.
- **Git as invoking user:** `start.vm.sh` runs `git ls-remote` as `$SUDO_USER` (not via `sudo`) with `timeout 15s` and actionable auth/network diagnostics so their SSH key/agent is used. Provide a reachable git remote and loaded agent (`ssh-add -l`).
- **Network:** routable VM address/DNS from authorized users; NIC, firewall/security policy, NAT/port-forward configured by VM/network admin (`start.vm.sh` never configures Prism/firewall/NAT/SSH tunnels/port forwarding — diagnostics/instructions only). Open inbound TCP `3000` only to Nutanix network/VPN or identity allowlist.
- **TLS:** browser-trusted cert+key for `https://<VM>:3000`. If users use raw IP, cert must contain IP as SAN; otherwise use internal DNS. Self-signed pilot cert is generated with SAN for discovered host/IP if `openssl` is present and no cert exists — replace with trusted cert for org use. Plain HTTP is for isolated local dev only; never org-wide.
- **Auth:** corporate SSO/auth mechanism or, for restricted pilot, VPN/allowlist. NuToken is for NAI inference only, not Q-Bench login. Until SSO is integrated, deployment is pilot-only, not org-wide.
- **Outbound NAI:** VM can resolve and TLS to `https://tokens.corp.nutanix.com/enterpriseai/gateway/v1`; respect `HTTPS_PROXY`/`SSL_CERT_FILE`, never disable verification.

## One-command start

```bash
git clone <repo> && cd q-bench
./start.vm.sh            # build + start, print https://<VM>:3000
./start.vm.sh --dry-run  # preflight only
```

What it does idempotently (safe to re-run, never deletes datasets/reports):
1. Detect and report distro/version/arch (`/etc/os-release` + `uname -m` + `ldd --version` for glibc); unlisted images including Rocky 8.10 x86_64 proceed with an *untested warning* when actual capabilities (arch `x86_64`/`aarch64`, glibc `>=2.28`) pass — fail only for demonstrated arch/libc incompatibility; verify `/data` presence; check Git remote as invoking user with `timeout 15s` and auth/network diagnostics (never via `sudo`).
2. Check disk (`/` ≥1 GiB, `/data` ≥5 GiB rec) — fails fast if full, prefers `/data` for checkout/caches/temp (`TMPDIR=/data/tmp`, `NPM_CONFIG_CACHE`, `GOCACHE`); verify writable dirs before builds.
3. Check tools: `git`, `curl`, port tool, `openssl`; for `node`/`npm`/`go` verify versions from repo (`package.json`/`go.mod`) and if missing/outdated only install from Nutanix-approved trusted source into `QBENCH_RUNTIME_DIR` (`/data/qbench-runtimes`) with `--install`, never replacing system runtimes or adding unapproved repos — otherwise stop with blocker from `docs/VM_APPROVED_RUNTIMES.md`; OS name alone never bypasses package-source checks.
4. `npm ci` (reproducible) + `npm run build` (not `next dev`) with `NEXT_PUBLIC_BENCH_API_BASE=/api/v1` (relative), `go build -o backend/bin/qbench-server`.
5. Create `QBENCH_DATA_DIR` (`/var/lib/qbench` if writable else `$HOME/qbench-data`; override with `QBENCH_DATA_DIR`) with safe permissions — never delete datasets/runs. No log files or log directories are created (foreground mode).
6. Verify ports free (`3000`, `3001`, `8080`), `docker info`, `qdrant/qdrant:v1.13.4` present or pull from approved registry.
7. TLS: use `QBENCH_TLS_CERT`/`QBENCH_TLS_KEY` if set; else generate self-signed with SAN for discovered host/IP (pilot only).
8. Start `qbench-backend` (`QBENCH_ADDR=127.0.0.1:8080`, `QBENCH_CORS_ORIGINS` includes `QBENCH_PUBLIC_ORIGIN`), `qbench-ui` (`127.0.0.1:3001`), `qbench-proxy` (`:3000` HTTPS if cert else HTTP) in foreground: backend logs stream to this terminal (only backend visible), UI/proxy are suppressed children (no log files, no pid files, no systemd/nohup). On Ctrl-C/SIGTERM/SIGHUP/SSH close, only children started here are stopped gracefully.
9. Health checks: `127.0.0.1:8080/healthz` + `127.0.0.1:3001` + `https://<VM>:3000/healthz` and `/api/v1/schema` via proxy; print URL and status. No secrets printed. Firewall/NAT diagnostics only (never auto-configure). Backend NAI diagnostics (method/endpoint, Origin presence/value, model, status, correlation ID, bounded body) stream to same terminal, redacted.

## Lifecycle

```bash
./start.vm.sh    # foreground: streams backend logs only (Ctrl-C to stop gracefully)
./status.vm.sh   # ports + health + docker + disk (no pidfiles/systemd)
./stop.vm.sh     # stop leaked children by port (primary stop is Ctrl-C in start terminal, idempotent)
```

Restart/upgrade is non-destructive: code rebuild keeps `QBENCH_DATA_DIR/datasets` (verified cache, resumable via `manifest.json`) and `runs/{id}/spec.json state.json events.jsonl report.json` (crash-nonterminal marked failed, containers `qbench.managed=true` removed on boot).

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `QBENCH_PUBLIC_ORIGIN` | `https://<discoveredHost>:3000` | Public origin for browser/CORS (must be https for org use). Set explicitly for DNS/ IP. Validated as https://… |
| `QBENCH_PUBLIC_PORT` | `3000` | Proxy listen port |
| `QBENCH_ADDR` | `127.0.0.1:8080` | Go listen (loopback only behind proxy; never `0.0.0.0:8080` when proxied) |
| `QBENCH_DATA_DIR` | `/var/lib/qbench` → `~/qbench-data` → `./data` | Persistent datasets/runs outside clone (no log files; logs are foreground only) |
| `QBENCH_TLS_CERT`/`QBENCH_TLS_KEY` | `$DATA_DIR/certs/tls.crt/.key` | Trusted cert+key; if missing, self-signed pilot cert generated |
| `QBENCH_CORS_ORIGINS` | `$PUBLIC_ORIGIN` | Browser origins allowed (never `*` with cookies) |
| `QBENCH_ALLOW_LOOPBACK_ORIGINS` | `true` | Loopback forwarding policy: when `true`, allows `http/https://localhost:*, http/https://127.0.0.1:*, http/https://[::1]:*` (any forwarded local port) for browser via `ssh -L` / local port forward. Canonical `QBENCH_PUBLIC_ORIGIN` (e.g., `https://vectordb-benchmarking:3000`) unchanged; external origins still rejected via strict parsed exact host (no substring, no `*`). Set `false` to allow only explicit `QBENCH_CORS_ORIGINS`. |
| `QBENCH_MAX_CONCURRENT_RUNS` | `1` | Concurrent heavy runs queued; 409/429 beyond limit |
| `QBENCH_LLM_ENABLED` | `true` (deprecated, ignored) | Live chat is always enabled; gateway/model have defaults |
| `QBENCH_LLM_API_BASE` | `https://tokens.corp.nutanix.com/enterpriseai/gateway/v1` | Gateway (must be https) |
| `QBENCH_LLM_MODEL` | `muse-spark-816b` | Default model if user has it and in reviewed list |
| `QBENCH_SSO_ENABLED` | unset | Pilot = VPN allowlist; set when corporate SSO integrated |

All `QBENCH_*` are passed to backend; NuToken stays per-user via `POST /api/v1/auth/session` → HttpOnly Secure `qbench_session` cookie (memory-only, idle 30m absolute 8h), never in env/files/logs/prompts/reports. Access control before protected UI/API; runs owned by authenticated user (default per-user visibility).

## Local development

Mac/localhost remains `./start.local.sh` (`next dev` on `3000`, `localhost:8080` direct, foregrounded Go). `./start.sh` is a wrapper: Darwin → `start.local.sh`, Linux → `start.vm.sh` (documented), prefer explicit script.

## Verification (second machine, not localhost on VM)

```bash
# From authorized laptop on Nutanix network/VPN:
curl -k https://<VM>:3000/healthz
curl -k https://<VM>:3000/api/v1/schema | jq .qdrantVersion
curl -k https://<VM>:3000/api/v1/datasets | jq length
# SSE streams through proxy without buffering (no 5s delays):
curl -k --no-buffer https://<VM>:3000/api/v1/runs/<id>/events
# Backend not directly reachable:
curl http://<VM>:8080/healthz  # should refuse (loopback only)
ss -ltnp | grep qbenc  # only 3000 on 0.0.0.0, 3001/8080 on 127.0.0.1
```

## Troubleshooting

- **Port in use:** `lsof -i :3000` or `ss -ltnp sport = :3000`; set `QBENCH_PUBLIC_PORT`.
- **Health fails:** check foreground terminal for backend logs (only backend visible); `docker info`; `df -h $QBENCH_DATA_DIR`; UI/proxy logs are suppressed by design.
- **CORS errors:** browser console Origin `https://<VM>:3000` must match `QBENCH_PUBLIC_ORIGIN` / `QBENCH_CORS_ORIGINS`; never `*` with `credentials:include`.
- **TLS browser warning:** self-signed pilot cert — `curl -k` works but browser warns; provision trusted cert with IP/DNS SAN.
- **NAI unavailable/invalid token:** UI shows `mode: live`, gateway unreachable, or `invalid_token`; check `QBENCH_LLM_API_BASE` and per-user `POST /api/v1/auth/session` (401/403 → re-enter NuToken). `QBENCH_LLM_ENABLED` is deprecated and ignored.
- **Firewall/NAT:** `start.vm.sh` cannot configure Prism/upstream; admin must allow `3000` inbound to VM.
- **Qdrant pull fails:** check registry, `docker pull qdrant/qdrant:v1.13.4`, disk space (`df -h`).

## Security notes

- Proxy `proxy_buffering off`, `proxy_read_timeout 3600s` for SSE; `Vary: Origin`, `Allow-Credentials: true`.
- Backend/UI never on public interface; `DOCKER_HOST` never TCP; Docker socket group only to `qbench`.
- Backend NAI diagnostics to terminal redact `Authorization`, `Cookie: qbench_session`, `X-NuToken`, tokens, and bound bodies; inbound `Origin` presence/value logged but never forwarded to NAI (verified contract does not require browser Origin).
- `healthz` never discloses credentials.

## Out of scope

- Supporting every Linux distro first release; PRD target is standard Nutanix VM image once exact version supplied.
- Prism networking, enterprise firewalls, NAT, DNS, cert, SSO provisioning automation.
- Remote benchmark workers; multi-VM/HA; durable NuToken storage or shared service token.
