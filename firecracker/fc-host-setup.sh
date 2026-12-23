#!/usr/bin/env bash
# Prepare a Linux host (x86_64 or aarch64) to run Firecracker microVMs.
# Idempotent: each step checks its own result and skips work already done.
# Writes only under FC_PREFIX (default /opt/lab-firecracker).

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly SCRIPT_DIR
# shellcheck source=fc-common.sh
source "${SCRIPT_DIR}/fc-common.sh"

usage() {
    printf '%s\n' \
        'Usage: fc-host-setup.sh [--check] [--install-deps] [--prefix DIR]' \
        'Install a pinned Firecracker release, a guest kernel and a smoke-test rootfs,' \
        'check KVM and tap networking prerequisites, and print a capability report.' \
        '' \
        '  --check         Only report; change nothing on the host.' \
        '  --install-deps  apt-get install missing helper packages (curl, squashfs-tools,' \
        '                  e2fsprogs, iproute2). Without it, missing tools are reported.' \
        "  --prefix DIR    Install root (default ${FC_PREFIX}; env FC_PREFIX)." \
        '' \
        'Exit status: 0 when the host is ready for fc-smoke-test.sh, 1 when something' \
        'is missing (see the report), 2 for usage errors.'
}

check_only=false
install_deps=false
while (( $# )); do
    case "$1" in
        --check) check_only=true ;;
        --install-deps) install_deps=true ;;
        --prefix) [[ $# -ge 2 ]] || { usage >&2; exit 2; }; FC_PREFIX="$2"; shift ;;
        -h|--help) usage; exit 0 ;;
        *) printf 'Unknown argument: %s\n' "$1" >&2; usage >&2; exit 2 ;;
    esac
    shift
done

if ! "$check_only" && (( EUID != 0 )); then
    printf 'Run as root (sudo) to install, or use --check to report only.\n' >&2
    exit 2
fi

arch="$(fc_arch)" || exit 1
fc_paths "$arch"

# Report rows, printed in order at the end.
declare -a report_keys=()
declare -A report=()
missing=0
note() {
    local key="$1" value="$2"
    [[ -v "report[$key]" ]] || report_keys+=("$key")
    report[$key]="$value"
}
lack() {
    note "$1" "MISSING: $2"
    missing=$(( missing + 1 ))
}

# --- Helper tools -----------------------------------------------------------

declare -A tool_package=(
    [curl]=curl [tar]=tar [sha256sum]=coreutils [unsquashfs]=squashfs-tools
    [mkfs.ext4]=e2fsprogs [ip]=iproute2 [ping]=iputils-ping
)
missing_tools=()
check_tools() {
    missing_tools=()
    local tool
    for tool in curl tar sha256sum unsquashfs mkfs.ext4 ip ping; do
        command -v "$tool" >/dev/null || missing_tools+=("$tool")
    done
}
check_tools
if (( ${#missing_tools[@]} )) && "$install_deps" && ! "$check_only"; then
    if command -v apt-get >/dev/null; then
        packages=()
        for tool in "${missing_tools[@]}"; do packages+=("${tool_package[$tool]}"); done
        fc_log "Installing helper packages: ${packages[*]}"
        apt-get install -y --no-install-recommends "${packages[@]}"
        check_tools
    else
        fc_warn 'apt-get not found; install the missing tools with the host package manager.'
    fi
fi
has_tool() { command -v "$1" >/dev/null; }

# --- KVM --------------------------------------------------------------------

kvm="$(fc_kvm_status)"
case "$kvm" in
    ready) note 'KVM' "yes (/dev/kvm read/write as $(id -un))" ;;
    no-access)
        lack 'KVM' "/dev/kvm exists but is not read/write for $(id -un); add the user to the kvm group" ;;
    missing)
        if [[ "$arch" == x86_64 ]] && ! grep -qE '\b(vmx|svm)\b' /proc/cpuinfo; then
            lack 'KVM' 'no /dev/kvm and the CPU exposes no vmx/svm (nested virtualization off?)'
        else
            lack 'KVM' 'no /dev/kvm (kvm module not loaded, or the kernel lacks KVM)'
        fi ;;
