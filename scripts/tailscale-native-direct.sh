#!/usr/bin/env bash
set -euo pipefail

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
go_bin="${GO_BIN:-${repo_dir}/.tools/go/bin/go}"
action="${1:-}"

if [[ ! -x "${go_bin}" ]]; then
  echo "Go toolchain not found at ${go_bin}; run 'make tools' first" >&2
  exit 1
fi
go_bin="$(cd "$(dirname "${go_bin}")" && pwd)/$(basename "${go_bin}")"
if [[ "${action}" != "build" && "${action}" != "test" && "${action}" != "vet" ]]; then
  echo "usage: $0 build <output> <package> | test [go-test-args...] | vet [go-vet-args...]" >&2
  exit 2
fi

read -r module_version module_dir < <("${go_bin}" list -m -f '{{.Version}} {{.Dir}}' tailscale.com)
if [[ "${module_version}" != "v1.102.3" ]]; then
  echo "unexpected tailscale.com version ${module_version}; want v1.102.3" >&2
  exit 1
fi

source_file="${module_dir}/net/netutil/netutil.go"
source_sha256="$(sha256sum "${source_file}" | awk '{print $1}')"
expected_source_sha256="38141b4a9c8acf603d94a32544b4b18924329706133d6de4e4196b0a25cafe95"
if [[ "${source_sha256}" != "${expected_source_sha256}" ]]; then
  echo "tailscale.com ${module_version} netutil source hash mismatch: ${source_sha256}" >&2
  exit 1
fi

work_dir="$(mktemp -d)"
trap 'rm -rf "${work_dir}"' EXIT
main_module="${work_dir}/main"
patched_module="${main_module}/tailscale"
mkdir -p "${main_module}/tests"
cp "${repo_dir}/go.mod" "${main_module}/go.mod"
cp "${repo_dir}/go.sum" "${main_module}/go.sum"
cp -a "${repo_dir}/cmd" "${repo_dir}/internal" \
  "${repo_dir}/testdata" "${main_module}/"
cp -a "${repo_dir}/tests/blackbox" "${main_module}/tests/"
cp -a "${module_dir}" "${patched_module}"
chmod -R u+w "${patched_module}"
patch --batch --forward --fuzz=0 --directory="${patched_module}" --strip=1 \
  < "${repo_dir}/patches/tailscale-v1.102.3-native-direct.patch"

patched_source_sha256="$(sha256sum "${patched_module}/net/netutil/netutil.go" | awk '{print $1}')"
expected_patched_sha256="fb84d772fc3c5ca057a7fdc8ebeb2ee8d9b139b1ff4fc162024ed7e224e19034"
if [[ "${patched_source_sha256}" != "${expected_patched_sha256}" ]]; then
  echo "patched netutil source hash mismatch: ${patched_source_sha256}" >&2
  exit 1
fi

printf '\nreplace tailscale.com => ./tailscale\n' >> "${main_module}/go.mod"

normalize_args=()
for arg in "${@:2}"; do
  if [[ "${arg}" == "${repo_dir}/"* ]]; then
    normalize_args+=(".${arg#"${repo_dir}"}")
  else
    normalize_args+=("${arg}")
  fi
done

case "${action}" in
  build)
    if [[ "$#" != 3 ]]; then
      echo "usage: $0 build <output> <package>" >&2
      exit 2
    fi
    output="$2"
    if [[ "${output}" != /* ]]; then
      output="${repo_dir}/${output}"
    fi
    (cd "${main_module}" && "${go_bin}" build -tags=ts_omit_useproxy -trimpath -o "${output}" "${normalize_args[1]}")
    ;;
  test)
    (cd "${main_module}" && "${go_bin}" test -tags=ts_omit_useproxy "${normalize_args[@]}")
    cp "${repo_dir}/patches/tests/controlclient_direct_proxy_test.go.txt" \
      "${patched_module}/control/controlclient/codex_remote_direct_proxy_test.go"
    (
      export CODEX_REMOTE_CONTROL_PROXY_HELPER=1
      export HTTP_PROXY=http://127.0.0.1:18080
      export HTTPS_PROXY=http://127.0.0.1:18443
      export NO_PROXY= no_proxy= REQUEST_METHOD=
      cd "${main_module}"
      "${go_bin}" test -tags=ts_omit_useproxy tailscale.com/control/controlclient \
        -run '^TestCodexRemoteControlTransportIgnoresStandardProxy$' -count=1
    )
    ;;
  vet)
    (cd "${main_module}" && "${go_bin}" vet -tags=ts_omit_useproxy "${normalize_args[@]}")
    ;;
esac
