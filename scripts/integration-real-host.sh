#!/usr/bin/env bash
set -euo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
mode="${1:-smoke}"
case "${mode}" in
  smoke) ;;
  full) export CODEX_REMOTE_INTEGRATION_FULL=1 ;;
  *) echo "usage: $0 [smoke|full]" >&2; exit 2 ;;
esac

make -C "${repo_dir}" build
export CODEX_REMOTE_INTEGRATION=1
export CODEX_REMOTE_INTEGRATION_HOST="${CODEX_REMOTE_INTEGRATION_HOST:-codex-remote-linux:80}"
export CODEX_REMOTE_INTEGRATION_CLIENT_BIN="${repo_dir}/.tools/bin/codex-remote-client"
echo "Real Host integration (${mode}): ${CODEX_REMOTE_INTEGRATION_HOST}"
echo "Evidence: ${repo_dir}/.work/integration/run-*"
"${repo_dir}/.tools/go/bin/go" test -count=1 -v ./tests/integration -run '^TestRealHost'
