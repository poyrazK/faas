#!/usr/bin/env bash
# Boot real sandbox sessions and prove root inside one stays there: no kernel
# code, no spoofed address, no host service, no other session, no foreign
# vsock channel (ADR-20261027090013 §10). Run as root on an x86_64 KVM host.
#
#   test-sandbox-isolation.sh --bin DIR --work DIR
#
# --bin   firecracker, jailer, vmlinux, vmmd, guest-init and fcvm.metal.test
#         (`make sandbox-isolation-binaries BIN=DIR` builds the last three)
# --work  a private directory on the disk that holds the jail; removed after
#
# The host acceptance lock is held for the run, and the run stops if another
# session's Firecracker VMs are up. The host's Gregale firewall table is
# replaced during the test and put back.
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
bin="" work=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --bin) bin=${2:?}; shift 2 ;;
    --work) work=${2:?}; shift 2 ;;
    *) sed -n '2,16p' "$0" >&2; exit 2 ;;
  esac
done
[[ -n $bin && -n $work ]] || { sed -n '2,16p' "$0" >&2; exit 2; }
[[ $EUID == 0 ]] || { echo "sandbox-isolation: run as root" >&2; exit 2; }
[[ ! -e $work ]] || { echo "sandbox-isolation: $work already exists" >&2; exit 2; }
[[ -r /dev/kvm && -w /dev/kvm ]] || { echo "sandbox-isolation: no /dev/kvm" >&2; exit 1; }
bin=$(cd "$bin" && pwd)
for f in firecracker jailer vmlinux vmmd guest-init fcvm.metal.test; do
  [[ -s $bin/$f ]] || { echo "sandbox-isolation: $bin/$f is missing" >&2; exit 2; }
done

exec 9>/var/lock/faas-builder-acceptance.lock
flock -w "${LOCK_WAIT_S:-900}" 9 || { echo "sandbox-isolation: acceptance lock held" >&2; exit 75; }
# VM slots, jail uids and the host firewall are shared with a live node.
for service in faas-vmmd faas-schedd faas-imaged faas-builderd faas-gatewayd-internal faas-gatewayd-public; do
  if systemctl is-active --quiet "$service"; then
    echo "sandbox-isolation: $service is active; use a drained host" >&2
    exit 1
  fi
done
for exe in /proc/[0-9]*/exe; do
  target=$(readlink "$exe" 2>/dev/null || true)
  if [[ ${target##*/} == firecracker* ]]; then
    echo "sandbox-isolation: another session's Firecracker VMs are running" >&2
    exit 75
  fi
done

mkdir -p "$work/tmp" "$work/jail"
work=$(cd "$work" && pwd)
# The test puts the firewall back itself, unless it is killed or times out.
{
  printf 'table inet faas\ndelete table inet faas\n'
  if nft list table inet faas >/dev/null 2>&1; then nft list table inet faas; fi
} > "$work/firewall.nft"
nft -c -f "$work/firewall.nft" || { echo "sandbox-isolation: the host firewall would not load back" >&2; rm -rf --one-file-system "$work"; exit 1; }
# shellcheck disable=SC2329 # run by the EXIT trap
cleanup() {
  nft -f "$work/firewall.nft" || { echo "sandbox-isolation: restore the host firewall from $work/firewall.nft" >&2; return; }
  if ! findmnt -rn -o TARGET | grep -q "^$work/"; then
    rm -rf --one-file-system "$work"
  else
    echo "sandbox-isolation: mounts remain under $work; kept" >&2
  fi
}
trap cleanup EXIT

# The published agent base with this checkout's guest-init.
base_digest=${AGENT_BASE_DIGEST:-sha256:dedc4f2fd5781ad3591bce3943af806fe75902d48b498c3b6a1c98317ef52229}
python3 -I "$repo_root/scripts/experiments/agent-runs/memory/oci_pull.py" ghcr.io poyrazk/agent-base "$base_digest" "$work/rootfs" | tail -1
rm -f "$work/rootfs/sbin/init" "$work/rootfs/etc/resolv.conf"
install -m 0755 "$bin/guest-init" "$work/rootfs/sbin/init"
for d in dev overlay proc run sys sys/fs/cgroup tmp etc/faas input work/output; do mkdir -p "$work/rootfs/$d"; done
chown -R 1000:1000 "$work/rootfs/work"
truncate -s "$(($(du -sm "$work/rootfs" | cut -f1) * 5 / 4 + 256))M" "$work/agent-base.ext4"
mkfs.ext4 -q -O '^has_journal' -d "$work/rootfs" -L agent-base -F "$work/agent-base.ext4"
rm -rf --one-file-system "$work/rootfs"

fc_version=$("$bin/firecracker" --version | sed -n '1s/^Firecracker v//p')
echo "sandbox-isolation: Firecracker $fc_version, kernel $(sha256sum "$bin/vmlinux" | cut -c1-12)"
tests='TestMetalSandboxRootStaysInsideTheVM TestMetalSandboxReachesNoHostServiceOrNeighbour'
# Pause and resume of one session, with a command that keeps it awake
# (ADR-20261227143703 amendment 1).
tests+=' TestMetalSandboxPauseAndResume'
# The same tests again inside faas-vmmd.service's sandbox, as a node runs them,
# and what that sandbox must refuse.
tests+=' TestVMMDUnitRefusesHostTakeover TestMetalSandboxIsolationUnderVMMDUnit TestMetalSnapshotRestoreUnderVMMDUnit'
# The unit hides /home, where a CI checkout and its binaries are, and lists
# these directories as writable only when they exist.
mkdir "$work/bin"
cp "$bin"/{firecracker,jailer,vmlinux,guest-init,vmmd,fcvm.metal.test} "$work/bin/"
bin=$work/bin
mkdir -p /run/faas /run/netns /srv/fc
rc=0
env PATH="$bin:$PATH" TMPDIR="$work/tmp" FAAS_TEST_JAIL_BASE="$work/jail" FAAS_TEST_KERNEL="$bin/vmlinux" \
  FAAS_TEST_FC_VERSION="$fc_version" FAAS_TEST_AGENT_RUN_BASE="$work/agent-base.ext4" FAAS_TEST_VMMD_BINARY="$bin/vmmd" \
  "$bin/fcvm.metal.test" -test.count=1 -test.v -test.timeout 30m -test.run "^(${tests// /|})\$" 2>&1 | tee "$work/metal.log" || rc=$?
# A skipped or renamed test must not read as a pass.
for name in $tests; do
  grep -q -- "^--- PASS: $name " "$work/metal.log" || { echo "sandbox-isolation: $name did not pass" >&2; rc=1; }
done
bash "$repo_root/deploy/scripts/leakcheck.sh" || rc=1
# leakcheck knows only the node's own jail path.
shopt -s nullglob
for leaked in "$work"/jail/firecracker*/*/; do
  echo "sandbox-isolation: LEAK: jail $leaked" >&2; rc=1
done
if findmnt -rn -o TARGET | grep "^$work/"; then
  echo "sandbox-isolation: LEAK: the mounts above" >&2; rc=1
fi
exit "$rc"
