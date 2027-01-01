#!/usr/bin/env bash
# Native managed PostgreSQL (ADR-1027) on real database VMs: the guest and VM
# runtime, its RPCs, the scheduler, the proxy, the driver with provider qualification,
# vmmd in database mode, and the API end to end. A skipped test fails the run:
# these suites skip without their settings, which hides that they never ran.
# pgproxyd's systemd test is not here: it installs units on the host.
#
# Needs root on x86_64 Linux with KVM, about 12 GB free under
# FAAS_DBVM_WORKDIR, and DATABASE_URL naming a disposable PostgreSQL 16
# database. usage: test-database-metal.sh [suite...]
set -euo pipefail
: "${DATABASE_URL:?name a disposable PostgreSQL 16 database}"
: "${FAAS_DBVM_WORKDIR:?name a directory on the data disk, at most 14 characters}"
if [ "$(uname -s)-$(uname -m)" != Linux-x86_64 ] || [ "$(id -u)" != 0 ] || [ ! -r /dev/kvm ]; then
  echo 'Database VM tests need root on x86_64 Linux with KVM.' >&2
  exit 1
fi
# Jail relay sockets sit under the work directory and must fit in 107 bytes.
if [ "${#FAAS_DBVM_WORKDIR}" -gt 14 ]; then
  echo "FAAS_DBVM_WORKDIR is too long for the jail sockets: $FAAS_DBVM_WORKDIR" >&2
  exit 1
fi
root=$(cd "$(dirname "$0")/.." && pwd)
go=${GO:-go}
out=${FAAS_DBVM_LOGS:-$FAAS_DBVM_WORKDIR/logs}
bin=$FAAS_DBVM_WORKDIR/bin
mkdir -p "$out" "$bin" "$FAAS_DBVM_WORKDIR/tmp"
exec 9>/var/lock/faas-builder-acceptance.lock
flock -w 3600 9 || { echo 'The metal host is busy.' >&2; exit 1; }

cd "$root"
CGO_ENABLED=0 "$go" build -trimpath -buildvcs=false -o "$bin/guest-init" ./guest/init
for daemon in vmmd vmmd-jail-helper dbbackupd pgproxyd apid schedd; do
  CGO_ENABLED=0 "$go" build -trimpath -buildvcs=false -o "$bin/$daemon" "./cmd/$daemon"
done

# vmmd finds the VMM on PATH; the other suites take it by path.
ln -sfn "${FAAS_DBVM_FIRECRACKER:-/usr/local/bin/firecracker}" "$bin/firecracker"
ln -sfn "${FAAS_DBVM_JAILER:-/usr/local/bin/jailer}" "$bin/jailer"
export PATH=$bin:$PATH
export TMPDIR=$FAAS_DBVM_WORKDIR/tmp FAAS_GUEST_INIT=$bin/guest-init FAAS_E2E_BIN_DIR=$bin
export FAAS_DBVM_BASE=$FAAS_DBVM_WORKDIR/base-postgres-17.ext4 FAAS_DBNODE_E2E_WORKDIR=$FAAS_DBVM_WORKDIR
export FAAS_PGTEST_TEMPLATE_DATABASE=1
# The base holds guest-init, so one from another build must not be reused.
rm -f "$FAAS_DBVM_BASE"

failed=0
run() { # suite package regex
  local suite=$1 package=$2 regex=$3 log=$out/$1.log rc=0
  "$go" test -c -trimpath -tags metal -o "$bin/$suite.test" "$package"
  (cd "$package" && "$bin/$suite.test" -test.v -test.count=1 -test.timeout 60m -test.run "$regex") >"$log" 2>&1 || rc=$?
  grep -E '^ *--- |^panic' "$log" || true
  if grep -qE '^ *--- SKIP' "$log"; then
    echo "$suite: a test was skipped; see $log" >&2
    rc=1
  elif ! grep -qE '^--- PASS' "$log"; then
    echo "$suite: no test passed; see $log" >&2
    rc=1
  fi
  [ "$rc" = 0 ] || failed=1
  echo "== $suite $([ "$rc" = 0 ] && echo ok || echo FAILED)"
}

suites=("$@")
[ "${#suites[@]}" -gt 0 ] || suites=(vm rpc scheduler proxy driver node e2e)
# The vm suite builds the PostgreSQL 17 base the scheduler, proxy and driver use.
[ "${suites[0]}" = vm ] || suites=(vm "${suites[@]}")
for suite in "${suites[@]}"; do
  case $suite in
    vm) run vm ./pkg/dbvm '^TestMetal' ;;
    rpc) run rpc ./pkg/vmmdgrpc '^TestMetalDatabaseRPCLifecycle$' ;;
    scheduler) run scheduler ./pkg/dbsched '^TestMetal' ;;
    proxy) run proxy ./pkg/pgproxy '^TestMetal' ;;
    driver) run driver ./pkg/managedpostgres/firecracker '^TestMetal' ;;
    node) run node ./cmd/vmmd '^TestMetalDatabaseNodeMode$' ;;
    e2e) run e2e ./cmd/e2e '^TestManagedPostgresDatabaseNodeMetal$' ;;
    *) echo "unknown suite $suite" >&2; exit 1 ;;
  esac
done
bash deploy/scripts/leakcheck.sh || failed=1
exit "$failed"
