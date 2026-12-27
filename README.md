# Nimote Connect

**Remote SSH access to your terminal and AI coding sessions from your phone.**

Nimote Connect is an open-source companion for NimoteCode on macOS, Linux, and Windows. Connect to your development computer over SSH to open a terminal, review Git changes, handle approvals, and resume Codex, Claude Code, or OpenCode sessions. Your project files, worktrees, and agents stay on your computer.

**English** · [简体中文](docs/zh/README.md) · [Español](docs/es/README.md) · [日本語](docs/ja/README.md) · [한국어](docs/ko/README.md)

[Download Nimote Connect](https://github.com/mobiledevloperlab/nimote-connect/releases) · [Install and connect over SSH](docs/en/install.md) · [NimoteCode setup guide](https://nimotecode.com/docs/connect)

## What you can do

| Use case | How Nimote Connect helps |
| --- | --- |
| Resume from your phone | Open a remote terminal, view session history, Git diffs and check results, and review pending approvals. Host works with Codex, Claude Code via ACP, and OpenCode when installed and configured on the computer. |
| Connect over the internet | Pair the computer with a device code. Internet access is off by default. When enabled, it uses a direct peer-to-peer connection when possible and can fall back to a DERP relay. OpenSSH still authenticates the account and lets you verify the host fingerprint. |
| Keep your existing SSH setup | Reuse your SSH connection. With a personal Tailscale network, enter the computer's Tailscale address and SSH port in NimoteCode. |
| Take a GitHub issue to review | Use the computer's authorized GitHub CLI (`gh`) to dispatch an issue to a local agent. Work happens in a separate Git worktree with checks you specify. Resume after a failed check using the retained workspace. After checks pass, create a draft PR manually or enable automatic draft creation for that task. |
| Upgrade from NimoteHost Community | On macOS or Linux, run the installer as the original account to retain the standard SSH entry point, Host data, and history. The installer pauses the upgrade while tasks are active. |

## Downloads

Pick the archive for your system and architecture and verify it with the matching `.sha256` file. Check each release note for available builds, compatible clients, and validation coverage. [GitHub Releases](https://github.com/mobiledevloperlab/nimote-connect/releases)

| Platform | Architectures | Package |
| --- | --- | --- |
| macOS | Apple silicon `arm64`, Intel `amd64` | `.tar.gz`, see the release notes for CLI or desktop availability |
| Linux | `amd64`, `arm64` | CLI `.tar.gz`, requires a systemd user session |
| Windows | `amd64` (x64), `arm64` | CLI `.zip` with a PowerShell installer and per-user background tasks |

GitHub Actions builds packages on native runners. It checks legacy and Community Host upgrades on macOS and Linux, and install, restart, and uninstall on Windows. See the notes for each release for its published packages and client validation.

## Source code

The current source targets Nimote Connect 1.2.4 and pins NimoteHost 2.5.3. Pushes build installable packages in Actions. Maintainers choose which successful build to publish and whether to mark it Latest. Find published installers in [GitHub Releases](https://github.com/mobiledevloperlab/nimote-connect/releases). Pairing and public remote access require a compatible client and control plane.

Use Go 1.27.4 and Python 3 for a local build and checks:

```sh
make build CONNECT_BUILD_FLAGS=--development
make check
```

See the [developer docs](docs/README.en.md), [build and packaging guide](docs/commercial-bundle.md), [contribution guide](CONTRIBUTING.md#english), and [security reporting guide](SECURITY.md#english). [简体中文开发文档](README.zh-CN.md)

Nimote Connect is available under [Apache-2.0](LICENSE). Third-party components retain their own licenses. [Notices](NOTICE) · [Third-party notices](THIRD_PARTY_NOTICES.md) · [Release maintenance guide (简体中文)](docs/release/README.md)
