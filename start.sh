#!/usr/bin/env bash
# Compatibility wrapper — documents which mode it invokes and preserves local workflows.
# On macOS (Darwin) it runs the local dev mode (next dev, localhost URLs).
# On Linux it suggests the VM production mode (next build/start, https://<VM>:3000 via proxy).
# Prefer calling ./start.local.sh (Mac) or ./start.vm.sh (Nutanix VM) directly.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OS="$(uname -s)"
if [[ "$OS" == "Darwin" ]]; then
  echo "start.sh wrapper: detected macOS — invoking ./start.local.sh (next dev, localhost). For VM production, use ./start.vm.sh on the approved Nutanix Linux VM." >&2
  exec "$ROOT/start.local.sh" "$@"
elif [[ "$OS" == "Linux" ]]; then
  echo "start.sh wrapper: detected Linux — invoking ./start.vm.sh (production build, https://<VM>:3000 proxy). For local dev, use ./start.local.sh explicitly; see docs/VM_DEPLOYMENT.md." >&2
  exec "$ROOT/start.vm.sh" "$@"
else
  echo "start.sh wrapper: unknown OS $OS — defaulting to ./start.local.sh. Use ./start.local.sh (dev) or ./start.vm.sh (VM) explicitly." >&2
  exec "$ROOT/start.local.sh" "$@"
fi
