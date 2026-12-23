#!/usr/bin/env bash
# Shared pins, paths and helpers for fc-host-setup.sh and fc-smoke-test.sh.
# Source this file; do not run it.
# shellcheck disable=SC2034  # variables are used by the sourcing scripts

# Pinned Firecracker release. Checksums are the published
# firecracker-<version>-<arch>.tgz.sha256.txt values.
readonly FC_VERSION='v1.19.0'
readonly FC_RELEASE_URL="https://github.com/firecracker-microvm/firecracker/releases/download/${FC_VERSION}"
declare -rA FC_TGZ_SHA256=(
    [x86_64]='400ed33374acad0ab938d0462bfcc4b86a972ea0ae36c8caaab2cf9dc9df5d4a'
    [aarch64]='73ff6d342a3a318c8c233325dbcbc422ee40713ea174d53c190bf76cd2f6d19d'
)

# Pinned guest kernel and root filesystem from the Firecracker CI bucket
# (the images the upstream getting-started guide uses).
readonly FC_CI_URL='https://s3.amazonaws.com/spec.ccfc.min/firecracker-ci/v1.15'
readonly FC_KERNEL_NAME='vmlinux-6.1.155'
readonly FC_SQUASHFS_NAME='ubuntu-24.04.squashfs'
declare -rA FC_KERNEL_SHA256=(
    [x86_64]='e20e46d0c36c55c0d1014eb20576171b3f3d922260d9f792017aeff53af3d4f2'
    [aarch64]='e3544b10603acbf3db492cb52e000d22ba202cb4b63b9add027565683e11c591'
)
declare -rA FC_SQUASHFS_SHA256=(
    [x86_64]='68321e0482baeb3844dafe8a6b08a6902401a7afc41fbfd8c3d9ea08aadd244f'
    [aarch64]='0efb6a3ff2982baa6ca7e3d940966516ba7ddd2df5deb3e6c2161d369a15d608'
)

# Everything this toolkit writes lives under FC_PREFIX. It never touches
# /usr/local/bin or any other Firecracker install already on the host.
FC_PREFIX="${FC_PREFIX:-/opt/lab-firecracker}"

# Smoke-test network: a /30 on a tap device the smoke test creates and
# removes. Override FC_SMOKE_NET if 172.30.250.0/30 is in use on a host.
FC_SMOKE_NET="${FC_SMOKE_NET:-172.30.250}"

fc_arch() {
    local machine
    machine="$(uname -m)"
    case "$machine" in
        x86_64|amd64) printf 'x86_64\n' ;;
        aarch64|arm64) printf 'aarch64\n' ;;
        *) printf 'Unsupported architecture: %s (Firecracker supports x86_64 and aarch64)\n' "$machine" >&2
           return 1 ;;
    esac
}

fc_paths() {
    local arch="$1"
    FC_RELEASE_DIR="${FC_PREFIX}/releases/${FC_VERSION}"
    FC_BIN_DIR="${FC_PREFIX}/bin"
    FC_FIRECRACKER="${FC_BIN_DIR}/firecracker"
    FC_JAILER="${FC_BIN_DIR}/jailer"
    FC_IMAGE_DIR="${FC_PREFIX}/images/${arch}"
    FC_KERNEL="${FC_IMAGE_DIR}/${FC_KERNEL_NAME}"
    FC_SQUASHFS="${FC_IMAGE_DIR}/${FC_SQUASHFS_NAME}"
    FC_ROOTFS="${FC_IMAGE_DIR}/smoke-rootfs.ext4"
    FC_ROOTFS_STAMP="${FC_ROOTFS}.stamp"
    FC_RUN_DIR="${FC_PREFIX}/runs"
    FC_LOCK="${FC_PREFIX}/smoke.lock"
}

fc_kvm_status() {
    if [[ ! -e /dev/kvm ]]; then
        printf 'missing\n'
    elif [[ -r /dev/kvm && -w /dev/kvm ]]; then
        printf 'ready\n'
    else
        printf 'no-access\n'
    fi
}

fc_sha256_ok() {
    local file="$1" expected="$2"
    [[ -f "$file" ]] && [[ "$(sha256sum -- "$file" | cut -d' ' -f1)" == "$expected" ]]
}

fc_log() {
    printf '[fc] %s\n' "$*"
}

fc_warn() {
    printf '[fc] WARNING: %s\n' "$*" >&2
}

# Ask KVM whether it can give a VM the interrupt controller Firecracker needs.
# Firecracker always uses an in-kernel one: on x86_64 KVM_CREATE_IRQCHIP, on
# aarch64 a virtual GICv3, or GICv2 as its fallback. SoCs without an ARM GIC
# (Raspberry Pi 3 and older, BCM2837) have no virtual GIC, and Firecracker
# then fails with "Error creating the global interrupt controller ... No such
# device". bash cannot issue ioctls, so perl does: it creates a throwaway VM
# (closed on exit) and, on aarch64, only tests device creation
# (KVM_CREATE_DEVICE_TEST). Needs read/write access to /dev/kvm.
# Prints one line. Status 0: supported; 1: not supported; 3: could not probe.
fc_irqchip_probe() {
    local arch="$1"
    if ! command -v perl >/dev/null; then
        printf 'perl not found\n'; return 3
    fi
    perl -e '
        use strict; use warnings;
        my $arch = shift;
        sub out { print "$_[1]\n"; exit $_[0]; }
        open(my $kvm, "+<", "/dev/kvm") or out(3, "cannot open /dev/kvm: $!");
        my $vmfd = ioctl($kvm, 0xAE01, 0);                       # KVM_CREATE_VM
        defined $vmfd or out(3, "KVM_CREATE_VM failed: $!");
        open(my $vm, "+<&=", int($vmfd)) or out(3, "cannot use the VM fd: $!");
        if ($arch eq "x86_64") {
            defined ioctl($vm, 0xAE60, 0)                        # KVM_CREATE_IRQCHIP
                and out(0, "in-kernel irqchip (KVM_CREATE_IRQCHIP)");
            out(1, "KVM_CREATE_IRQCHIP failed: $!");
        }
        my @tried;
        for my $gic ([7, "GICv3"], [5, "GICv2"]) {               # KVM_DEV_TYPE_ARM_VGIC_V3 / _V2
            my $dev = pack("LLL", $gic->[0], 0, 1);              # type, fd, KVM_CREATE_DEVICE_TEST
            defined ioctl($vm, 0xC00CAEE0, $dev)                 # KVM_CREATE_DEVICE
                and out(0, "virtual $gic->[1]");
            push @tried, "$gic->[1]: $!";
        }
        out(1, "no virtual GIC (" . join("; ", @tried) . ")");
    ' "$arch"
}