esac
if [[ -n "${SUDO_USER:-}" && -e /dev/kvm ]] && ! id -nG "$SUDO_USER" | tr ' ' '\n' | grep -qx kvm; then
    note 'KVM (sudo user)' "${SUDO_USER} is not in the kvm group; non-root use needs: usermod -aG kvm ${SUDO_USER}"
fi

# The interrupt controller is checked here, before the smoke test, because
# without it Firecracker cannot start any VM, and the smoke test would only
# say "Userspace NOT REACHED".
if [[ "$kvm" == ready ]]; then
    irqchip_status=0
    irqchip="$(fc_irqchip_probe "$arch")" || irqchip_status=$?
    case "$irqchip_status" in
        0) note 'Interrupt controller' "$irqchip" ;;
        1) if [[ "$arch" == aarch64 ]]; then
               lack 'Interrupt controller' "KVM offers ${irqchip}. This SoC has no ARM GIC (for example Raspberry Pi 3 and older, BCM2837), so Firecracker cannot run on this host; see README"
           else
               lack 'Interrupt controller' "${irqchip}; Firecracker cannot start a VM on this host"
           fi ;;
        *) note 'Interrupt controller' "not checked (${irqchip}); the smoke test is the verdict" ;;
    esac
fi

page_size="$(getconf PAGESIZE)"
if [[ "$page_size" == 4096 ]]; then
    note 'Host page size' '4096'
else
    note 'Host page size' "${page_size} (untested with this toolkit; Raspberry Pi 5 defaults to 16K pages, see README)"
fi

# --- Firecracker and jailer ---------------------------------------------------

installed_version() {
    [[ -x "$1" ]] || return 1
    "$1" --version 2>/dev/null | sed -n '1s/^Firecracker //p'
}

install_firecracker() {
    local tgz="firecracker-${FC_VERSION}-${arch}.tgz"
    local work
    work="$(mktemp -d "${FC_PREFIX}/.download.XXXXXX")"
    fc_log "Downloading ${tgz}"
    if ! curl -fsSL --retry 3 -o "${work}/${tgz}" "${FC_RELEASE_URL}/${tgz}"; then
        rm -rf -- "$work"; fc_warn "Download failed: ${FC_RELEASE_URL}/${tgz}"; return 1
    fi
    if ! fc_sha256_ok "${work}/${tgz}" "${FC_TGZ_SHA256[$arch]}"; then
        rm -rf -- "$work"; fc_warn "Checksum mismatch for ${tgz}"; return 1
    fi
    # Each step is checked: bash ignores set -e inside this function (it is
    # called from an || list).
    local src="${work}/release-${FC_VERSION}-${arch}"
    if ! tar -xzf "${work}/${tgz}" -C "$work" \
        || ! mkdir -p -- "$FC_RELEASE_DIR" \
        || ! install -m 0755 "${src}/firecracker-${FC_VERSION}-${arch}" "${FC_RELEASE_DIR}/firecracker" \
        || ! install -m 0755 "${src}/jailer-${FC_VERSION}-${arch}" "${FC_RELEASE_DIR}/jailer"; then
        rm -rf -- "$work"; fc_warn "Installing ${tgz} failed"; return 1
    fi
    rm -rf -- "$work"
}

