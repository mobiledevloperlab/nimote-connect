#!/usr/bin/env bash
# Check Connect against the current default branch of its upstream Host module.
set -euo pipefail
if [[ $# -gt 1 || ( $# -eq 1 && "$1" != --cli-only ) ]]; then
  echo "Usage: $0 [--cli-only]" >&2
  exit 2
fi

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"
export GOWORK=off

host_module=github.com/mobiledevloperlab/nimotehost
scratch="$(mktemp -d "${TMPDIR:-/tmp}/nimote-host-compatibility.XXXXXX")"
trap 'rm -r "$scratch"' EXIT
if [[ "$(go env GOOS)" == windows ]] && command -v cygpath >/dev/null; then
  scratch="$(cygpath -am "$scratch")"
fi
source="$scratch/host"
GIT_TERMINAL_PROMPT=0 git clone --depth=1 --no-tags "https://$host_module.git" "$source"
revision="$(git -C "$source" rev-parse HEAD)"
printf 'Checking Connect against upstream Host %s (release pin %s)\n' \
  "$revision" "$(cat config/host-source-revision.txt)"

cp go.mod go.sum "$scratch"
go mod edit -modfile="$scratch/go.mod" -replace="$host_module=$source"
go test -mod=mod -modfile="$scratch/go.mod" ./... tailscale.com/net/portmapper

if [[ $# -eq 0 ]]; then
  "${PYTHON:-python3}" scripts/apply-desktop-overlay.py "$source"
  go -C "$source/cmd/nimotehost-gui" test -mod=readonly -count=1 -tags ci ./...
fi
printf 'Verified Connect compatibility with Host %s\n' "$revision"
