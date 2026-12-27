# Nimote Connect agent guide

Before changing release metadata or publishing a release, follow
[docs/release/README.md](docs/release/README.md).

Release rules enforced by checks:

- Keep the release version in `internal/buildinfo/release-version.txt`, the Host
  pin in `config/host-release-version.txt`, `config/host-source-revision.txt`,
  `go.mod`/`go.sum`, and the version references in the documented files in sync.
  Run `make check` before pushing; `test/test_release_metadata.py` verifies this.
- Add bilingual release notes at `docs/releases/v<version>.md`. The publish
  workflow rejects missing notes or a release version that does not match the
  built commit's `release-version.txt`.
- Publish only from a successful default-branch **Build and test** run. Mark a
  stable release as **Latest**; Beta/RC releases must remain prereleases.
- After publishing, verify that
  `https://nimotecode.com/downloads/nimote-connect/releases.json` contains the
  new version, all six CLI targets, and all six desktop targets. Existing
  NimoteCode clients read this static manifest; a GitHub Release alone is not
  enough. The official site workflow refreshes it on a schedule and via
  `repository_dispatch`, and can be run manually with **Deploy NimoteCode-OFFICAL SITE to Pages**.
- Do not report a release as complete to users until the official manifest and
  client-visible version show the new release.
