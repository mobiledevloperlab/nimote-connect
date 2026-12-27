# Deploy Nimote Connect with DERP

[简体中文](README.md)

This repository provides desktop Connect, the admission adapter and the UDP relay source. Pairing, registration and authorization require a compatible HTTPS control plane and client supplied by the operator. Validate a deployment in an isolated test environment before distributing its configuration.

## Configure the control plane and relay map

From the repository root, build the CLI for your control plane:

```sh
./scripts/build.sh --control-plane-url https://connect.example.org/nimoteConnect
```

For public transport, set `NIMOTE_CONNECT_DERP_MAP_FILE` in the Connect service environment to your deployment's map. Without the variable, Connect looks for `derp-map.json` in its per-user state directory. The bundled map applies to its matching default control plane. Use the [bundled map structure](../../config/derp-map.json) as a reference and supply your own regions and nodes. Include at least one relay node per region and use unique node names throughout the map. The file limit is 1 MiB.

Update a map by writing a temporary file in the same directory and renaming it atomically. Connect reloads the map while running. Restart the service after changing its environment. Keep a verified map for rollback.

## Configure the admission adapter

On the DERP host, bind the adapter to loopback. Set `NIMOTE_DERP_ADMISSION_URL` to your HTTPS admission service. Supply the same `NIMOTE_DERP_ADMISSION_SECRET` to both services through private configuration. `NIMOTE_DERP_ADMISSION_LISTEN` defaults to `127.0.0.1:8317`. Inject secrets using a credential store or a configuration file readable only by the service account.

After loading the environment, run `go run ./cmd/nimote-derp-admission` to check local startup. Configure DERP to use the loopback adapter. Keep admission secrets, map-signing private keys and device credentials in the deployment environment. The public verification key can ship with the client.

## Validate and roll back

1. Bind a test device against the test control plane. Confirm OpenSSH is available and verify the host fingerprint before enabling public remote access.
2. Test direct and DERP connections separately, then verify revocation and admission-backend outage behavior. Online status confirms registration. Use an SSH session to verify connectivity.
3. Include all test regions in the map. Remove a test region or stop a test relay and verify that the device can select a new region and connect. To roll back, restore the last valid map and check device registration and a new SSH connection.

Redact test records and diagnostics before filing a public issue. [Security reporting](../../SECURITY.md#english)
