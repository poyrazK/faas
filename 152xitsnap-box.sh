#!/usr/bin/env bash
# exit snapshots metal check (ADR-20261227155200), branch feat/exit-snapshots
set -uo pipefail
sha=d6837e655f1803c5ae4c9c4a38cd073844c56737
dir=/srv/fc/exitsnap; src=$dir/src; jail=/srv/fc/exitsnap-jail
export PATH=/usr/local/go1.26.12/bin:$PATH GOTOOLCHAIN=local GOTMPDIR=$dir/gotmp
step() { echo "== $(date +%T) $*"; }
sudo mkdir -p "$dir" && sudo chown ubuntu:ubuntu "$dir"; mkdir -p "$src" "$dir/bin" "$dir/leakcheck" "$dir/gotmp"
cd "$src" || exit 1
step source
[ -d .git ] || git init -q
git fetch -q --depth 1 https://github.com/poyrazK/faas "$sha" && git checkout -qf FETCH_HEAD || exit 1
cp deploy/scripts/leakcheck.sh deploy/scripts/leakcheck_native_loops.py "$dir/leakcheck/"
step build
[ -x "$dir/bin/fcvm.metal.test" ] || nice go test -c -p 2 -vet=off -tags metal -ldflags='-s -w' -gcflags=-dwarf=false -o "$dir/bin/fcvm.metal.test" ./pkg/fcvm || exit 1
step base
sudo cp --reflink=always /srv/fc/recipes/agent-base.ext4 "$dir/agent-base.ext4" || exit 1
step run
sudo rm -rf "$jail" "$dir/work" && sudo mkdir -p "$jail" "$dir/work"
cd /srv/fc || exit 1
sudo timeout 5400 bash -s "$dir" "$jail" <<'EOF'
set -uo pipefail
dir=$1 jail=$2
exec 9>/var/lock/faas-builder-acceptance.lock
flock -w 3600 9 || { echo "acceptance lock held"; exit 75; }
for exe in /proc/[0-9]*/exe; do
  t=$(readlink "$exe" 2>/dev/null || true)
  [[ ${t##*/} == firecracker* ]] && { echo "another session's Firecracker VMs are running"; exit 75; }
done
echo "-- leakcheck before"; bash "$dir/leakcheck/leakcheck.sh" 2>&1 | tail -5
env TMPDIR="$dir/work" FAAS_TEST_JAIL_BASE="$jail" FAAS_TEST_KERNEL=/srv/fc/kernel/1.10.0 FAAS_TEST_FC_VERSION=1.10.0 \
  FAAS_TEST_AGENT_RUN_BASE="$dir/agent-base.ext4" \
  "$dir/bin/fcvm.metal.test" -test.count=1 -test.v -test.timeout 20m \
  -test.run '^TestMetalSandbox(ExitSnapshot|FilesystemPause|DiskOnlyStart)$' 2>&1 \
  | grep -v "VsockError(EmptyQueue)" | grep -E -- "^(=== RUN|--- |PASS|FAIL|ok|panic)|_test.go:[0-9]+:|survived|lost" | tail -80
rc=${PIPESTATUS[0]}
echo "-- leakcheck after"; bash "$dir/leakcheck/leakcheck.sh" 2>&1 | tail -15; echo "leakcheck rc=${PIPESTATUS[0]}"
rm -rf --one-file-system "$dir/work" "$jail"
echo "rc=$rc"; exit "$rc"
EOF
echo "exit=$?"; step done
