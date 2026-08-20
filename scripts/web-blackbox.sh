#!/usr/bin/env bash
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
run_dir=$(mktemp -d "${TMPDIR:-/tmp}/codex-remote-web-blackbox.XXXXXX")
trap 'rm -rf -- "$run_dir"' EXIT

cd "$repo_root/web"
npm ci
npm run build

cd "$repo_root/tests/web_blackbox"
npm ci --ignore-scripts

"$repo_root/.tools/go/bin/go" test "$repo_root/testdata/web_fake_host"
"$repo_root/.tools/go/bin/go" build -o "$run_dir/web-fake-host" "$repo_root/testdata/web_fake_host"
export WEB_FAKE_HOST_BIN="$run_dir/web-fake-host"

if [[ -z "${WEB_BLACKBOX_CHROMIUM:-}" ]]; then
  chromium=$(find "${HOME}/.cache/ms-playwright" -path '*/chrome-linux64/chrome' -type f 2>/dev/null | sort | tail -n 1 || true)
  if [[ -n "$chromium" ]]; then
    export WEB_BLACKBOX_CHROMIUM="$chromium"
  fi
fi

npx playwright test "$@"
