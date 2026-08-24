#!/usr/bin/env bash
set -euo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
go_bin="${GO_BIN:-${repo_dir}/.tools/go/bin/go}"
if [[ ! -x "${go_bin}" ]]; then
  echo "Go toolchain not found at ${go_bin}; run 'make tools' first" >&2
  exit 1
fi

go_root="$(${go_bin} env GOROOT)"
wasm_exec="${go_root}/lib/wasm/wasm_exec.js"
if [[ ! -f "${wasm_exec}" ]]; then
  echo "wasm_exec.js not found for $(${go_bin} version)" >&2
  exit 1
fi

mkdir -p "${repo_dir}/web/public"
cp "${wasm_exec}" "${repo_dir}/web/public/wasm_exec.js"
GO_BIN="${go_bin}" "${repo_dir}/scripts/tailscale-wasm-patch.sh" build \
  "${repo_dir}/web/public/codex-remote-tailnet.wasm" \
  "${repo_dir}/cmd/codex-remote-web-wasm"
echo "Built web/public/codex-remote-tailnet.wasm"
