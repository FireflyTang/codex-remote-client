#!/usr/bin/env bash
set -euo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
go_bin="${GO_BIN:-${repo_dir}/.tools/go/bin/go}"
action="${1:-}"

if [[ ! -x "${go_bin}" ]]; then
  echo "Go toolchain not found at ${go_bin}; run 'make tools' first" >&2
  exit 1
fi
if [[ "${action}" != "build" && "${action}" != "check" ]]; then
  echo "usage: $0 build <output> <package> | check" >&2
  exit 2
fi

read -r module_version module_dir < <("${go_bin}" list -m -f '{{.Version}} {{.Dir}}' tailscale.com)
if [[ "${module_version}" != "v1.102.3" ]]; then
  echo "unexpected tailscale.com version ${module_version}; want v1.102.3" >&2
  exit 1
fi

source_file="${module_dir}/net/netcheck/netcheck.go"
source_sha256="$(sha256sum "${source_file}" | awk '{print $1}')"
expected_source_sha256="0ad91fd8d8367ce291d7cb04f0ec98f688bd7f809cf402de1e39498355f87689"
if [[ "${source_sha256}" != "${expected_source_sha256}" ]]; then
  echo "tailscale.com ${module_version} netcheck source hash mismatch: ${source_sha256}" >&2
  exit 1
fi

work_dir="$(mktemp -d)"
trap 'rm -rf "${work_dir}"' EXIT
patched_module="${work_dir}/tailscale"
cp -a "${module_dir}" "${patched_module}"
chmod -R u+w "${patched_module}"
patch --batch --forward --fuzz=0 --directory="${patched_module}" --strip=1 \
  < "${repo_dir}/patches/tailscale-v1.102.3-netcheck-derp-port.patch"

patched_source_sha256="$(sha256sum "${patched_module}/net/netcheck/netcheck.go" | awk '{print $1}')"
expected_patched_sha256="7f72c3d0f673aa12054018a228bd5fdb3c89a105f5465e612171ffa87f45279f"
if [[ "${patched_source_sha256}" != "${expected_patched_sha256}" ]]; then
  echo "patched netcheck source hash mismatch: ${patched_source_sha256}" >&2
  exit 1
fi

mod_file="${work_dir}/codex-remote.mod"
sum_file="${work_dir}/codex-remote.sum"
cp "${repo_dir}/go.mod" "${mod_file}"
cp "${repo_dir}/go.sum" "${sum_file}"
printf '\nreplace tailscale.com => %s\n' "${patched_module}" >> "${mod_file}"

if [[ "${action}" == "build" ]]; then
  if [[ "$#" != 3 ]]; then
    echo "usage: $0 build <output> <package>" >&2
    exit 2
  fi
  GOOS=js GOARCH=wasm "${go_bin}" build -modfile="${mod_file}" -trimpath -o "$2" "$3"
  exit
fi

cp "${repo_dir}/patches/tests/netcheck_derp_port_test.go.txt" \
  "${patched_module}/net/netcheck/codex_remote_derp_port_test.go"
cp "${repo_dir}/patches/tests/derphttp_derp_port_test.go.txt" \
  "${patched_module}/derp/derphttp/codex_remote_derp_port_test.go"
"${go_bin}" test -modfile="${mod_file}" \
  tailscale.com/net/netcheck tailscale.com/derp/derphttp \
  -run '^TestCodexRemote(DERPProbeURL|WebSocketURL)HonorsPort$' -count=1
