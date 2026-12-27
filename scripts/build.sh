#!/usr/bin/env bash
# Build the Nimote Connect and commercial Host CLIs.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: ./scripts/build.sh [all] [options]

Builds nimote-connect-<os>-<arch> and nimotehost-<os>-<arch> under dist/<os>-<arch>
by default. Windows executables end in .exe. Uses config/control-plane-url.txt
unless overridden. This config is
a public endpoint, not a secret; availability is verified during deployment.
Use all to build macOS, Linux, and Windows for both amd64 and arm64.
The all command cannot be combined with --os, --arch, or --output.
macOS release targets require Garble v0.18.0 on the build machine.

Options:
  --control-plane-url URL  Use a custom HTTPS control plane without production DERP pins.
  --production-derp       Require the shared DERP config (default: sibling nimote-relay-infra/derp.production.json).
  --development            Explicitly build without an embedded URL (not packageable).
  --debug-symbols          Use an unobfuscated build with symbols for troubleshooting.
  --version VERSION        Embedded version (default: current release version with -dev).
  --os OS                  Target operating system (default: current platform).
  --arch ARCH              Target architecture: amd64 (x86-64) or arm64.
  --output PATH            Override the Connect binary path. Host goes in the same directory.
  -h, --help               Show this help.

Examples:
  ./scripts/build.sh
  ./scripts/build.sh all --version "$(cat internal/buildinfo/release-version.txt)"
  ./scripts/build.sh --control-plane-url https://example.com/nimoteConnect
  ./scripts/build.sh --os darwin --arch arm64 \
    --control-plane-url https://example.com/nimoteConnect
EOF
}

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
all_targets=false
if [[ "${1:-}" == all ]]; then
  all_targets=true
  shift
fi
target_os="$(go env GOOS)"
target_arch="$(go env GOARCH)"
output=""
control_plane_url="$(cat "$repo_root/config/control-plane-url.txt")"
version="$(tr -d '\r\n' < "$repo_root/internal/buildinfo/release-version.txt")-dev"
development=false
debug_symbols=false
url_override=false
production_derp=false
target_override=false

