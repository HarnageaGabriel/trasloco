#!/usr/bin/env bash
# Exercises scripts/install.sh against a fake release directory served through
# the test-only TRASLOCO_BASE_URL override. No network access is required.
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
test_root=$(mktemp -d "${TMPDIR:-/tmp}/trasloco-install-test.XXXXXX")
trap 'rm -rf -- "${test_root}"' EXIT

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) echo "scripts/install_test.sh: SKIP (unsupported OS)"; exit 0 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "scripts/install_test.sh: SKIP (unsupported architecture)"; exit 0 ;;
esac

version=9.9.9
archive="trasloco_${version}_${os}_${arch}.tar.gz"

make_release() {
  local dir=$1 hash
  mkdir -p "${dir}/pkg"
  printf '#!/bin/sh\necho "trasloco fake %s"\n' "${version}" > "${dir}/pkg/trasloco"
  chmod +x "${dir}/pkg/trasloco"
  (cd "${dir}/pkg" && tar -czf "${dir}/${archive}" trasloco)
  if command -v sha256sum >/dev/null 2>&1; then
    hash=$(sha256sum "${dir}/${archive}" | awk '{print $1}')
  else
    hash=$(shasum -a 256 "${dir}/${archive}" | awk '{print $1}')
  fi
  printf '%s  %s\n' "${hash}" "${archive}" > "${dir}/checksums.txt"
}

release_dir=${test_root}/release
make_release "${release_dir}"
install_dir=${test_root}/bin

TRASLOCO_VERSION="v${version}" \
TRASLOCO_BASE_URL="file://${release_dir}" \
TRASLOCO_INSTALL_DIR="${install_dir}" \
sh "${repo_root}/scripts/install.sh"

[ -x "${install_dir}/trasloco" ]
[ "$("${install_dir}/trasloco")" = "trasloco fake ${version}" ]

# A mismatched checksum aborts and leaves no binary behind.
bad_dir=${test_root}/bad
make_release "${bad_dir}"
printf '%064d  %s\n' 0 "${archive}" > "${bad_dir}/checksums.txt"
bad_install=${test_root}/bad-bin
if TRASLOCO_VERSION="v${version}" \
  TRASLOCO_BASE_URL="file://${bad_dir}" \
  TRASLOCO_INSTALL_DIR="${bad_install}" \
  sh "${repo_root}/scripts/install.sh" >/dev/null 2>&1; then
  echo "install.sh accepted a mismatched checksum" >&2
  exit 1
fi
[ ! -e "${bad_install}/trasloco" ]

# Checksums that do not name exactly one correct entry abort without installing.
expect_abort() {
  local name=$1 dir=$2 bin=$3
  if TRASLOCO_VERSION="v${version}" \
    TRASLOCO_BASE_URL="file://${dir}" \
    TRASLOCO_INSTALL_DIR="${bin}" \
    sh "${repo_root}/scripts/install.sh" >/dev/null 2>&1; then
    echo "install.sh accepted ${name}" >&2
    exit 1
  fi
  [ ! -e "${bin}/trasloco" ]
}

missing_dir=${test_root}/missing
make_release "${missing_dir}"
printf '%064d  %s\n' 0 "trasloco_other.tar.gz" > "${missing_dir}/checksums.txt"
expect_abort "checksums.txt without an entry for ${archive}" "${missing_dir}" "${test_root}/missing-bin"

dup_dir=${test_root}/dup
make_release "${dup_dir}"
line=$(cat "${dup_dir}/checksums.txt")
printf '%s\n%s\n' "${line}" "${line}" > "${dup_dir}/checksums.txt"
expect_abort "checksums.txt with a duplicate entry for ${archive}" "${dup_dir}" "${test_root}/dup-bin"

empty_dir=${test_root}/empty
make_release "${empty_dir}"
: > "${empty_dir}/checksums.txt"
expect_abort "an empty checksums.txt" "${empty_dir}" "${test_root}/empty-bin"

echo "scripts/install_test.sh: PASS"
