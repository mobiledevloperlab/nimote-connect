# Connect through your own Tailscale network

[简体中文](personal-tailscale.md)

Use this path to reach a computer's OpenSSH service from NimoteCode over your own tailnet. Host sessions use the same SSH connection.

## Prepare your devices

1. Join the computer and phone to the same tailnet and check any device approval requirements.
2. On the computer, run `tailscale status` and `tailscale ip -4` or `tailscale ip -6` to identify its address.
3. Enable OpenSSH on the computer and confirm it listens on the tailnet address or an interface that covers it. Use the operating system account that runs Host. Allow the phone to access the selected SSH TCP port in your tailnet and host firewall policies.
4. Verify the connection from a second tailnet device. Confirm the SSH host fingerprint from the computer before accepting it on the phone.

macOS uses **System Settings → General → Sharing → Remote Login**. On Linux, use your distribution's OpenSSH server. On Windows, confirm the OpenSSH Server service is running and use direct SSH, or configure bound-device synchronization through the desktop app or CLI if your deployment supports it.

## Connect in NimoteCode

For a direct SSH connection, enter the computer's Tailscale IP or MagicDNS name, OpenSSH port and system username in a new remote connection. After signing in, open a Host session to verify access.

For a bound-device entry, the control plane must support personal Tailscale synchronization. Bind the computer, open **Connect → Use my Tailscale** in NimoteConn, and confirm its address and SSH port. Enable the entry, refresh the bound devices in NimoteCode, then select the Tailscale connection.

To check a CLI installation, run:

```sh
nimoteconn personal-tailscale detect
nimoteconn personal-tailscale status
```

On a bound CLI installation, use the device ID shown by `status` to publish its address. The optional final argument is the full MagicDNS name. An empty value publishes only the IP and port.

```sh
nimoteconn personal-tailscale enable '<device ID>' '<Tailscale IP>' 22 ''
```

After an address or port change, update the entry and verify a new connection. To remove the synced entry, use the desktop control or run `nimoteconn personal-tailscale disable '<device ID>'`. Manage tailnet access and SSH credentials in their respective systems.

If synchronization is unavailable, use direct SSH with the same tailnet address. If the IP works and MagicDNS fails, check the phone's Tailscale DNS settings.
