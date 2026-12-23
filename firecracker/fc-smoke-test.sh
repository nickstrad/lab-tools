#!/usr/bin/env bash
# Boot one Firecracker microVM from the kernel and rootfs that
# fc-host-setup.sh prepared, confirm it reaches userspace and answers on its
# tap network, and confirm it shuts itself down cleanly.
# Everything it creates (tap device, run directory, VM process) is removed on exit.

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
readonly SCRIPT_DIR
# shellcheck source=fc-common.sh
source "${SCRIPT_DIR}/fc-common.sh"

usage() {
    printf '%s\n' \
        'Usage: fc-smoke-test.sh [--no-net] [--keep] [--timeout SECONDS] [--prefix DIR]' \
        'Boot one microVM and check: userspace reached, guest<->host ping, clean shutdown.' \
        '' \
        '  --no-net         Boot without a network interface (skips the ping checks).' \
        '  --keep           Keep the run directory (console log, config) afterwards.' \
        '  --timeout SECS   Seconds to wait for the guest to shut down (default 60).' \
        "  --prefix DIR     Install root used by fc-host-setup.sh (default ${FC_PREFIX})." \
        '' \
        'Exit status: 0 PASS, 1 FAIL, 2 usage or missing prerequisites.'
}

use_net=true
keep=false
timeout=60
while (( $# )); do
    case "$1" in
        --no-net) use_net=false ;;
        --keep) keep=true ;;
        --timeout) [[ $# -ge 2 && "$2" =~ ^[0-9]+$ ]] || { usage >&2; exit 2; }; timeout="$2"; shift ;;
        --prefix) [[ $# -ge 2 ]] || { usage >&2; exit 2; }; FC_PREFIX="$2"; shift ;;
        -h|--help) usage; exit 0 ;;
        *) printf 'Unknown argument: %s\n' "$1" >&2; usage >&2; exit 2 ;;
    esac
    shift
done

if (( EUID != 0 )); then
    printf 'Run as root (sudo): the smoke test creates a tap device.\n' >&2
    exit 2
fi

arch="$(fc_arch)" || exit 2
fc_paths "$arch"

prereq_fail() {
    printf 'Not ready: %s\nRun: sudo %s/fc-host-setup.sh\n' "$1" "$SCRIPT_DIR" >&2
    exit 2
}
[[ "$(fc_kvm_status)" == ready ]] || prereq_fail '/dev/kvm is missing or not read/write'
[[ -x "$FC_FIRECRACKER" ]] || prereq_fail "no Firecracker at ${FC_FIRECRACKER}"
fc_sha256_ok "$FC_KERNEL" "${FC_KERNEL_SHA256[$arch]}" || prereq_fail "guest kernel ${FC_KERNEL}"
# fc-host-setup.sh writes the stamp only after a successful build; its last
# line is the digest of the image that build produced.
rootfs_digest="$(sed -n 's/^image=//p' -- "$FC_ROOTFS_STAMP" 2>/dev/null || true)"
if [[ -z "$rootfs_digest" ]] || ! fc_sha256_ok "$FC_ROOTFS" "$rootfs_digest"; then
    prereq_fail "smoke rootfs ${FC_ROOTFS} is missing or not from a successful build"
fi
if "$use_net"; then
    [[ -c /dev/net/tun ]] || prereq_fail '/dev/net/tun is missing'
fi

# One smoke test at a time per prefix: the tap subnet is fixed.
mkdir -p -- "$FC_RUN_DIR"
exec {lock_fd}>"$FC_LOCK"
flock -n "$lock_fd" || { printf 'Another smoke test holds %s\n' "$FC_LOCK" >&2; exit 2; }

run_dir="$(mktemp -d "${FC_RUN_DIR}/smoke-$(date -u +%Y%m%dT%H%M%SZ)-XXXX")"
console="${run_dir}/console.log"
api_sock="${run_dir}/firecracker.sock"
pid_file="${run_dir}/firecracker.pid"
tap="fcsmk$$"
tap="${tap:0:15}"
host_ip="${FC_SMOKE_NET}.1"
guest_ip="${FC_SMOKE_NET}.2"
tap_created=false
vm_pid=''

# shellcheck disable=SC2317  # invoked through the EXIT trap
cleanup() {
    local status=$?
    # Kill only the exact PID this script started, and only if still running.
    if [[ -n "$vm_pid" ]] && kill -0 "$vm_pid" 2>/dev/null; then
        kill -TERM "$vm_pid" 2>/dev/null || true
        sleep 1
        if kill -0 "$vm_pid" 2>/dev/null; then
            kill -KILL "$vm_pid" 2>/dev/null || true
        fi
    fi
    if "$tap_created"; then
        ip link del "$tap" 2>/dev/null || true
    fi
    if "$keep"; then
        printf 'Run directory kept: %s\n' "$run_dir"
    else
        rm -rf -- "$run_dir"
    fi
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

if "$use_net"; then
    if ip -o -4 addr show | awk -v net="${FC_SMOKE_NET}." 'index($4, net) == 1 {found=1} END {exit !found}'; then
        prereq_fail "${FC_SMOKE_NET}.0/30 is already in use on this host; set FC_SMOKE_NET"
    fi
    ip tuntap add dev "$tap" mode tap
    tap_created=true
    ip addr add "${host_ip}/30" dev "$tap"
    ip link set "$tap" up
fi

# Per-run writable copy: the prepared rootfs stays pristine.
cp --reflink=auto --sparse=always -- "$FC_ROOTFS" "${run_dir}/rootfs.ext4"

boot_args="console=ttyS0 reboot=k panic=1 init=/usr/local/sbin/fc-smoke-init fc_hold=8"
network_json=''
if "$use_net"; then
    boot_args+=" fc_ip=${guest_ip}/30 fc_host=${host_ip}"
    network_json=$(printf ',\n  "network-interfaces": [{"iface_id": "eth0", "guest_mac": "06:00:ac:1e:fa:02", "host_dev_name": "%s"}]' "$tap")
fi
cat > "${run_dir}/vm-config.json" <<JSON
{
  "boot-source": {"kernel_image_path": "${FC_KERNEL}", "boot_args": "${boot_args}"},
  "drives": [{"drive_id": "rootfs", "path_on_host": "${run_dir}/rootfs.ext4", "is_root_device": true, "is_read_only": false}],
  "machine-config": {"vcpu_count": 1, "mem_size_mib": 256}${network_json}
}
JSON

fc_log "Firecracker $("$FC_FIRECRACKER" --version 2>/dev/null | sed -n '1s/^Firecracker //p') on ${arch}; booting ${FC_KERNEL_NAME}"
"$FC_FIRECRACKER" --api-sock "$api_sock" --config-file "${run_dir}/vm-config.json" \
    </dev/null >"$console" 2>&1 &
vm_pid=$!
printf '%s\n' "$vm_pid" > "$pid_file"
fc_log "VM pid ${vm_pid}; console ${console}"

host_ping=skipped
started=$SECONDS
while kill -0 "$vm_pid" 2>/dev/null && (( SECONDS - started < timeout )); do
    if "$use_net" && [[ "$host_ping" == skipped ]] && grep -q 'FC_SMOKE holding' "$console"; then
        if ping -c 3 -W 2 -I "$tap" "$guest_ip" >/dev/null 2>&1; then host_ping=ok; else host_ping=failed; fi
    fi
    sleep 0.5
done

clean_exit=false
vm_status=''
if kill -0 "$vm_pid" 2>/dev/null; then
    fc_warn "VM still running after ${timeout}s; stopping pid ${vm_pid}"
else
    vm_status=0
    wait "$vm_pid" || vm_status=$?
    vm_pid=''
    [[ "$vm_status" == 0 ]] && clean_exit=true
fi

marker() { grep -m1 "$1" "$console" | tr -d '\r' || true; }
userspace="$(marker 'FC_SMOKE userspace-reached')"
guest_ping="$(marker 'FC_SMOKE guest-ping-')"
shutdown_seen="$(marker 'FC_SMOKE shutdown')"

printf '\nFirecracker smoke test (%s, %s)\n' "$(hostname)" "$arch"
printf '  %-18s %s\n' 'Userspace' "${userspace:-NOT REACHED}"
if "$use_net"; then
    printf '  %-18s %s\n' 'Guest -> host ping' "${guest_ping:-no result}" 'Host -> guest ping' "$host_ping"
fi
printf '  %-18s %s\n' 'Shutdown' "$( $clean_exit && printf 'clean (guest reboot, firecracker exit 0)' || printf 'NOT clean (exit status %s)' "${vm_status:-still running}")"

pass=true
[[ -n "$userspace" && -n "$shutdown_seen" ]] && "$clean_exit" || pass=false
if "$use_net"; then
    [[ "$guest_ping" == *guest-ping-ok* && "$host_ping" == ok ]] || pass=false
fi
if "$pass"; then
    printf '\nResult: PASS\n'
    exit 0
fi
printf '\nResult: FAIL. Last console lines:\n'
tail -n 25 -- "$console" | sed 's/^/  | /'
exit 1
