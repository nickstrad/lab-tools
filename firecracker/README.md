# Firecracker host setup

Two bash scripts that prepare a Linux host to run Firecracker microVMs and
prove it works by booting one. They detect the architecture at runtime and
handle x86_64 and aarch64 (the Raspberry Pi cluster) without changes.

```sh
sudo ./fc-host-setup.sh            # install and report; safe to re-run
./fc-host-setup.sh --check         # report only, changes nothing
sudo ./fc-smoke-test.sh            # boot one microVM, check it, shut it down
```

## What setup does

`fc-host-setup.sh` checks each item, does only the work still missing, and
ends with a capability report: architecture, KVM, Firecracker and jailer
versions, guest images, TUN/TAP, the smoke subnet and helper tools. It exits
0 when the host is ready for the smoke test and 1 when anything is missing.

| Step | Result |
| --- | --- |
| KVM | Checks `/dev/kvm` exists and is read/write for the caller. On x86_64 without it, says whether the CPU exposes vmx/svm. Never loads modules or edits groups; it prints the fix. |
| Firecracker | Downloads the pinned release (`v1.19.0`) for the host arch, verifies the published SHA-256 and installs `firecracker` and `jailer` to `/opt/lab-firecracker/releases/<version>/`, linked from `/opt/lab-firecracker/bin/`. |
| Guest kernel | Downloads the pinned Firecracker CI kernel (`vmlinux-6.1.155`) for the arch and verifies its pinned SHA-256. |
| Smoke rootfs | Downloads the pinned CI Ubuntu 24.04 squashfs, adds `/usr/local/sbin/fc-smoke-init` and builds `smoke-rootfs.ext4` with `mkfs.ext4 -d` (no loop mount). Every build step is checked. The stamp file is written only after a successful build and records the inputs and the digest of the finished image. A failed, interrupted or since-damaged build therefore has no matching stamp: setup reports the rootfs missing and rebuilds it on the next run. |
| Networking | Checks `/dev/net/tun` and that the smoke subnet (`172.30.250.0/30`, override with `FC_SMOKE_NET=a.b.c`) is unused. Nothing persistent is configured: the smoke test creates its own tap device. Firecracker does not need a bridge. |
| Helper tools | Needs curl, tar, sha256sum, unsquashfs, mkfs.ext4, ip and ping. `--install-deps` installs missing ones with apt-get; otherwise they are reported. |

Everything goes under `FC_PREFIX` (default `/opt/lab-firecracker`, or
`--prefix DIR`). The scripts never write to `/usr/local/bin`, so an existing
Firecracker install is left alone and listed in the report. Pins and
checksums live in [fc-common.sh](fc-common.sh); to move to a new release,
update the version and both checksums there.

## What the smoke test checks

`fc-smoke-test.sh` copies the rootfs for this run, creates a tap device with
a /30 subnet and starts Firecracker with a config file. The guest boots with
`fc-smoke-init` as PID 1. That init prints `FC_SMOKE` markers on the serial
console, configures `eth0` and pings the host. It then waits 8 seconds while
the host pings it back, and reboots. With `reboot=k`, a guest reboot makes
Firecracker exit, which is the clean shutdown path on both architectures.

PASS requires all of these:
- the userspace marker on the console;
- guest-to-host and host-to-guest pings (skipped with `--no-net`);
- the shutdown marker;
- Firecracker exiting by itself with status 0 within `--timeout` (default 60 s).

On exit the script kills only the Firecracker PID it started, and only if
that process is still running. It then removes the tap device and the run
directory; `--keep` keeps the directory with `console.log` and
`vm-config.json`. A lock file makes a second concurrent run on the same prefix exit at once.
Runs as root, without the jailer. The jailer is installed for real
workloads.

## Raspberry Pi cluster (pi-01..pi-04)

Not yet run there: the cluster was down when this was written. The same two
commands should work unchanged on a 64-bit Pi OS or Ubuntu host. Check these
first:

- The OS must be 64-bit (`uname -m` = `aarch64`). The setup rejects other arches.
- `/dev/kvm` must exist. The 64-bit Raspberry Pi kernels build KVM in, so a
  missing device usually means a 32-bit kernel.
- The setup reports the host page size. The Pi 5's default kernel uses 16K
  pages. Nobody has tested this toolkit with 16K pages. If the smoke test
  fails there, boot the 4K-page kernel (`kernel=kernel8.img` in
  `/boot/firmware/config.txt`) and retry.
- Upstream Firecracker tests aarch64 only on AWS Graviton (GICv3). Pi boards
  have a GICv2 interrupt controller (GIC-400). Firecracker has GICv2 code,
  but the Pi is outside upstream testing. Treat the smoke test as the
  verdict and keep `--keep` logs from a failure.
- The aarch64 release and image checksums are pinned but have not been
  exercised on hardware yet.
