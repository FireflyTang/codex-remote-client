#!/usr/bin/env bash
set -euo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
go_bin="${repo_dir}/.tools/go/bin/go"
tmp_dir="$(mktemp -d)"
fake_pid=""

cleanup() {
  if [[ -n "${fake_pid}" ]] && kill -0 "${fake_pid}" 2>/dev/null; then
    kill -TERM "${fake_pid}" 2>/dev/null || true
    wait "${fake_pid}" 2>/dev/null || true
  fi
  rm -rf "${tmp_dir}"
}
trap cleanup EXIT INT TERM

if [[ ! -x "${go_bin}" ]]; then
  make -C "${repo_dir}" tools
fi

mkdir -p "${repo_dir}/.tools/bin"
"${go_bin}" build -o "${repo_dir}/.tools/bin/codex-remote-fake-host" "${repo_dir}/testdata/fake_host"
"${go_bin}" build -o "${repo_dir}/.tools/bin/codex-remote-client" "${repo_dir}/cmd/codex-remote-client"

address_file="${tmp_dir}/address"
fake_log="${tmp_dir}/fake-host.log"
"${repo_dir}/.tools/bin/codex-remote-fake-host" \
  --listen 127.0.0.1:0 \
  --address-file "${address_file}" \
  >"${fake_log}" 2>&1 &
fake_pid=$!

for _ in $(seq 1 200); do
  if ! kill -0 "${fake_pid}" 2>/dev/null; then
    sed -n '1,240p' "${fake_log}" >&2
    exit 1
  fi
  [[ -s "${address_file}" ]] && break
  sleep 0.025
done
if [[ ! -s "${address_file}" ]]; then
  sed -n '1,240p' "${fake_log}" >&2
  echo "fake Host did not publish its address" >&2
  exit 1
fi

export CODEX_REMOTE_CLIENT_BLACKBOX_BIN="${repo_dir}/.tools/bin/codex-remote-client"
export CODEX_REMOTE_CLIENT_BLACKBOX_FAKE_BIN="${repo_dir}/.tools/bin/codex-remote-fake-host"
export CODEX_REMOTE_CLIENT_BLACKBOX_URL="$(tr -d '\r\n' < "${address_file}")"
export CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN="${CODEX_REMOTE_CLIENT_BLACKBOX_URL/ws:\/\//http://}"
export CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN="${CODEX_REMOTE_CLIENT_BLACKBOX_ADMIN%/connect}"
export CODEX_REMOTE_CLIENT_BLACKBOX_STATE="${tmp_dir}/client-state"

"${go_bin}" test -count=1 -v ./tests/blackbox
