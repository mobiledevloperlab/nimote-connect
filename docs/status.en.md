# Nimote Connect 1.2.4 validation coverage

[简体中文](status.md) · [Release notes](releases/v1.2.4.md)

This version pins NimoteHost 2.5.3. The release build targets amd64 and arm64 on macOS, Linux and Windows, with CLI and desktop bundles for every platform. Desktop bundles require the target platform’s build environment.

- The public source snapshot passed `make check`, which checks documentation links, verifies Go modules and runs Go tests and static checks.
- Linux AMD64 CLI and desktop bundles, Windows AMD64 CLI, and macOS ARM64 CLI passed local packaging and archive audits covering both programs, versions, target platforms, checksum manifests and licenses.
- The Windows and macOS archive checks used cross-built packages. Native installation and upgrades, the production control plane, internet connectivity and real mobile clients require separate validation.

See [release bundles](commercial-bundle.md) for source and build instructions. Use test devices to validate connections in your own deployment. [Deployment guide](../deploy/nimote-connect/README.en.md)
