---
title: Unattended OpenSSH alongside Tailscale SSH
summary: Identify which service handles a connection and verify public-key login from the automation host.
tags: [ssh, tailscale, openssh, systemd, automation, vm-1]
updated: 2026-12-22
---

# Unattended OpenSSH alongside Tailscale SSH

A browser check on tailnet port 22 means Tailscale SSH is handling the connection. Adding a key to the destination account cannot satisfy that prompt. For unattended jobs, the lab uses a separate OpenSSH socket on the tailnet interface. Test from the account running the job.

[Diagnose the connection and verify the two paths](../writeups/ssh-over-tailscale.md)
