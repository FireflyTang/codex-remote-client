#!/usr/bin/env bash
set -euo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
go_bin="${GO_BIN:-${repo_dir}/.tools/go/bin/go}"
if [[ ! -x "${go_bin}" ]]; then
  echo "Go toolchain not found at ${go_bin}; run 'make tools' first" >&2
  exit 1
fi

GO_BIN="${go_bin}" "${repo_dir}/scripts/tailscale-wasm-patch.sh" check
echo "Verified patched netcheck probe and browser DERP WebSocket URLs honor non-default DERPPort"
