#!/bin/bash
set -euo pipefail

case ${1:-} in
    ready)
        pg_isready -h 127.0.0.1 -U app -d postgres &&
            [[ $(valkey-cli -h 127.0.0.1 ping) == PONG ]]
        exit
        ;;
    start) ;;
    *)
        echo "usage: sandbox-services start|ready" >&2
        exit 2
        ;;
esac

# A separate /workspace mount is the persistent volume. Ephemeral sessions
# have a grown root filesystem, so their scratch can stay in the sandbox home.
scratch_dir="${HOME:?sandbox home is required}/.sandbox-services"
if awk '$5 == "/workspace" { mounted = 1 } END { exit !mounted }' /proc/self/mountinfo; then
    scratch_dir=/workspace/.sandbox-services
fi
if [[ -L "$scratch_dir" ]]; then
    echo "the sandbox services scratch directory must not be a symlink" >&2
    exit 1
fi
umask 077
mkdir -p -- "$scratch_dir"
exec 9< "$scratch_dir"
flock -n 9 || { echo "sandbox services already own $scratch_dir" >&2; exit 1; }

# A cold boot discards its predecessor's scratch even after a forced stop.
data_dir="$scratch_dir/data"
rm -rf -- "$data_dir"
mkdir -m 0700 -- "$data_dir"
pids=()
# shellcheck disable=SC2329 # The EXIT trap calls this function.
cleanup() {
    if [[ ${#pids[@]} -gt 0 ]]; then
        kill "${pids[@]}" 2>/dev/null || true
        wait "${pids[@]}" 2>/dev/null || true
    fi
    rm -rf -- "$data_dir"
}
trap cleanup EXIT
trap 'exit 0' INT TERM

# Both servers belong to this sandbox and listen only on its loopback.
initdb -D "$data_dir/postgres" --username=app --auth=trust --locale=C --encoding=UTF8
postgres -D "$data_dir/postgres" -h 127.0.0.1 -p 5432 -k "$data_dir" &
pids+=("$!")
valkey-server --bind 127.0.0.1 --port 6379 --dir "$data_dir" --save '' --appendonly no &
pids+=("$!")

# A daemon exit ends the pair so the sandbox log shows the failure.
wait -n "${pids[@]}"
echo "a database service exited" >&2
exit 1
