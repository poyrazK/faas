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

data_dir="$scratch_dir/data"
if [[ -L "$data_dir" ]]; then
    echo "the sandbox services data directory must not be a symlink" >&2
    exit 1
fi
mkdir -p -- "$data_dir"
postgres_data="$data_dir/postgres"
if [[ ! -e "$postgres_data" && ! -L "$postgres_data" ]]; then
    # Publish only a complete cluster so a failed initdb can be retried.
    init_dir="$data_dir/.postgres-init"
    rm -rf -- "$init_dir"
    initdb -D "$init_dir" --username=app --auth=trust --locale=C --encoding=UTF8
    mv -T -- "$init_dir" "$postgres_data"
fi
if [[ -L "$postgres_data" || ! -s "$postgres_data/PG_VERSION" ]]; then
    echo "a valid Postgres cluster is required at $postgres_data" >&2
    exit 1
fi

pids=()
# shellcheck disable=SC2329 # The EXIT trap calls this function.
cleanup() {
    if (( ${#pids[@]} > 0 )); then
        # Postgres fast shutdown disconnects clients and flushes its data.
        kill -INT "${pids[0]}" 2>/dev/null || true
        if (( ${#pids[@]} > 1 )); then
            kill -TERM "${pids[1]}" 2>/dev/null || true
        fi
        wait "${pids[@]}" 2>/dev/null || true
    fi
}
trap cleanup EXIT
trap 'exit 0' INT TERM

# Both servers belong to this sandbox and listen only on its loopback.
postgres -D "$postgres_data" -h 127.0.0.1 -p 5432 -k "$data_dir" &
pids+=("$!")
valkey-server --bind 127.0.0.1 --port 6379 --dir "$data_dir" --save '' --appendonly no &
pids+=("$!")

# A daemon exit ends the pair so the sandbox log shows the failure.
status=0
wait -n "${pids[@]}" || status=$?
echo "a database service exited with status $status" >&2
exit 1
