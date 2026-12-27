#!/usr/bin/env bash
# Build, package, audit, and stage every Nimote Connect CLI release artifact.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
release_dir="${1:-${NIMOTE_RELEASE_DIR:-$repo_root/dist/release}}"
host_module="https://github.com/mobiledevloperlab/nimotehost.git"
host_revision="$(tr -d '\r\n' < "$repo_root/config/host-source-revision.txt")"
version="$(tr -d '\r\n' < "$repo_root/internal/buildinfo/release-version.txt")"

if [[ ! "$host_revision" =~ ^[0-9a-f]{40}$ ]]; then
  echo "Invalid Host source revision: $host_revision" >&2
  exit 2
fi
if [[ ! "$version" =~ ^[0-9][A-Za-z0-9._-]*$ ]]; then
  echo "Invalid release version: $version" >&2
  exit 2
fi

host_source="$(mktemp -d "${TMPDIR:-/tmp}/nimotehost-release-source.XXXXXX")"
package_dir="$(mktemp -d "${TMPDIR:-/tmp}/nimote-connect-release-packages.XXXXXX")"
cleanup() {
  rm -rf "$host_source" "$package_dir"
}
trap cleanup EXIT

git -C "$host_source" init -q
git -C "$host_source" fetch -q "$host_module" "$host_revision:refs/heads/release-source"
actual_revision="$(git -C "$host_source" rev-parse refs/heads/release-source)"
if [[ "$actual_revision" != "$host_revision" ]]; then
  echo "Fetched Host revision does not match the configured lock." >&2
  exit 1
fi

cd "$repo_root"
NIMOTE_DERP_CONFIG="${NIMOTE_DERP_CONFIG:-$repo_root/config/derp-release.json}" \
  ./scripts/build.sh all --production-derp --version "$version"

for platform in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64 windows-amd64 windows-arm64; do
  os="${platform%-*}"
  arch="${platform#*-}"
  suffix=""
  if [[ "$os" == windows ]]; then suffix=.exe; fi
  ./scripts/package-user-bundle.sh \
    --host-source "$host_source" \
    --binary "dist/$platform/nimote-connect-$platform$suffix" \
    --version "$version" \
    --os "$os" \
    --arch "$arch" \
    --cli-only \
    --output-dir "$package_dir"
done

shopt -s nullglob
archives=("$package_dir"/nimote-connect-*.tar.gz "$package_dir"/nimote-connect-*.zip)
shopt -u nullglob
if [[ "${#archives[@]}" -ne 6 ]]; then
  echo "Expected six CLI release archives, found ${#archives[@]}." >&2
  exit 1
fi
python3 ./scripts/audit-release.py --require-connect-license "${archives[@]}"

mkdir -p "$release_dir"
find "$package_dir" -maxdepth 1 -type f \( -name 'nimote-connect-*.tar.gz' -o -name 'nimote-connect-*.tar.gz.sha256' -o -name 'nimote-connect-*.zip' -o -name 'nimote-connect-*.zip.sha256' \) \
  -exec cp -p {} "$release_dir/" \;

printf 'Staged release archives in %s:\n' "$release_dir"
find "$release_dir" -maxdepth 1 -type f \( -name "nimote-connect-$version-*.tar.gz" -o -name "nimote-connect-$version-*.tar.gz.sha256" -o -name "nimote-connect-$version-*.zip" -o -name "nimote-connect-$version-*.zip.sha256" \) -print | sort
