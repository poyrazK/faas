#!/usr/bin/env bash
# Tests for faas-agentproxyd-roll with a fake systemctl.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
script="$here/faas-agentproxyd-roll"
template="$here/../templates/faas-agentproxyd.service.j2"
fails=0

# The fake starts what the unit's drop-in names, else the new release. A
# binary listed in $work/broken starts nothing.
setup() { # running binary (old, new or empty)
  work="$(cd "$(mktemp -d)" && pwd -P)"
  mkdir -p "$work/proc" "$work/old" "$work/new"
  for r in old new; do printf '#!/bin/sh\n' >"$work/$r/agentproxyd"; chmod +x "$work/$r/agentproxyd"; done
  cp "$template" "$work/unit"
  : >"$work/calls"; : >"$work/broken"; echo 100 >"$work/pid"; echo 0 >"$work/main"; echo 0 >"$work/reload_exit"
  cat >"$work/start" <<EOF
#!/usr/bin/env bash
bin="$work/new/agentproxyd"
if [[ -e "$work/d/90-previous-release.conf" ]]; then
  bin="\$(sed -n 's/^ExecStart=\\([^ ][^ ]*\\).*/\\1/p' "$work/d/90-previous-release.conf")"
fi
if grep -qxF "\$bin" "$work/broken"; then echo 0 >"$work/main"; exit 0; fi
pid=\$((\$(cat "$work/pid") + 1)); echo "\$pid" >"$work/pid"; mkdir -p "$work/proc/\$pid"
ln -sf "\$bin" "$work/proc/\$pid/exe"; echo "\$pid" >"$work/main"
EOF
  cat >"$work/systemctl" <<EOF
#!/usr/bin/env bash
[[ "\$1" == show ]] && { cat "$work/main"; exit 0; }
echo "\$1" >>"$work/calls"
case "\$1" in start|restart) "$work/start" ;; esac
EOF
  cat >"$work/reload" <<EOF
#!/usr/bin/env bash
echo hand-off >>"$work/calls"
[[ "\$(cat "$work/reload_exit")" == 0 ]] || exit 1
"$work/start"
EOF
  printf '#!/usr/bin/env bash\n[[ "$(cat "%s/main")" != 0 ]]\n' "$work" >"$work/probe"
  chmod +x "$work/start" "$work/systemctl" "$work/reload" "$work/probe"
  if [[ -n "$1" ]]; then mkdir -p "$work/proc/100"; ln -s "$work/$1/agentproxyd" "$work/proc/100/exe"; echo 100 >"$work/main"; fi
}

expect() { # name, want exit, want running, want start calls
  local name="$1" got=0 exe="" calls
  FAAS_SYSTEMCTL="$work/systemctl" FAAS_RELOAD_OR_RESTART="$work/reload" FAAS_ROLL_PROC="$work/proc" FAAS_ROLL_UNIT_FILE="$work/unit" \
    FAAS_ROLL_DROPIN_DIR="$work/d" FAAS_ROLL_TRIES=3 FAAS_ROLL_POLL_SECONDS=0.01 FAAS_ROLL_PROBE="$work/probe" \
    bash "$script" "$work/new/agentproxyd" ns 10.78.0.1 15081 >"$work/out" 2>&1 || got=$?
  [[ "$(cat "$work/main")" == 0 ]] || exe="$(basename "$(dirname "$(readlink "$work/proc/$(cat "$work/main")/exe")")")"
  calls="$(grep -E '^(start|restart|hand-off)$' "$work/calls" | tr '\n' ' ' || true)"
  if [[ "$got" != "$2" || "$exe" != "$3" || "$calls" != "$4" ]]; then
    echo "FAIL $name: exit=$got running='$exe' calls='$calls' want exit=$2 running='$3' calls='$4'"; sed 's/^/    /' "$work/out"
    fails=$((fails + 1))
  else
    echo "ok   $name"
  fi
}
done_case() { rm -rf "$work"; }

setup old; expect "the new release takes over" 0 new "hand-off "; done_case
setup ""; expect "a stopped proxy starts" 0 new "start "; done_case
setup old; echo "$work/new/agentproxyd" >"$work/broken"; expect "a broken release goes back" 1 old "hand-off restart "
# The rollback keeps every argument of the unit.
want="$(awk '/^ExecStart=/ { on = 1 } on { print; if ($0 !~ /\\$/) exit }' "$template" | tail -n +2)"
got="$(awk '/^ExecStart=\// { on = 1 } on' "$work/d/90-previous-release.conf" | tail -n +2)"
if [[ -z "$want" || "$got" != "$want" ]]; then echo "FAIL rollback arguments: $got"; fails=$((fails + 1)); fi
# The next good release leaves the drop-in behind.
: >"$work/broken"; : >"$work/calls"; expect "the next release drops the rollback" 0 new "restart "
[[ ! -e "$work/d/90-previous-release.conf" ]] || { echo "FAIL the rollback drop-in stayed"; fails=$((fails + 1)); }
done_case
setup old; echo 1 >"$work/reload_exit"; expect "a refused hand-off leaves the old one serving" 1 old "hand-off "; done_case
setup old; printf '%s\n' "$work/new/agentproxyd" "$work/old/agentproxyd" >"$work/broken"
expect "neither release serves" 1 "" "hand-off restart "; done_case

if (( fails )); then echo "$fails failing case(s)"; exit 1; fi
echo "all faas-agentproxyd-roll cases pass"