if ! "$check_only"; then
    mkdir -p -- "$FC_PREFIX" "$FC_BIN_DIR" "$FC_IMAGE_DIR" "$FC_RUN_DIR"
    if [[ "$(installed_version "${FC_RELEASE_DIR}/firecracker" || true)" != "$FC_VERSION" ]] \
        || [[ ! -x "${FC_RELEASE_DIR}/jailer" ]]; then
        if has_tool curl && has_tool tar; then
            install_firecracker || true
        fi
    fi
    if [[ -x "${FC_RELEASE_DIR}/firecracker" && -x "${FC_RELEASE_DIR}/jailer" ]]; then
        ln -sfn -- "${FC_RELEASE_DIR}/firecracker" "$FC_FIRECRACKER"
        ln -sfn -- "${FC_RELEASE_DIR}/jailer" "$FC_JAILER"
    fi
fi

fc_installed="$(installed_version "$FC_FIRECRACKER" || true)"
if [[ "$fc_installed" == "$FC_VERSION" ]]; then
    note 'Firecracker' "${fc_installed} (${FC_FIRECRACKER})"
else
    lack 'Firecracker' "pinned ${FC_VERSION} not installed at ${FC_FIRECRACKER}"
fi
jailer_installed=''
if [[ -x "$FC_JAILER" ]]; then
    jailer_installed="$("$FC_JAILER" --version 2>/dev/null | sed -n '1p' || true)"
fi
if [[ -n "$jailer_installed" ]]; then
    note 'Jailer' "${jailer_installed} (${FC_JAILER})"
else
    lack 'Jailer' "not installed at ${FC_JAILER}"
fi
other_fc="$(command -v firecracker || true)"
if [[ -n "$other_fc" && "$(readlink -f -- "$other_fc")" != "$(readlink -f -- "$FC_FIRECRACKER" 2>/dev/null || true)" ]]; then
    note 'Other install on PATH' "${other_fc} ($(installed_version "$other_fc" || printf 'unknown version')); left untouched"
fi

# --- Guest kernel -----------------------------------------------------------

fetch_pinned() {
    local url="$1" dest="$2" sha="$3"
    fc_sha256_ok "$dest" "$sha" && return 0
    fc_log "Downloading ${url##*/}"
    curl -fsSL --retry 3 -o "${dest}.part" "$url" || { rm -f -- "${dest}.part"; return 1; }
    if ! fc_sha256_ok "${dest}.part" "$sha"; then
        rm -f -- "${dest}.part"; fc_warn "Checksum mismatch for ${url}"; return 1
    fi
    mv -f -- "${dest}.part" "$dest"
}

if ! "$check_only" && has_tool curl; then
    fetch_pinned "${FC_CI_URL}/${arch}/${FC_KERNEL_NAME}" "$FC_KERNEL" "${FC_KERNEL_SHA256[$arch]}" || true
fi
if fc_sha256_ok "$FC_KERNEL" "${FC_KERNEL_SHA256[$arch]}"; then
    note 'Guest kernel' "${FC_KERNEL_NAME} (${FC_KERNEL})"
else
    lack 'Guest kernel' "${FC_KERNEL} absent or fails its checksum"
fi

# --- Smoke-test rootfs ------------------------------------------------------
# The upstream Ubuntu squashfs plus /usr/local/sbin/fc-smoke-init, which the
# smoke test boots as PID 1. The init prints markers on the serial console,
# configures eth0 from kernel command-line variables, pings the host, waits
# so the host can ping back, then reboots; with reboot=k the guest reboot
# makes Firecracker exit, which is the clean shutdown path on both arches.

smoke_init() {
    cat <<'INIT'
#!/bin/sh
# fc-smoke-init: PID 1 for the lab-tools Firecracker smoke test.
# Kernel command-line variables fc_ip, fc_host and fc_hold arrive as environment.
PATH=/usr/sbin:/usr/bin:/sbin:/bin
mount -t proc proc /proc 2>/dev/null
mount -t sysfs sysfs /sys 2>/dev/null
mount -t devtmpfs devtmpfs /dev 2>/dev/null
echo "FC_SMOKE userspace-reached kernel=$(uname -r) arch=$(uname -m) pid=$$"
if [ -n "$fc_ip" ] && ip link show eth0 >/dev/null 2>&1; then
    ip link set lo up
    ip addr add "$fc_ip" dev eth0
    ip link set eth0 up
    if ping -c 3 -W 2 "$fc_host" >/dev/null 2>&1; then
        echo "FC_SMOKE guest-ping-ok host=$fc_host"
    else
        echo "FC_SMOKE guest-ping-failed host=$fc_host"
    fi
else
    echo "FC_SMOKE network-skipped"
fi
echo "FC_SMOKE holding ${fc_hold:-5}s"
sleep "${fc_hold:-5}"
echo "FC_SMOKE shutdown"
sync
echo b > /proc/sysrq-trigger
sleep 10
INIT
}

