#!/usr/bin/env bash
# Exercise check_safe_browsing.sh offline, against statuses served from file://.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CHECK="$SCRIPT_DIR/check_safe_browsing.sh"
ROOT="$(mktemp -d)"
trap 'rm -rf "$ROOT"' EXIT
fail() { echo "check_safe_browsing_test: $*" >&2; exit 1; }
export SAFE_BROWSING_STATUS_URL="file://$ROOT/"

# A sleep that returns at once, counts itself, and puts $ROOT/next in place as
# gregale.dev's answer on the second pause.
mkdir "$ROOT/bin"
cat >"$ROOT/bin/sleep" <<EOF
#!/usr/bin/env bash
echo "\$1" >>"$ROOT/sleeps"
if [[ -f "$ROOT/next" && \$(wc -l <"$ROOT/sleeps") -eq 2 ]]; then
  mv "$ROOT/next" "$ROOT/gregale.dev"
fi
EOF
chmod +x "$ROOT/bin/sleep"
export PATH="$ROOT/bin:$PATH"

# status <domain> <code>: the answer Google gives, prefix line included.
status() {
  printf ")]}'\n\n[[\"sb.ssr\",%s,false,false,true,false,false,1798350830057,\"%s\",false]]" "$2" "$1" >"$ROOT/$1"
}
# expect <exit code> <text> [domain...]
expect() {
  local want=$1 text=$2 code=0 out
  shift 2
  : >"$ROOT/sleeps"
  out=$(bash "$CHECK" "$@" 2>&1) || code=$?
  [[ "$code" == "$want" ]] || fail "exit $code, want $want: $out"
  grep -qF -- "$text" <<<"$out" || fail "missing \"$text\": $out"
}
# pauses <n>: how often the last check waited before asking again.
pauses() {
  local got
  got=$(wc -l <"$ROOT/sleeps")
  ((got == $1)) || fail "$got pauses, want $1"
}

status gregale.app 1
status gregale.dev 6
expect 0 "gregale.dev is not flagged (Google has no data on it)"
pauses 0

for code in 2 3; do
  status gregale.app "$code"
  expect 1 "gregale.app is FLAGGED as unsafe (status $code)"
done

# A flag still wins when another domain cannot be read.
rm "$ROOT/gregale.dev"
expect 1 "cannot read the status of gregale.dev"

# Nothing we don't recognise may pass. A status we read is not asked for again.
status gregale.app 1
expect 2 "cannot read the status of gregale.dev"
pauses 2
status gregale.dev 9
expect 2 "unrecognised status for gregale.dev: 9"
pauses 0
printf '<html>sign in</html>' >"$ROOT/gregale.dev"
expect 2 "unrecognised answer for gregale.dev: <html>"
pauses 2
: >"$ROOT/gregale.dev"
expect 2 "unrecognised answer for gregale.dev"
status other.example 1
mv "$ROOT/other.example" "$ROOT/gregale.dev"
expect 2 "unrecognised answer for gregale.dev"

# Google refuses a lookup, then answers it, whichever way.
refuse() {
  printf '<HTML><BODY>302 Moved <A HREF="https://www.google.com/sorry/index?continue=x">here</A></BODY></HTML>' >"$ROOT/gregale.dev"
}
refuse
expect 2 "Google refused the lookup of gregale.dev as automated traffic"
pauses 2
for answer in "0 1 not flagged" "1 2 FLAGGED"; do
  read -r want code text <<<"$answer"
  status gregale.dev "$code"
  mv "$ROOT/gregale.dev" "$ROOT/next"
  refuse
  expect "$want" "gregale.dev is $text"
  pauses 2
done
echo "check_safe_browsing_test: OK"
