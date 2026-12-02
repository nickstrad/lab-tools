# Give Muse (Twin) SSH access to a new VM

Muse (Nick's personal agent, called Twin) works from its own VM. It reaches
Nick's other machines over the tailnet with one SSH key of its own. Setting up
a new VM for Muse is a one-time, one-line change on the target machine: add
Muse's public key to the login user's `authorized_keys`. Nothing needs to be
installed on the target for Muse's sake, and Muse never holds or sees any
other machine's private key.

## Muse's public key

```text
ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEGUbfxVMdIbNTN6+xvFjrGKSpORWrFaCSD9vWi42NkB hatch
```

This is a public key; it is safe to paste, store and share. The matching
private key never leaves Muse's VM (`~/.ssh/id_ed25519` there).

## Setup on the new VM

Prerequisites: the VM is on Nick's Tailscale tailnet, OpenSSH server is
running, and it accepts public-key authentication.

Run on the target, as the user Muse should log in as:

```sh
mkdir -p ~/.ssh && chmod 700 ~/.ssh
touch ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys
echo 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEGUbfxVMdIbNTN6+xvFjrGKSpORWrFaCSD9vWi42NkB hatch' >> ~/.ssh/authorized_keys
```

Appending (not overwriting) keeps existing keys — e.g. Nick's own and vm-1's —
working. To revoke Muse's access later, delete that one line.

## How Muse connects

Ordinary networking on Muse's VM cannot reach the tailnet directly. SSH goes
through the Tailscale tunnel proxy (the runtime HTTP proxy with its port
changed to 3130) via a ProxyCommand helper (`tailscale_ssh_proxy.py` in
Muse's workspace). Muse addresses machines by tailnet IP — a name, an IPv4
and an IPv6 address for the same machine count as separate destinations for
proxy approval, so it sticks to one form per machine (the 100.x IPv4).

Every machine Muse drives gets a small fingerprinted helper script next to
the original `sshvm.sh`, in
`workspace/goals/claude-code-and-codex-sessions-on-vm-1/hidden_files/bin/` on
Muse's VM:

- `sshvm.sh` — vm-1, `root@100.104.41.44`
- `sshlab.sh` — nickstradlab, `nick@100.70.66.48`

Each helper first runs a fingerprint command (expected `hostname` plus a
marker, e.g. a known repo's `.git` directory exists) and refuses to run the
real command if the fingerprint fails — some connections can land on a wrong
backend with an empty home, and the fingerprint is what catches that. Each
machine also gets its own `UserKnownHostsFile` under Muse's `~/.ssh/`.

For a new VM, copy the helper pattern: new script, target user@tailnet-IP,
that machine's expected hostname and marker, its own known-hosts file.

## Bootstrap when Muse's key is not authorized yet

If another already-authorized machine can reach the new VM, Muse can install
its own key through that hop instead of Nick doing it by hand. That is how
nickstradlab was set up on 2026-12-01, at Nick's direction: Muse's own key
was initially denied on the lab for every plausible user, but vm-1's root key
was already authorized for `nick` on the lab, so Muse connected
Twin → vm-1 → lab, appended its public key to `/home/nick/.ssh/authorized_keys`,
then verified a direct Twin → lab login (`hostname` = nickstradlab,
`whoami` = nick). The hop is only needed once; afterwards the direct
fingerprinted helper is the normal path.

## Verify

From Muse's VM, through the new helper:

```sh
sshlab.sh 'hostname; whoami'
```

Expect the target's real hostname and the intended user. Also confirm an
existing login still works (Nick's own key, or the hop machine's) so the
append did not disturb anything. Record the new machine in this kb: user,
tailnet IP, hostname, marker used for the fingerprint, and the date access
was granted.

## Notes and limits

- Public-key only: Muse does not take passwords for SSH, and the lab's
  `sudo` still requires Nick's interactive password — Muse's key grants a
  normal user shell, not root. Steps needing sudo wait for Nick to type the
  password (e.g. in an attached tmux session).
- The tunnel carries TCP only; ping/ICMP proves nothing about reachability.
  A successful SSH command is the real test.
- One key per agent, one line per machine: revoking is per-machine and does
  not affect Muse's access anywhere else.