# The stamp is the record of a successful build, and nothing else writes it.
# Line 1 names the inputs (squashfs and init digests); line 2 is the digest of
# the finished image. build_rootfs removes the stamp before it touches the
# image and writes it only after every step has succeeded, so an image from a
# failed, interrupted or since-damaged build never matches and is rebuilt on
# the next run. The function checks each step itself: called from an `if` or
# an `||` list, bash ignores set -e inside it.
rootfs_inputs="v2 squashfs=${FC_SQUASHFS_SHA256[$arch]} init=$(smoke_init | sha256sum | cut -d' ' -f1)"

rootfs_build_failed() {
    fc_warn "Smoke rootfs build failed: $1"
    [[ -n "${work:-}" ]] && rm -rf -- "$work"
    rm -f -- "${FC_ROOTFS}.part" "${FC_ROOTFS_STAMP}.part"
    return 1
}

build_rootfs() {
    local work='' tree size_mib image_sha
    rm -f -- "$FC_ROOTFS_STAMP" || { rootfs_build_failed "cannot remove ${FC_ROOTFS_STAMP}"; return 1; }
    work="$(mktemp -d "${FC_PREFIX}/.rootfs.XXXXXX")" || { rootfs_build_failed 'mktemp'; return 1; }
    tree="${work}/root"
    fc_log 'Unpacking the guest root filesystem'
    unsquashfs -q -n -d "$tree" "$FC_SQUASHFS" >/dev/null \
        || { rootfs_build_failed "unsquashfs ${FC_SQUASHFS}"; return 1; }
    [[ -x "${tree}/bin/sh" ]] || { rootfs_build_failed 'unpacked tree has no /bin/sh'; return 1; }
    if ! { install -d -m 0755 "${tree}/usr/local/sbin" \
            && smoke_init > "${tree}/usr/local/sbin/fc-smoke-init" \
            && chmod 0755 "${tree}/usr/local/sbin/fc-smoke-init"; }; then
        rootfs_build_failed 'writing fc-smoke-init'; return 1
    fi
    size_mib="$(du -sm -- "$tree" | cut -f1)" || size_mib=''
    [[ "$size_mib" =~ ^[0-9]+$ ]] || { rootfs_build_failed 'measuring the unpacked tree'; return 1; }
    size_mib=$(( size_mib + 256 ))
    fc_log "Building ${FC_ROOTFS} (${size_mib} MiB)"
    if ! { rm -f -- "${FC_ROOTFS}.part" \
            && truncate -s "${size_mib}M" -- "${FC_ROOTFS}.part" \
            && mkfs.ext4 -q -F -L fcsmoke -d "$tree" "${FC_ROOTFS}.part" "${size_mib}M" \
            && sync -- "${FC_ROOTFS}.part"; }; then
        rootfs_build_failed "mkfs.ext4 ${FC_ROOTFS}.part"; return 1
    fi
    image_sha="$(sha256sum -- "${FC_ROOTFS}.part" | cut -d' ' -f1)" || image_sha=''
    [[ "$image_sha" =~ ^[0-9a-f]{64}$ ]] || { rootfs_build_failed 'hashing the image'; return 1; }
    mv -f -- "${FC_ROOTFS}.part" "$FC_ROOTFS" \
        || { rootfs_build_failed "installing ${FC_ROOTFS}"; return 1; }
    if ! { printf '%s\nimage=%s\n' "$rootfs_inputs" "$image_sha" > "${FC_ROOTFS_STAMP}.part" \
            && sync -- "${FC_ROOTFS_STAMP}.part" \
            && mv -f -- "${FC_ROOTFS_STAMP}.part" "$FC_ROOTFS_STAMP"; }; then
        rootfs_build_failed "writing ${FC_ROOTFS_STAMP}"; return 1
    fi
    rm -rf -- "$work"
    return 0
}

