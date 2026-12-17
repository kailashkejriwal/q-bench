# VM Approved Runtime Sources — Nutanix VM Image

This file is the **blocker document** for `start.vm.sh` runtime installs. It lists the exact Nutanix-approved sources and supported versions derived from repository requirements and verified VM guidance. **No URLs are invented here** — if a value is `TBD`, the VM admin must supply it; `start.vm.sh` will stop with an actionable blocker instead of guessing.

## Required versions (from repo)

These are read directly from the checked-out repository at startup; they are not hardcoded elsewhere:

- **Node:** `>=18.17.0` required (Next `16.5.2` peer), `>=20.9.0` recommended. Verified via `package.json` `dependencies.next` and `start.vm.sh:REPO_NODE_MIN/RECOMMENDED`.
- **npm:** `>=8.0.0` bundled with Node.
- **Go:** `>=1.26.4` from `backend/go.mod:1` (`go 1.26.4`). Minor/patch must meet or exceed that.

If the installed runtime is missing or older than the required minimum, `start.vm.sh` checks for a Nutanix-approved installer source before doing anything privileged. If none is configured, it exits with the exact blocker and safe next step.

## OS compatibility — tested images; others are untested warnings, not blockers

`start.vm.sh` detects and reports the Linux distribution/version/arch (`/etc/os-release` + `uname -m`) but **does not hard-fail on unlisted images**. Unlisted images — including Rocky Linux 8.10 x86_64 — are treated as **untested warnings**, not automatic blockers. The script continues when the actual requirements pass: supported architecture/libc and required commands, Node and Go versions, Docker access, disk/temp space, and other runtime capabilities. It fails **only for a demonstrated incompatibility or a missing mandatory prerequisite**, with a specific remediation. It never installs or replaces Linux.

The table below lists the **tested** Nutanix VM images (validated in this repo); other Linux distributions/versions are allowed as untested if their capabilities pass the checks:

| Image ID (provisioning reference) | OS ID | VERSION_ID | Arch | Package manager | Service manager | Status |
|---|---|---|---|---|---|---|
| `nutanix-rocky-9.4-x86_64-2026.2` | `rocky` | `9.4` | `x86_64` | `dnf` (Rocky/RHEL) | `systemd` | **Tested — recommended Nutanix VM image** |
| `nutanix-rhel-9.4-x86_64-2026.2` | `rhel` | `9.4` | `x86_64` | `dnf` | `systemd` | **Tested — recommended Nutanix VM image** |
| *(example untested)* `rocky 8.10` | `rocky` | `8.10` | `x86_64` | `dnf` | `systemd` | **Untested — proceeds with warning when capabilities pass (glibc 2.28 ok; requires same tool/package-source checks)** |

If the host is untested, `start.vm.sh` prints `warning: ... not in the tested list ... treating as untested, proceeding because runtime capabilities will be validated` and continues to capability checks. A failure later (e.g., missing `docker`, outdated `node`, incompatible `glibc`) still stops with an actionable remediation, but OS name alone does not. For macOS, use `start.local.sh` instead.

> **Note:** Values marked `TBD` below refer only to the **runtime/package sources** that need Nutanix approval; the OS allowlist itself is no longer mandatory. `start.vm.sh` will report a blocker only if a trusted package source is missing, not because the OS is unlisted.

## Approved installer sources (to be supplied by Nutanix infra)

Set these as **local file paths or Nutanix-internal artifactory locations** that are already approved. Do not pipe arbitrary `curl | bash` URLs; `start.vm.sh` never adds unapproved apt/yum repositories or replaces system runtimes. Never invent an installer URL.

| Env var | Meaning | Example (do not use unless approved) | Required |
|---|---|---|---|
| `QBENCH_APPROVED_NODE_INSTALLER` | Path to approved Node tarball/bundle for `>=20.9.0` (e.g., `node-v20.11.0-linux-x64.tar.xz` on internal artifactory or `/data/installers/...`) | `TBD — provide Nutanix-approved Node 20.x tarball path on this image` | Yes, if Node missing/outdated |
| `QBENCH_APPROVED_GO_INSTALLER` | Path to approved Go tarball/bundle for `>=1.26.4` | `TBD — provide Nutanix-approved Go 1.26.x tarball path on this image` | Yes, if Go missing/outdated |
| `QBENCH_APPROVED_IMAGE_ID` *(legacy advisory, optional)* | Former image-ID allowlist override; now advisory only — `start.vm.sh` no longer blocks on unlisted OS. Use for reporting if needed. | `unset — e.g., nutanix-rocky-9.4-x86_64-2026.2 legacy; not required` | No — legacy, not enforced |
| `QBENCH_APPROVED_OS_ALLOWLIST` *(legacy advisory, optional)* | Former `rocky:9.4,rhel:9.4` distro allowlist; now advisory only — unlisted images proceed with warning when capabilities pass. | `unset — legacy; not required` | No — legacy, not enforced |
| `QBENCH_APPROVED_BREW_INSTALLER` | Path to approved Linuxbrew bootstrap tarball/script on Nutanix-internal source (e.g., `/data/installers/brew-install.sh` from approved mirror) | `TBD — provide Nutanix-approved Linuxbrew installer path; if unset and brew missing, script stops` | Yes, if Linuxbrew missing |
| `QBENCH_APPROVED_BREW_TAP` | Approved Homebrew tap for Node/Go formulae (e.g., `nutanix/approved`) | `TBD — if unset, script uses internal artifact tarballs only` | No |
| `QBENCH_APPROVED_DNF_REPO` | Approved Rocky/RHEL DNF repository name/URL for host prerequisites (e.g., `nutanix-approved-base`) — used only when a host prerequisite is actually missing; OS name alone does not trigger DNF. | `TBD — if unset, script stops before host dnf install` | Yes, only when host package missing and `dnf` applicable |