while (($# > 0)); do
  case "$1" in
    --development) development=true; shift ;;
    --production-derp) production_derp=true; shift ;;
    --debug-symbols) debug_symbols=true; shift ;;
    --version)
      (($# >= 2)) || { echo "--version requires a value" >&2; exit 2; }
      version="$2"; shift 2 ;;
    --control-plane-url)
      (($# >= 2)) || { echo "--control-plane-url requires a value" >&2; exit 2; }
      control_plane_url="$2"
      url_override=true
      shift 2
      ;;
    --os)
      (($# >= 2)) || { echo "--os requires a value" >&2; exit 2; }
      target_override=true
      target_os="$2"
      shift 2
      ;;
    --arch)
      (($# >= 2)) || { echo "--arch requires a value" >&2; exit 2; }
      target_override=true
      target_arch="$2"
      shift 2
      ;;
    --output)
      (($# >= 2)) || { echo "--output requires a value" >&2; exit 2; }
      target_override=true
      output="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ ! "$version" =~ ^[0-9][A-Za-z0-9._-]*$ ]]; then
  echo "Invalid version" >&2; exit 2
fi
if { "$development" && "$url_override"; } ||
   { "$production_derp" && { "$development" || "$url_override"; }; }; then
  echo "--development, --control-plane-url and --production-derp are mutually exclusive" >&2
  exit 2
fi

if "$all_targets"; then
  if "$target_override"; then
    echo "all cannot be combined with --os, --arch, or --output." >&2
    exit 2
  fi

  build_options=(--version "$version")
  if "$development"; then build_options+=(--development); fi
  if "$debug_symbols"; then build_options+=(--debug-symbols); fi
  if "$url_override"; then build_options+=(--control-plane-url "$control_plane_url"); fi
  if "$production_derp"; then build_options+=(--production-derp); fi

  failed=false
  for os in darwin linux windows; do
    "$BASH" "$repo_root/scripts/build.sh" --os "$os" --arch amd64 "${build_options[@]}" &
    amd64_job=$!
    "$BASH" "$repo_root/scripts/build.sh" --os "$os" --arch arm64 "${build_options[@]}" &
    arm64_job=$!
    if ! wait "$amd64_job"; then echo "Build failed for $os-amd64." >&2; failed=true; fi
    if ! wait "$arm64_job"; then echo "Build failed for $os-arm64." >&2; failed=true; fi
  done
  if "$failed"; then exit 1; fi
  exit 0
fi

derp_ldflags=""
derp_config="${NIMOTE_DERP_CONFIG:-$repo_root/../nimote-relay-infra/derp.production.json}"
if "$development"; then
  control_plane_url=""
elif ! "$url_override" && { "$production_derp" || [[ -n "${NIMOTE_DERP_CONFIG:-}" || -e "$derp_config" ]]; }; then
  pins="$(cd "$repo_root" && go run ./tools/release --derp-config "$derp_config")"
  IFS=$'\t' read -r control_plane_url release_url release_key <<< "$pins"
  package=github.com/mobiledevloperlab/nimote-connect/internal/tailcattransport
  derp_ldflags=" -X $package.releaseURL=$release_url -X $package.releaseKey=$release_key -X $package.releasePlane=$control_plane_url"
else
  (cd "$repo_root" && go run ./tools/release --url "$control_plane_url")
fi

case "$target_os" in
  darwin|linux|windows) ;;
  *)
    echo "unsupported target OS: $target_os (supported: darwin, linux, windows)" >&2
    exit 2
    ;;
esac

case "$target_arch" in
  amd64|x86_64|x64) target_arch="amd64" ;;
  arm64|aarch64) target_arch="arm64" ;;
  *)
    echo "unsupported target architecture: $target_arch (supported: amd64, arm64)" >&2
    exit 2
    ;;
esac

suffix=""
if [[ "$target_os" == windows ]]; then suffix=".exe"; fi
platform="$target_os-$target_arch"
if [[ "$output" == [[:alpha:]]:* ]]; then output="${output//\\//}"; fi
if [[ -z "$output" ]]; then
  output="$repo_root/dist/$platform/nimote-connect-$platform$suffix"
elif [[ "$output" != /* && "$output" != [[:alpha:]]:/* ]]; then
  output="$repo_root/$output"
fi

host_path="$(dirname "$output")/nimotehost-$platform$suffix"
if [[ "${output##*/}" == "${host_path##*/}" ]]; then
  echo "--output must not use the companion executable's name (nimotehost-$platform$suffix)." >&2
  exit 2
fi
mkdir -p "$(dirname "$output")"

linker_options=""
if ! "$development" && ! "$debug_symbols"; then
  linker_options="-s -w "
fi
connect_ldflags="${linker_options}-X github.com/mobiledevloperlab/nimote-connect/internal/buildinfo.Version=$version"
if [[ -n "$control_plane_url" ]]; then
  connect_ldflags+=" -X github.com/mobiledevloperlab/nimote-connect/internal/cli.controlPlaneURL=$control_plane_url$derp_ldflags"
else
  echo "Building without an embedded control-plane URL (development build)." >&2
fi

cd "$repo_root"
export GOWORK=off
host_release_version="$(tr -d '\r\n' < "$repo_root/config/host-release-version.txt")"
host_version="$host_release_version+connect.$version"
host_module="github.com/mobiledevloperlab/nimotehost"
garble=""
if [[ "$target_os" == darwin && -n "$linker_options" ]]; then
  source "$repo_root/scripts/garble.sh"
  garble="$(find_garble)"
  reference_dir="$(mktemp -d "${TMPDIR:-/tmp}/nimote-connect-build.XXXXXX")"
  trap 'rm -r "$reference_dir"' EXIT
fi

build_cli() {
  local entry="$1" binary="$2" flags="$3" binary_version="$4" endpoint="$5"
  local reference=""
  local args=(build -mod=readonly -trimpath -ldflags "$flags")
  if [[ -n "$garble" ]]; then
    # Garble removes embedded build metadata. Capture it with the same Go inputs.
    reference="$reference_dir/$entry"
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" go "${args[@]}" -o "$reference" "./cmd/$entry"
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" \
      GOGARBLE="github.com/mobiledevloperlab/nimote-connect,$host_module/internal/host" \
      "$garble" -literals "${args[@]}" -o "$binary" "./cmd/$entry"
  else
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" go "${args[@]}" -o "$binary" "./cmd/$entry"
  fi
  go run ./tools/release --write-metadata --binary "$binary" --url "$endpoint" \
    --version "$binary_version" --reference "$reference"
}

build_cli nimote-connect "$output" "$connect_ldflags" "$version" "$control_plane_url"
build_cli nimotehost "$host_path" \
  "${linker_options}-X $host_module/internal/host.Version=$host_version -X $host_module/internal/host.Edition=connect" \
  "$host_version" ""
echo "Built $output and $host_path (with .build.json manifests)"
