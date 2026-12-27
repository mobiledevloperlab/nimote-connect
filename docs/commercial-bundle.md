# Build and verify Nimote Connect release bundles

[简体中文](commercial-bundle.zh-CN.md)

The distribution installs the protocol-1 Host and Connect for one desktop
account. The CLI path remains ~/.local/share/nimotehost/nimotehost and the SSH
alias remains ~/.local/bin/nimotehost. The Host and Connect use separate
launchd agents or systemd user units. Either process can be restarted on its
own. Host listens on loopback and existing SSH and personal Tailscale still
reach it through the existing SSH RPC commands.

Host code comes from the Go module revision recorded in go.mod and go.sum.
config/host-source-revision.txt pins the same full Git commit for GUI source
and license packaging. The package builder archives that commit before
building the desktop, so local uncommitted changes cannot enter it. It rejects
Go module replacements for release packaging. The commercial repository owns
GitHub Issue parsing and dispatch, stage recovery, test sequencing, draft PR
publication and PR status. Source moved from the previously published release
retains its existing Apache-2.0 notice. Core Host remains the only
implementation of sessions, approvals, worktrees, diff and test evidence.

## Build

Use Go 1.27.4 for the release jobs. Set the intended stable version in
[`internal/buildinfo/release-version.txt`](../internal/buildinfo/release-version.txt)
when preparing a new release. For version `1.2.4`, use tag `v1.2.4` and release
title `Nimote Connect 1.2.4`. Use the same version in the archive name, Connect
binary, build manifest, and tag.

Pushing to the default branch builds the recorded version across the platform
matrix. The artifacts stay in Actions until a maintainer selects a successful build
and version in the manual publishing workflow. Use the optional build version input for builds such as `1.2.4-beta.1` or
`1.2.4-rc.1`. Increment the suffix number for each new beta or release
candidate. With clean Host and Connect checkouts and the pinned module
available, run these commands from Connect for a local release build.

For macOS targets, first install the pinned compiler wrapper with
`go install mvdan.cc/garble@v0.18.0`.

    ./scripts/check-host-pin.sh .host-source
    version="$(cat internal/buildinfo/release-version.txt)"
    ./scripts/build.sh all --version "$version"
    ./scripts/package-user-bundle.sh --host-source .host-source \
      --binary dist/darwin-arm64/nimote-connect-darwin-arm64 \
      --version "$version" --os darwin --arch arm64

The `all` command builds CLI executables for macOS, Linux, and Windows on
amd64 and arm64. The example packages the macOS arm64 desktop bundle.

Use a native desktop SDK for GUI bundles. On Linux install the C compiler,
Mesa GL, X.Org, Wayland and xkbcommon development packages. On Windows use
MSYS2 MinGW-w64 on amd64 or the clangarm64 toolchain on ARM64. Select --cli-only to build a
headless bundle, including on a different build OS. Standalone binaries use
`nimote-connect-<os>-<arch>` and `nimotehost-<os>-<arch>` with `.exe` on Windows.
CLI archives use `nimote-connect-<version>-<os>-<arch>.tar.gz` or `.zip`
on Windows, and desktop archives use `nimote-connect-commercial-<version>-<os>-<arch>.tar.gz`
or `.zip` on Windows, each with a matching `.sha256` sidecar. The bundled Host has its own BUILD.json
and checksum manifest. The root manifest identifies the Connect executable
and includes checksums for both programs.

The archive includes the Connect license and notice at its root and the Host license
and notice under `host/`. Audit current bundles with
`python3 scripts/audit-release.py --require-connect-license <archive>`.
The official CLI staging script, `./release-all.sh [output-directory]`, uses the
production DERP build configuration. It accepts `NIMOTE_DERP_CONFIG` to select the
configuration and `NIMOTE_RELEASE_DIR` to set the default output directory. The repository's
`dist/release/` directory is the fallback output location.

Release builds use the same pinned Host revision for the CLI and desktop.
`check-host-pin.sh` verifies that public Git and the public Go module proxy
serve that revision. Before packaging, CI also runs
`bash scripts/check-host-compatibility.sh` against the current upstream default
branch. The compatibility check uses a temporary module file and verifies the
Connect tests and desktop overlay without changing the release pin. Keep the
existing stable release channel available until live acceptance is complete.

## Install, upgrade and recover

See the [GitHub Issue workflow RPC contract](architecture/github-issue-workflow.md) for capability negotiation and task recovery.

