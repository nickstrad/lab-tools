---
title: Muse (Twin) SSH access to a new VM
summary: Add Muse's public key to authorized_keys on the target user, reach it over the Tailscale proxy, and verify with a fingerprinted helper.
tags: [ssh, muse, tailscale, access]
updated: 2026-12-01
---

# Muse (Twin) SSH access to a new VM

Muse logs in with its own key — `ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEGUbfxVMdIbNTN6+xvFjrGKSpORWrFaCSD9vWi42NkB hatch` — appended to the target user's `~/.ssh/authorized_keys` (`.ssh` 700, file 600). Connections go over the Tailscale tunnel proxy by tailnet IP, through a per-machine fingerprinted helper (`sshvm.sh` for vm-1 as root, `sshlab.sh` for nickstradlab as nick, set up 2026-12-01 via the vm-1 hop at Nick's direction). Access is a normal user shell; sudo still needs Nick's password. Revoke by deleting that one key line.

[Read the lab writeup](../writeups/muse-ssh-access.md)
