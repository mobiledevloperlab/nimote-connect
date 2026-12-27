#!/usr/bin/env bash
# Verify that public Git and the Go module proxy serve the same pinned Host.
set -euo pipefail
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"
export GOWORK=off GOENV=off

module=github.com/mobiledevloperlab/nimotehost
revision="$(cat config/host-source-revision.txt)"
[[ "$revision" =~ ^[0-9a-f]{40}$ ]] || { echo "Expected a full Host Git commit SHA." >&2; exit 1; }
version="$(go list -mod=readonly -m -f '{{if not .Replace}}{{.Version}}{{end}}' "$module")"
[[ "$version" == *"-${revision:0:12}" ]] || { echo "Host Go module pin does not match the Git commit." >&2; exit 1; }

scratch="$(mktemp -d "${TMPDIR:-/tmp}/nimote-host-pin.XXXXXX")"
trap 'rm -rf "$scratch"' EXIT
source_checkout="${1:-$scratch/source}"
mkdir "$source_checkout"
git -C "$source_checkout" init -q
error=false
if GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_COUNT=0 GIT_CONFIG_PARAMETERS= GIT_TERMINAL_PROMPT=0 \
    git -C "$source_checkout" -c http.lowSpeedLimit=1 -c http.lowSpeedTime=20 \
    fetch --depth=1 --no-tags "https://$module.git" "$revision"; then
  git -C "$source_checkout" checkout -q --detach FETCH_HEAD
  [[ "$(git -C "$source_checkout" rev-parse HEAD)" == "$revision" ]] || error=true
else
  echo "Host Git commit $revision is unavailable from the public upstream." >&2
  error=true
fi

if ! GOMODCACHE="$scratch/modules" GOPROXY=https://proxy.golang.org GOPRIVATE= \
    GONOPROXY= GONOSUMDB= GOSUMDB=sum.golang.org go mod download -modcacherw "$module"; then
  echo "Host module $version could not be verified in a fresh Go module cache." >&2
  error=true
fi
if "$error"; then exit 1; fi
printf 'Verified upstream Host revision %s and Go module %s\n' "$revision" "$version"
