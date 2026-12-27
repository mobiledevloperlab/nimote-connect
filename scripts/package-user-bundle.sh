#!/usr/bin/env bash
# Create a user-installable archive from a release binary.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: ./scripts/package-user-bundle.sh --host-source PATH --binary PATH --version VERSION --os OS --arch ARCH [--cli-only] [--output-dir DIR]

Validates a configured Host binary and packages installer, docs, licenses and checksums.
Targets are Darwin and Linux (.tar.gz) and Windows (.zip), on amd64 or arm64.

Example:
  ./scripts/package-user-bundle.sh \
    --binary dist/darwin-arm64/nimote-connect-darwin-arm64 \
    --host-source ../nimotehost --version 1.2.0 \
    --os darwin --arch arm64
EOF
}

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
binary=""
version=""
target_os=""
target_arch=""
output_dir="$repo_root/dist"
host_source=""
desktop=true
export GOWORK=off

while (($# > 0)); do
  case "$1" in
    --binary)
      (($# >= 2)) || { echo "--binary requires a value" >&2; exit 2; }
      binary="$2"; shift 2 ;;
    --host-source)
      (($# >= 2)) || { echo "--host-source requires a Host Git checkout" >&2; exit 2; }
      host_source="$2"; shift 2 ;;
    --cli-only) desktop=false; shift ;;
    --version)
      (($# >= 2)) || { echo "--version requires a value" >&2; exit 2; }
      version="$2"; shift 2 ;;
    --os)
      (($# >= 2)) || { echo "--os requires a value" >&2; exit 2; }
      target_os="$2"; shift 2 ;;
    --arch)
      (($# >= 2)) || { echo "--arch requires a value" >&2; exit 2; }
      target_arch="$2"; shift 2 ;;
    --output-dir)
      (($# >= 2)) || { echo "--output-dir requires a value" >&2; exit 2; }
      output_dir="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ -z "$host_source" || -z "$binary" || -z "$version" || -z "$target_os" || -z "$target_arch" ]]; then
  echo "--host-source, --binary, --version, --os, and --arch are required" >&2
  usage >&2
  exit 2
fi
case "$target_os" in
  darwin|linux|windows) ;;
  *) echo "unsupported target OS: $target_os (supported: darwin, linux, windows)" >&2; exit 2 ;;
esac
case "$target_arch" in
  amd64|x86_64|x64) target_arch="amd64" ;;
  arm64|aarch64) target_arch="arm64" ;;
  *) echo "unsupported target architecture: $target_arch (supported: amd64, arm64)" >&2; exit 2 ;;
esac
if [[ "$binary" == [[:alpha:]]:* ]]; then binary="${binary//\\//}"; fi
if [[ "$output_dir" == [[:alpha:]]:* ]]; then output_dir="${output_dir//\\//}"; fi
if [[ "$binary" != /* && "$binary" != [[:alpha:]]:/* ]]; then binary="$PWD/$binary"; fi
if [[ "$output_dir" != /* && "$output_dir" != [[:alpha:]]:/* ]]; then output_dir="$repo_root/$output_dir"; fi
suffix=""
extension=.tar.gz
installer=install.sh
if [[ "$target_os" == windows ]]; then
  suffix=.exe
  extension=.zip
  installer=install.ps1
fi
connect_name="nimote-connect$suffix"
host_name="nimotehost$suffix"
platform="$target_os-$target_arch"
if [[ ! -f "$binary" ]]; then
  echo "binary not found: $binary" >&2
  echo "Build the selected release first, for example:" >&2
  echo "  ./scripts/build.sh --os $target_os --arch $target_arch --control-plane-url 'https://your-control-plane.example/nimoteConnect'" >&2
  echo "The default output path is dist/$platform/nimote-connect-$platform$suffix." >&2
  exit 1
fi

if [[ ! "$version" =~ ^[0-9][A-Za-z0-9._-]*$ ]]; then
  echo "Invalid version" >&2; exit 2
fi
bundle_prefix="nimote-connect"
if "$desktop"; then bundle_prefix="nimote-connect-commercial"; fi
bundle_name="$bundle_prefix-$version-$platform"
archive="$output_dir/$bundle_name$extension"
if [[ -e "$archive" ]]; then
  echo "refusing to overwrite existing archive: $archive" >&2
  exit 1
fi

staging_dir="$(mktemp -d "${TMPDIR:-/tmp}/nimote-connect-package.XXXXXX")"
trap 'rm -rf "$staging_dir"' EXIT
bundle_dir="$staging_dir/$bundle_name"
host_binary="$(dirname "$binary")/nimotehost-$platform$suffix"
if [[ ! -e "$host_binary" && "${binary##*/}" != "nimote-connect-$platform$suffix" ]]; then
  host_binary="$(dirname "$binary")/$host_name"
fi
mkdir "$staging_dir/bin"
install -m 755 "$binary" "$staging_dir/bin/$connect_name"
install -m 755 "$host_binary" "$staging_dir/bin/$host_name"
install -m 644 "$binary.build.json" "$staging_dir/bin/$connect_name.build.json"
install -m 644 "$host_binary.build.json" "$staging_dir/bin/$host_name.build.json"
binary="$staging_dir/bin/$connect_name"
host_binary="$staging_dir/bin/$host_name"
host_release_version="$(tr -d '\r\n' < "$repo_root/config/host-release-version.txt")"
host_version="$host_release_version+connect.$version"
host_revision="$(cat "$repo_root/config/host-source-revision.txt")"
if [[ ! "$host_revision" =~ ^[0-9a-f]{40}$ ]]; then
  echo "Host source revision must be a full Git commit SHA." >&2
  exit 1
fi
host_module="github.com/mobiledevloperlab/nimotehost"
pinned_version="$(cd "$repo_root" && go list -m -f '{{if not .Replace}}{{.Version}}{{end}}' "$host_module")"
if [[ "$pinned_version" != *"-${host_revision:0:12}" ]]; then
  echo "Host source revision must match the pinned, unreplaced Go dependency." >&2
  exit 1
fi
(
  cd "$repo_root"
  go run ./tools/release --binary "$binary" --os "$target_os" --arch "$target_arch" --version "$version"
  go run ./tools/release --host --binary "$host_binary" --os "$target_os" --arch "$target_arch" \
    --version "$host_version" --module-version "$pinned_version"
)
export NIMOTE_OBFUSCATE
NIMOTE_OBFUSCATE="$("${PYTHON:-python3}" - "$binary.build.json" "$host_binary.build.json" <<'PY'
import json
from pathlib import Path
import sys

connect, host = [bool(json.loads(Path(path).read_text()).get("ObfuscatedBuildInfo")) for path in sys.argv[1:]]
if connect != host:
    sys.exit("Connect and Host must use the same build mode")
print(int(connect))
PY
)"
if [[ "$NIMOTE_OBFUSCATE" == 1 ]] && "$desktop"; then
  source "$repo_root/scripts/garble.sh"
  garble="$(find_garble)"
  export PATH="$(dirname "$garble"):$PATH"
fi
mkdir "$staging_dir/host-source"
git -C "$host_source" archive "$host_revision" > "$staging_dir/host-source.tar"
tar -xf "$staging_dir/host-source.tar" -C "$staging_dir/host-source"
host_build_args=()
host_distribution="dist/$target_os-$target_arch"
if "$desktop"; then
  "${PYTHON:-python3}" "$repo_root/scripts/apply-desktop-overlay.py" "$staging_dir/host-source"
  host_build_args+=(-gui)
  host_distribution="dist/gui-$target_os-$target_arch"
else
  "${PYTHON:-python3}" "$repo_root/scripts/apply-desktop-overlay.py" "$staging_dir/host-source" --cli-only
fi
(
  cd "$staging_dir/host-source"
  go run ./tools/build ${host_build_args[@]+"${host_build_args[@]}"} -os "$target_os" -arch "$target_arch" \
    -version "$host_version" -linked-host "$host_binary"
)
mkdir -p "$bundle_dir" "$output_dir"
cp -R "$staging_dir/host-source/$host_distribution" "$bundle_dir/host"
install -m 755 "$binary" "$bundle_dir/$connect_name"
install -m 644 "$binary.build.json" "$bundle_dir/$connect_name.build.json"
install -m 755 "$repo_root/scripts/$installer" "$bundle_dir/$installer"

(
  cd "$repo_root"
  go run ./tools/release --binary "$bundle_dir/$connect_name" --os "$target_os" --arch "$target_arch" \
    --version "$version" --bundle "$bundle_dir" --cache "$(go env GOMODCACHE)"
  go run ./tools/release --host --binary "$host_binary" --os "$target_os" --arch "$target_arch" \
    --version "$host_version" --module-version "$pinned_version" --bundle "$bundle_dir" --cache "$(go env GOMODCACHE)"
)
rm "$bundle_dir/$connect_name.build.json"
install -m 644 "$repo_root/LICENSE" "$repo_root/NOTICE" "$bundle_dir/"
install -m 644 "$repo_root/THIRD_PARTY_NOTICES.md" "$bundle_dir/THIRD_PARTY_NOTICES.md"
# The guides are self-contained and link to each other inside the archive.
mkdir -p "$bundle_dir/docs/guides"
install -m 644 "$repo_root/docs/guides/user-guide.md" "$bundle_dir/docs/guides/user-guide.md"
install -m 644 "$repo_root/docs/guides/user-guide.en.md" "$bundle_dir/docs/guides/user-guide.en.md"
{
  if [[ "$target_os" == windows ]]; then
    printf '%s\n' 'Run .\install.ps1 in PowerShell as the signed-in user.' \
      'Bind later with -DeferLogin. Remove the services and executables with -Uninstall.' \
      'CLI: %LOCALAPPDATA%\NimoteConnect\nimoteconn.exe'
    if "$desktop"; then
      printf '%s\n' 'To open the connection page, run nimoteconn.exe gui --connect.'
    else
      printf '%s\n' 'This ZIP contains CLI tools.'
    fi
  else
    if [[ "$target_os" == darwin ]]; then
      printf '%s\n' 'Run ./install.sh as the signed-in macOS desktop user.'
    else
      printf '%s\n' 'Run ./install.sh from a Linux account with a systemd user session.'
    fi
    printf '%s\n' 'The package installs ~/.local/bin/nimoteconn. Use its host subcommand for Host commands.' \
      'Remove both services and executables with ./install.sh --uninstall.'
    if "$desktop"; then
      printf '%s\n' 'Desktop included. Choose a connection method with ~/.local/bin/nimoteconn gui --connect.'
    else
      printf '%s\n' 'This archive contains CLI tools. Use ./install.sh --defer-login to bind later.'
    fi
  fi
  cat <<'README'
Chinese: docs/guides/user-guide.md ; English: docs/guides/user-guide.en.md
BUILD.json identifies the binary and linked modules. Root license texts are in licenses/.
README
} > "$bundle_dir/README.txt"
"${PYTHON:-python3}" - "$bundle_dir" <<'PY_MANIFEST'
from hashlib import sha256
from pathlib import Path
import sys

root = Path(sys.argv[1])
manifest_path = root / "SHA256SUMS"
with manifest_path.open("w", encoding="utf-8", newline="\n") as manifest:
    for path in sorted(root.rglob("*")):
        if path != manifest_path and path.is_file():
            digest = sha256()
            with path.open("rb") as source:
                for chunk in iter(lambda: source.read(1024 * 1024), b""):
                    digest.update(chunk)
            manifest.write(f"{digest.hexdigest()}  ./{path.relative_to(root).as_posix()}\n")
PY_MANIFEST
if [[ "$target_os" == windows ]]; then
  "${PYTHON:-python3}" - "$bundle_dir" "$archive" <<'PY'
from pathlib import Path
import sys
from zipfile import ZIP_DEFLATED, ZipFile

root, output = map(Path, sys.argv[1:])
with ZipFile(output, "x", ZIP_DEFLATED) as archive:
    for path in sorted(root.rglob("*")):
        if path.is_file():
            archive.write(path, path.relative_to(root.parent).as_posix())
PY
else
  # BSD tar otherwise writes AppleDouble metadata as unlisted ._ files.
  COPYFILE_DISABLE=1 tar -C "$staging_dir" -czf "$archive" "$bundle_name"
fi
"${PYTHON:-python3}" - "$archive" <<'PY_CHECKSUM'
from hashlib import sha256
from pathlib import Path
import sys

archive = Path(sys.argv[1])
digest = sha256()
with archive.open("rb") as source:
    for chunk in iter(lambda: source.read(1024 * 1024), b""):
        digest.update(chunk)
with archive.with_name(archive.name + ".sha256").open("w", encoding="utf-8", newline="\n") as checksum:
    checksum.write(f"{digest.hexdigest()}  {archive.name}\n")
PY_CHECKSUM
echo "Created $archive"
