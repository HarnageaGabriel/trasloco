#!/bin/sh
# One-command installer for trasloco release binaries (Linux and macOS).
#
#   curl -fsSL https://raw.githubusercontent.com/HarnageaGabriel/trasloco/main/scripts/install.sh | sh
#
# Set TRASLOCO_VERSION to pin a release and TRASLOCO_INSTALL_DIR to change the
# destination (default: $HOME/.local/bin). TRASLOCO_BASE_URL replaces the GitHub
# release download base and exists only for the test suite.
set -eu

repository=HarnageaGabriel/trasloco
binary=trasloco

fail() {
  printf 'install: %s\n' "$1" >&2
  exit 1
}

command -v curl >/dev/null 2>&1 || fail "curl is required"
command -v tar >/dev/null 2>&1 || fail "tar is required"

os=$(uname -s)
case "$os" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail "unsupported operating system: $os (use scripts/install.ps1 on Windows)" ;;
esac

arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) fail "unsupported architecture: $arch" ;;
esac

version=${TRASLOCO_VERSION:-}
if [ -z "$version" ]; then
  latest_url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' \
    "https://github.com/${repository}/releases/latest") \
    || fail "failed to resolve the latest release"
  version=${latest_url##*/}
fi
case "$version" in
  v*) ;;
  [0-9]*) version="v${version}" ;;
esac
case "$version" in
  v[0-9]*.[0-9]*.[0-9]*) ;;
  *) fail "invalid version: $version (expected vMAJOR.MINOR.PATCH)" ;;
esac
case "$version" in
  *[!0-9A-Za-z.+-]*) fail "invalid version: $version" ;;
esac
release_version=${version#v}

base_url=${TRASLOCO_BASE_URL:-https://github.com/${repository}/releases/download/${version}}
if [ -n "${TRASLOCO_BASE_URL:-}" ]; then
  printf 'warning: TRASLOCO_BASE_URL is a test-only override; verification trusts %s\n' "$base_url" >&2
fi
archive="trasloco_${release_version}_${os}_${arch}.tar.gz"
install_dir=${TRASLOCO_INSTALL_DIR:-${HOME}/.local/bin}

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/trasloco-install.XXXXXX") \
  || fail "failed to create a temporary directory"
trap 'rm -rf -- "$work_dir"' EXIT HUP INT TERM

fetch() {
  curl --fail --location --silent --show-error --retry 3 --output "$2" "$1" \
    || fail "failed to download $1"
}

fetch "${base_url}/${archive}" "${work_dir}/${archive}"
fetch "${base_url}/checksums.txt" "${work_dir}/checksums.txt"

if command -v cosign >/dev/null 2>&1; then
  fetch "${base_url}/checksums.txt.sigstore.json" "${work_dir}/checksums.txt.sigstore.json"
  cosign verify-blob \
    --bundle "${work_dir}/checksums.txt.sigstore.json" \
    --certificate-identity "https://github.com/${repository}/.github/workflows/release.yml@refs/tags/${version}" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    "${work_dir}/checksums.txt" \
    || fail "cosign signature verification failed for checksums.txt"
else
  printf 'warning: cosign not found; checksums.txt signature not verified (TLS only). Install cosign for full verification.\n' >&2
fi

expected=$(awk -v file="${archive}" '
  ($2 == file || $2 == "*" file) { count++; hash = $1 }
  END { if (count == 1) print hash; else exit 1 }
' "${work_dir}/checksums.txt") || fail "checksums.txt has no unique SHA-256 entry for ${archive}"
case "$expected" in
  *[!0-9a-fA-F]*) fail "checksums.txt has no unique SHA-256 entry for ${archive}" ;;
esac
[ "${#expected}" -eq 64 ] || fail "checksums.txt has no unique SHA-256 entry for ${archive}"

if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "${work_dir}/${archive}" | awk '{print $1}')
else
  command -v shasum >/dev/null 2>&1 || fail "sha256sum or shasum is required"
  actual=$(shasum -a 256 "${work_dir}/${archive}" | awk '{print $1}')
fi
[ "$(printf '%s' "$actual" | tr 'A-F' 'a-f')" = "$(printf '%s' "$expected" | tr 'A-F' 'a-f')" ] \
  || fail "SHA-256 verification failed for ${archive}"

mkdir -p "${work_dir}/extract"
tar -xzf "${work_dir}/${archive}" -C "${work_dir}/extract" \
  || fail "failed to extract ${archive}"
[ -f "${work_dir}/extract/${binary}" ] || fail "archive did not contain ${binary}"

mkdir -p "${install_dir}"
target="${install_dir}/${binary}"
tmp="${target}.tmp.$$"
cp "${work_dir}/extract/${binary}" "$tmp" || fail "failed to copy ${binary}"
chmod 0755 "$tmp"
mv -f "$tmp" "$target" || fail "failed to install ${binary} to ${install_dir}"

printf 'Installed %s %s to %s\n' "$binary" "$version" "$target"
case ":${PATH}:" in
  *":${install_dir}:"*) ;;
  *)
    # The literal $PATH is part of the hint shown to the user.
    # shellcheck disable=SC2016
    printf 'Add %s to PATH, for example:\n  export PATH="%s:$PATH"\n' "$install_dir" "$install_dir"
    ;;
esac
