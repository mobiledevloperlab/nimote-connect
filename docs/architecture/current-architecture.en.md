# Nimote Connect architecture

[简体中文](current-architecture.md)

Nimote Connect and NimoteHost run as separate services for the same operating system user. Their service managers are launchd on macOS, systemd user units on Linux and a per-user scheduled task for Connect on Windows.

| Component | Responsibility |
| --- | --- |
| Connect CLI and daemon | Pair a device, maintain its local binding, and register and renew authorization for optional internet access. |
| Connect data plane | Use Tailcat and WireGuard with a direct or relayed route to the host's local OpenSSH service. Relay admission is deployed separately. Internet access starts off by default. |
| NimoteHost | Provide sessions, terminals, agents and tasks through Host RPC. The Connect edition links a pinned public NimoteHost Community version and adds [GitHub Issue orchestration](github-issue-workflow.md). |
| Personal Tailscale | Allow a compatible client to reach OpenSSH over the user's existing tailnet. Bound-device synchronization requires a compatible control plane. |
| Control plane and client | Handle account approval, device discovery and authorization. These are provided by the deployment and client. |

Existing SSH and personal Tailscale connections reach Host RPC through SSH. Host HTTP listens on loopback. Connect restricts the public tunnel target to the local SSH service. To establish an SSH session, a client needs appropriate access and must verify the SSH host identity.

For the type of connection that fits your deployment, see the [user guide](../guides/user-guide.en.md), [personal Tailscale guide](../guides/personal-tailscale.en.md) or [DERP deployment guide](../../deploy/nimote-connect/README.en.md).