# Current only if the stamp names today's inputs and the image still has the
# digest recorded when it was built.
rootfs_current() {
    [[ -f "$FC_ROOTFS" && -f "$FC_ROOTFS_STAMP" ]] || return 1
    local inputs='' image=''
    { IFS= read -r inputs; IFS= read -r image; } < "$FC_ROOTFS_STAMP" || true
    [[ "$inputs" == "$rootfs_inputs" && "$image" == image=* ]] || return 1
    fc_sha256_ok "$FC_ROOTFS" "${image#image=}"
}

rootfs_ok=false
rootfs_current && rootfs_ok=true
if ! "$check_only" && ! "$rootfs_ok"; then
    if has_tool curl && has_tool unsquashfs && has_tool mkfs.ext4; then
        if fetch_pinned "${FC_CI_URL}/${arch}/${FC_SQUASHFS_NAME}" "$FC_SQUASHFS" "${FC_SQUASHFS_SHA256[$arch]}"; then
            build_rootfs && rootfs_current && rootfs_ok=true
        fi
    fi
fi
if "$rootfs_ok"; then
    note 'Smoke rootfs' "${FC_SQUASHFS_NAME} + fc-smoke-init (${FC_ROOTFS})"
elif [[ -f "$FC_ROOTFS" ]]; then
    lack 'Smoke rootfs' "${FC_ROOTFS} is not from a successful build of the current inputs; rerun setup to rebuild it"
else
    lack 'Smoke rootfs' "${FC_ROOTFS} not built"
fi

# --- Networking prerequisites -----------------------------------------------
# The smoke test creates and removes its own tap device; nothing persistent
# is configured here. Bridges are optional for Firecracker and not required.

if [[ -c /dev/net/tun ]]; then
    note 'TUN/TAP' '/dev/net/tun present'
else
    lack 'TUN/TAP' '/dev/net/tun missing (load the tun module)'
fi
if has_tool ip; then
    in_use="$(ip -o -4 addr show | awk -v net="${FC_SMOKE_NET}." 'index($4, net) == 1 {print $2}')"
    if [[ -z "$in_use" ]]; then
        note 'Smoke subnet' "${FC_SMOKE_NET}.0/30 free"
    else
        lack 'Smoke subnet' "${FC_SMOKE_NET}.0/30 overlaps addresses on ${in_use//$'\n'/, }; set FC_SMOKE_NET"
    fi
fi

if (( ${#missing_tools[@]} )); then
    lack 'Helper tools' "${missing_tools[*]} (rerun with --install-deps)"
else
    note 'Helper tools' 'all present'
fi

# --- Capability report ------------------------------------------------------

printf '\nFirecracker host capability report (%s)\n' "$(hostname)"
printf '  %-22s %s\n' 'Architecture' "$arch" 'Host kernel' "$(uname -r)" 'Pinned release' "$FC_VERSION" 'Prefix' "$FC_PREFIX"
for key in "${report_keys[@]}"; do
    printf '  %-22s %s\n' "$key" "${report[$key]}"
done
if (( missing == 0 )); then
    printf '\nReady: yes. Next: sudo %s/fc-smoke-test.sh\n' "$SCRIPT_DIR"
    exit 0
fi
printf '\nReady: no (%d item(s) missing; see MISSING above).\n' "$missing"
exit 1
