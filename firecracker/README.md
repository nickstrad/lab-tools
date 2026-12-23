# Firecracker host setup

Two bash scripts that prepare a Linux host to run Firecracker microVMs and
prove it works by booting one. They detect the architecture at runtime and
handle x86_64 and aarch64 without changes. On aarch64 the board needs an ARM
GIC: a Raspberry Pi 4 or 5 at minimum. The Pi 3 boards in the lab cluster
cannot run Firecracker (see below).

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
| Interrupt controller | Asks KVM, through a throwaway VM, whether it can create the in-kernel interrupt controller Firecracker requires: `KVM_CREATE_IRQCHIP` on x86_64, a virtual GICv3 or GICv2 on aarch64 (tested with `KVM_CREATE_DEVICE_TEST`, nothing is created). Without one Firecracker cannot start any VM, so the host is reported not ready. Uses perl for the ioctls; without perl the row says "not checked". |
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

## Raspberry Pi and other aarch64 boards

Firecracker on aarch64 always creates an in-kernel ARM GIC (GICv3, with
GICv2 as a fallback) and has no mode without one. Which Pi a host is decides
whether it can run Firecracker at all:

- **Raspberry Pi 3 and older (BCM2837 and earlier): cannot run Firecracker.**
  These SoCs have Broadcom interrupt controllers and no ARM GIC, so KVM has
  no virtual GIC to offer. No kernel or configuration change helps. The lab
  cluster, pi-01..pi-04, is four Pi 3 Model B (Rev 1.2) boards. On
  2026-12-23 the smoke test failed on all four with
  `Error creating the global interrupt controller ... No such device (os error 19)`.
  The cluster's result is FAIL for that hardware reason. Setup now detects
  this and reports `Ready: no` (Interrupt controller row) before any smoke
  test is attempted.
- **Raspberry Pi 4 and 5: the minimum.** Both carry a GIC-400 (GICv2).
  Firecracker has GICv2 code, but upstream tests aarch64 only on AWS
  Graviton (GICv3), so a Pi 4/5 is outside upstream testing. Treat the smoke
  test as the verdict and keep `--keep` logs from a failure.
- An arm64 server with GICv3 (Graviton, Ampere) is the tested path.

Check these too on a Pi 4/5:

- The OS must be 64-bit (`uname -m` = `aarch64`). The setup rejects other arches.
- `/dev/kvm` must exist. The 64-bit Raspberry Pi kernels build KVM in, so a
  missing device usually means a 32-bit kernel.
- The setup reports the host page size. The Pi 5's default kernel uses 16K
  pages. Nobody has tested this toolkit with 16K pages. If the smoke test
  fails there, boot the 4K-page kernel (`kernel=kernel8.img` in
  `/boot/firmware/config.txt`) and retry.

On the Pi 3 cluster the aarch64 release download, checksum checks and image
build all worked natively. Only the VM start fails, for the reason above.
