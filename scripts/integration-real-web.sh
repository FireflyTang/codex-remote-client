#!/usr/bin/env bash
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

cd "$repo_root/web"
npm ci
npm run build

cd "$repo_root/tests/web_integration"
npm ci --ignore-scripts

if [[ -z "${CODEX_REMOTE_INTEGRATION_CHROMIUM:-}" ]]; then
  chromium=$(find "$HOME/.cache/ms-playwright" -path '*/chrome-linux64/chrome' -type f 2>/dev/null | sort | tail -n 1 || true)
  if [[ -n "$chromium" ]]; then export CODEX_REMOTE_INTEGRATION_CHROMIUM="$chromium"; fi
fi

# The default suite only lists/observes a caller-supplied Codex.  Set
# CODEX_REMOTE_INTEGRATION_FULL=1 only for tests that intentionally mutate it.
exec npx playwright test "$@"