## Linuxbrew prefix and host packages

- **Preferred prefix:** `/data/linuxbrew` (if not already configured, `start.vm.sh` prefers `/data` for `HOMEBREW_PREFIX`, `HOMEBREW_CACHE`, npm `NPM_CONFIG_CACHE`, Go `GOCACHE`/`GOMODCACHE`, `TMPDIR`). Existing prefixes at `/home/linuxbrew/.linuxbrew` or `$HOMEBREW_PREFIX` are reused.
- **Host prerequisites:** only installed automatically via `dnf` on Rocky/RHEL **and** only if `QBENCH_APPROVED_DNF_REPO` is set and the caller has minimum privilege (`sudo` with that repo). Otherwise the script stops and prints the exact `sudo dnf install --enablerepo=<approved-repo> <pkg>` command to run manually.

Until these are supplied, `start.vm.sh --install` will refuse to install and `start.vm.sh --dry-run` will report the blocker:

```
error: node is missing (required >= 20.9.0, recommended 20.9.0).
Blocker: no Nutanix-approved installer source is configured for node (QBENCH_APPROVED_NODE_INSTALLER is unset).
...
Safe next step:
  1) Ask Nutanix infra for the approved node installer/source for 20.9.0 (internal artifactory, not public internet).
  2) Set QBENCH_APPROVED_NODE_INSTALLER=/path/or/url/to/approved-installer and re-run with --install
...
```

## Installation behavior (when approved source is provided)

- Installs go to a **separate, configurable location** without touching system runtimes:
  - `QBENCH_RUNTIME_DIR` (default `/data/qbench-runtimes`, fallback `/var/lib/qbench/runtimes` if `/data` absent). Prefer `/data` so `/` pressure does not break builds.
  - The install path is prepended to `PATH` for the current run only; no `/usr/bin` replacement, no added apt sources.
- Only `QBENCH_APPROVED_*` values that point to an existing local file (or an approved internal host explicitly allowlisted here once supplied) are accepted. Arbitrary public URLs are rejected.
- Every privileged action requires an explicit `--install` flag; without it, the script only checks and reports.
- Git is never run via `sudo`; `start.vm.sh` preserves `SSH_AUTH_SOCK`/`HOME` and runs Git as `$SUDO_USER` if invoked via `sudo`, with `timeout 15s` and actionable auth/network diagnostics.

## What the app never does

The app **never** configures Prism, firewall rules, NAT/port forwarding, SSH tunnels, or proxy settings. Those are admin responsibilities; `start.vm.sh` only provides `Diagnostics:` output (e.g., `ss -ltn`, `curl` timeouts, firewall allow guidance) and `docs/VM_DEPLOYMENT.md` instructions.

## Supplying the approved source

1. Obtain the Nutanix-approved tarball/file for the required version from Nutanix infra/artifactory (not invented public URL).
2. Place it on the VM, e.g., `/data/installers/node-v20.11.0-linux-x64.tar.xz` with `chmod 644`.
3. Export the env var before running:
   ```bash
   export QBENCH_APPROVED_NODE_INSTALLER=/data/installers/node-v20.11.0-linux-x64.tar.xz
   export QBENCH_APPROVED_GO_INSTALLER=/data/installers/go1.26.4.linux-amd64.tar.gz
   ./start.vm.sh --install --dry-run   # verify blocker cleared
   ./start.vm.sh --install              # installs into /data/qbench-runtimes and continues
   ```
4. For OS image: no allowlist update needed — `start.vm.sh` now validates by **capability** (arch/libc, Node/Go/Docker, disk/temp). Document the new tested image here when validated; untested images like Rocky 8.10 continue with a warning and are not blocked by OS name. Never invent an image ID, and never install/replace Linux via this script.

## Updating required versions

When repository requirements change (e.g., `backend/go.mod` bumps Go, Next bumps Node), the required versions are automatically derived at startup from those files. Update this doc to reflect the new approved installer that matches the new version, but never invent a URL — get the new approved artifact from Nutanix infra.

## References

- `start.vm.sh:20` — derivation of `REPO_GO_MIN`, `REPO_NODE_MIN/RECOMMENDED`
- `start.vm.sh:verify_or_install_runtime` — approved-source guard, `--install` gating, separate `QBENCH_RUNTIME_DIR`
- `docs/VM_DEPLOYMENT.md` — overall VM prerequisites and one-command flow (network/firewall/TLS remain manual)
