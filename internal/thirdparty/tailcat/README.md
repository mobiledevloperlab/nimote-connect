This package contains the transport-only Go files from Tailscale Tailcat
v0.3.0 under the included BSD license. The local changes expose the client
address for SSH connection tracking, backport targeted peer removal from
upstream commit 7d80847ede152e5ac17a64865c216be15831d0f2, and pair local IPv6
endpoints with the actual UDP6 socket. Connect adapts the engine types to the
pinned Tailscale version. The HA changes preserve the v0.3.0 bootstrap field,
add optional alternate regions and authenticated return-region reporting, and
update the running engine in place when the relay topology changes.

Review these changes when updating Tailcat. The transport tests use the
upstream Tailcat library pinned in go.mod to exercise WireGuard and DERP
interoperability.
