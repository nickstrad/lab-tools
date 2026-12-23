# Running unattended OpenSSH alongside Tailscale SSH

A successful ping establishes reachability. A successful SSH command establishes which account you reached. For automation, repeat that command without prompts from the actual job host and account.

## Identify the service first

When [Tailscale SSH](https://tailscale.com/docs/features/tailscale-ssh) is enabled, it handles tailnet connections to port 22. The same machine can still run OpenSSH on port 22 over its LAN interface. A successful LAN login therefore tells you little about a tailnet login.

| Observation | Next check |
| --- | --- |
| The name fails to resolve | Check the source machine's DNS and effective SSH hostname. A LAN .local name may only work at home. |
| TCP times out | Check the destination interface, listener, firewall and tailnet network permissions for that exact port. |
| Tailscale requests a browser check | Complete it for interactive work. Keep the sign-in URL private. A check prompt alone does not establish that an SSH rule is missing. |
| OpenSSH reports public-key denial | Check the remote username, offered identity, account permissions and any source restrictions. |
| The host key changed | Stop and compare the new key through a trusted channel before updating the affected host and port. |

## Keep unattended access separate

The lab's Linux example uses a systemd socket with `ListenStream=0.0.0.0:2222`, `BindToDevice=tailscale0` and `Accept=yes`. Each connection starts an instance of `sshd -i` with socket input and output. The service requires `AuthenticationMethods=publickey` and limits `AllowUsers` to the destination user at the automation host's tailnet IPv4 address.

That filter applies to this listener. An authorized key may still work through other OpenSSH listeners. For a dedicated new key, consider a matching `from=` restriction. Check existing users before narrowing a shared entry. Keep private keys on the source machine and transfer only the public part over an authenticated channel.

Pin the destination's host key for `[effective-hostname]:2222` (for example, `[pi-01]:2222` when no hostname override or `HostKeyAlias` is set) using a trusted connection. Configure the alias for IPv4, the intended account, port 2222 and strict host key checking. Check the effective settings before running a job.

```sh
target=pi-01
ssh -G "$target" | grep -E '^(hostname|user|port|addressfamily|stricthostkeychecking) '
ssh -n -o BatchMode=yes -o ConnectTimeout=6 "$target" 'hostname; id -un'
```

On the destination, check `ss -ltn 'sport = :2222'` for the interface binding. Verify the socket after a reboot or interface restart before relying on recovery. If the source rejoins the tailnet with a different address, review the service filter and any key restrictions.

For the deployed units and recovery steps see `~/Software/home-network/docs/remote-access/vm-1-pi-ssh.md`. The [Muse access guide](muse-ssh-access.md) covers a different client and connection path.
