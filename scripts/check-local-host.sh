#!/usr/bin/env bash
# Exercise the Connect entry point with an unpublished sibling Host checkout.
# Never change go.mod, go.sum or the release pin. Output is for local testing only.
set -euo pipefail
cd "$(dirname "$0")/.."
host="$(cd "${NIMOTE_HOST_SOURCE:-../nimotehost}" && pwd)"
module=github.com/mobiledevloperlab/nimotehost
export GOWORK=off
[[ "$(cd "$host" && go list -m)" == "$module" ]] || { echo "Unexpected Host module" >&2; exit 1; }
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
cp go.mod "$tmp/dev.mod"
cp go.sum "$tmp/dev.sum"
go mod edit -modfile="$tmp/dev.mod" -replace="$module=$host"
go test -mod=readonly -modfile="$tmp/dev.mod" ./internal/githubworkflow ./internal/hostservice
output="$PWD/bin/nimotehost-local"
mkdir -p "$PWD/bin"
go build -mod=readonly -modfile="$tmp/dev.mod" -trimpath \
    -ldflags "-X $module/internal/host.Version=local+connect.dev -X $module/internal/host.Edition=connect" \
    -o "$tmp/nimotehost" ./cmd/nimotehost
python3 test/host_agent_history.py "$tmp/nimotehost"
mv "$tmp/nimotehost" "$output"
echo "Local integration binary: $output"