Verify the archive SHA-256 through the distributor, extract it and run
./install.sh as the same desktop user who owns any previous installation.
Desktop bundles defer first-time binding to the connection page. Run
`nimoteconn gui --connect` after installation, or pass `./install.sh --login`
to pair in the terminal. Unix CLI bundles pair during installation by default
and support `--defer-login`; the Windows CLI installer supports `-DeferLogin`.
Use `./install.sh --skip-login` when an existing binding is required. The
installer retains the binding and service settings when upgrading Connect.
It waits for an old Connect process to release its daemon lock before replacing
the executable. The installer then runs `nimote-connect wait-ready`. It checks
for the same running daemon PID three times in succession within 30 seconds.
A failed check triggers the existing Connect rollback before Host setup begins.
After local startup passes, Host setup probes
legacy active workflows, uses authenticated idle shutdown, and refuses the
upgrade if active work remains. Setup keeps the prior bundle in the reported
backup directory. Older standalone Host deployments at the standard fixed
path can be upgraded in place.

A failed Host setup rolls back its own distribution and service. The bundle
installer restores the previous Connect executable and service definition
and restarts the previous service if it was running. A binding created before
a later failure remains available for retry. Keep the package and any reported
backup paths. To roll back after a successful install, use the previous
verified Connect archive. To restore the v2.4.1 Host, remove the managed
services with state retention, then run setup from the verified v2.4.1
archive as the same user. An unverified restore or manual service definition
outside the fixed paths requires operator review.

Run ./install.sh --uninstall from the extracted commercial bundle. The
installer removes the two managed services and binaries while retaining the
binding and Host state. The installed Host rejects remote deployment upgrades
through its bootstrap command. Commercial updates use the Connect installer
and Community updates use the Community installer. Community artifacts use
`community-v` tags. The installed Connect edition rejects Community setup.

With public transport disabled, Connect runs locally with its retained
binding and omits public tunnel startup and registration metadata. With the
explicit service opt-in, it uses the existing binding, registration retries,
Tailcat, relay admission, SSH host-key checks and authorization revocation
paths. Bind against a control plane that implements the current Connect
contract. A local service startup only verifies the local process.

## Release environment

Connect's configured HTTPS URL is recorded in [the build configuration](../config/control-plane-url.txt). Use the build script's --control-plane-url option for an authorized test deployment. The client and server must use the same deployment and authorization contract.

- Host uses device-code login, register, heartbeat, revoke, prepare-transport and transport-policy endpoints. Client-side approval, discovery and public-key authorization belong to the matching client and control plane.
- Apply the public-transport flag and any DERP Map or SSH host-key overrides in the actual service environment. Use an operator-controlled DERP Map, and an independently deployed loopback admission adapter for a controlled relay. Review the current service configuration when upgrading. [Relay configuration and admission](../deploy/nimote-connect/README.en.md).
- Use fresh test identities for first binding. Verify the fingerprint, unauthorized-peer and cross-account rejection, revocation, reconnect, and actual direct and relay routes separately. Validate any mobile build and signatures for its target platform.

## Verify and troubleshoot a rollout

| Check | What to verify |
| --- | --- |
| Artifact and upgrade | Run `scripts/audit-release.py` on the archive. The commercial CI matrix tests the desktop overlay against the pinned Host source and exercises the built bundle against the stable Host baseline. |
| Local user services | Run `nimoteconn doctor` on the computer and `nimoteconn host status` separately. The JSON report lists the Connect binary version, binding readability, daemon state, saved remote-access state and a local SSH TCP probe. NimoteConn → Connect → Copy diagnostics copies the same report. |
| Registration | With remote access enabled, wait for Connect to show **Online**, then refresh the devices in NimoteCode. The version in NimoteCode is the last version reported to the control plane. After an upgrade with remote access off, use the version on the computer to verify the installed binary. |
| End-to-end connectivity | Create a new workspace from a test phone, verify the SSH host key and open a session. Exercise Nimote direct, DERP and personal Tailscale separately when those paths are part of the release. A configured Tailscale route can appear while the computer is offline on Nimote Connect. |
| Relay operations | Check relay admission, TLS and logs on the affected nodes. Follow the deployment guide to validate or roll back the map. |

If a local check fails, inspect Connect's user-service logs. On Linux, run
`journalctl --user -u nimote-connect.service -n 80`. On macOS, check the job
and its last exit status with `launchctl print "gui/$(id -u)/com.nimote.connect"`.
For deployments with log paths configured in the LaunchAgent, consult those
paths for daemon output. The SSH probe checks TCP
reachability from the computer. SSH login and network reachability from the
phone are verified by the workspace connection. The report omits device IDs,
addresses, credentials, tunnel metadata and log contents.
