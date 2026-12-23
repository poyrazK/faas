#!/usr/bin/env bash
# Tests for sandbox-beta-account.sh against a fake gregalectl that records its
# calls and answers from files: a suspended account is refused before any
# flag write, a Free account is let in like any other, enable allows then confirms, disable revokes then confirms.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="$REPO_ROOT/scripts/sandbox-beta-account.sh"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/sandbox-beta-test.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT
ACCOUNT="3f2c9a7e-1b4d-4c8e-9f0a-6d5e4c3b2a19"

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

# The fake reads $FAKE/plan, $FAKE/status and one file per beta flag
# (true|false), logs each call to $FAKE/calls, and flips that flag's file on
# allow and revoke, unless $FAKE/sticky names the flag. $FAKE/broken names a
# flag whose allow and revoke fail.
cat >"$TMP_DIR/gregalectl" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$FAKE/calls"
case "$1 $2" in
"accounts show") printf '{"account":{"plan":"%s","status":"%s"}}\n' "$(cat "$FAKE/plan")" "$(cat "$FAKE/status")" ;;
"flags inspect")
	key="$4"
	case "$key" in
	agents | stored_workflows) on="$(cat "$FAKE/$key")" ;;
	sandbox_checkpoints | sandbox_named_volumes) on=false ;;
	*) echo "gregalectl flags inspect: --key must name a platform flag" >&2; exit 2 ;;
	esac
	printf '{"enabled":%s,"reason":"rule %s"}\n' "$on" "$key" ;;
"flags allow" | "flags revoke")
	[[ "$(cat "$FAKE/broken")" != "$4" ]] || exit 1
	if [[ "$2" == allow ]]; then on=true; else on=false; fi
	[[ "$(cat "$FAKE/sticky")" == "$4" ]] || echo "$on" >"$FAKE/$4" ;;
*) echo "unexpected: $*" >&2; exit 9 ;;
esac
EOF
chmod +x "$TMP_DIR/gregalectl"

# run CASE plan status on sticky broken -- ARGS: runs the script with both beta
# flags starting at on, sets $code, $out and $calls.
run() {
	local name="$1" plan="$2" status="$3" on="$4" sticky="$5" broken="$6"
	shift 7
	export FAKE="$TMP_DIR/$name"
	mkdir -p "$FAKE"
	echo "$plan" >"$FAKE/plan"
	echo "$status" >"$FAKE/status"
	echo "$on" >"$FAKE/agents"
	echo "$on" >"$FAKE/stored_workflows"
	echo "$sticky" >"$FAKE/sticky"
	echo "$broken" >"$FAKE/broken"
	set +e
	out="$(GREGALECTL="$TMP_DIR/gregalectl" bash "$SCRIPT" "$@" 2>&1)"
	code=$?
	set -e
	calls="$(cat "$FAKE/calls" 2>/dev/null || true)"
}

run check pro active false "" "" -- check --account-id "$ACCOUNT"
[[ $code == 0 && "$out" == *"plan=pro status=active"* && "$out" == *"agents                 false"* ]] || fail "check: $code $out"
[[ "$out" == *"sandbox_checkpoints    false"* && "$out" == *"sandbox_named_volumes  false"* && "$out" != *"must name a platform flag"* ]] || fail "check flags: $out"
[[ "$calls" != *"flags allow"* && "$calls" != *"flags revoke"* ]] || fail "check wrote a flag: $calls"

run free free active false "" "" -- enable --account-id "$ACCOUNT" --yes
[[ $code == 0 && "$out" == *"plan=free status=active"* && "$calls" == *"flags allow --key agents"* ]] || fail "free: $code $out / $calls"

run suspended pro suspended false "" "" -- enable --account-id "$ACCOUNT" --yes
[[ $code != 0 && "$out" == *"not active"* && "$calls" != *"flags allow"* ]] || fail "suspended: $code $out / $calls"

run noyes pro active false "" "" -- enable --account-id "$ACCOUNT"
[[ $code != 0 && "$out" == *"add --yes"* && -z "$calls" ]] || fail "no --yes: $code $out / $calls"

run badid pro active false "" "" -- enable --account-id nope --yes
[[ $code != 0 && "$out" == *"must be an account UUID"* ]] || fail "bad id: $code $out"

run enable hobby active false "" "" -- enable --account-id "$ACCOUNT" --yes
[[ $code == 0 && "$out" == *"agents                 true"* && "$out" == *"stored_workflows       true"* && "$out" == *"sandbox sdk download"* ]] ||
	fail "enable: $code $out / $calls"
for f in agents stored_workflows; do
	[[ "$calls" == *"flags allow --key $f --account-id $ACCOUNT --reason sandbox beta --yes"* ]] || fail "enable did not allow $f: $calls"
done

for f in agents stored_workflows; do
	run "enable-stuck-$f" pro active false "$f" "" -- enable --account-id "$ACCOUNT" --yes
	[[ $code != 0 && "$out" == *"allowed $f"*"still off"* ]] || fail "enable $f not taking effect: $code $out"

	run "enable-broken-$f" pro active false "" "$f" -- enable --account-id "$ACCOUNT" --yes
	[[ $code != 0 && "$out" == *"flags allow --key $f failed"* ]] || fail "enable $f failing: $code $out"
done

run disable pro active true "" "" -- disable --account-id "$ACCOUNT" --yes
[[ $code == 0 && "$out" == *"agents                 false"* && "$out" == *"stored_workflows       false"* ]] ||
	fail "disable: $code $out / $calls"
for f in agents stored_workflows; do
	[[ "$calls" == *"flags revoke --key $f --account-id $ACCOUNT --reason sandbox beta over --yes"* ]] || fail "disable did not revoke $f: $calls"
done

# A flag another rule still turns on fails the run, after both are revoked.
for f in agents stored_workflows; do
	run "disable-other-rule-$f" pro active true "$f" "" -- disable --account-id "$ACCOUNT" --yes
	[[ $code != 0 && "$out" == *"$f is still on"* && "$calls" == *"flags revoke --key agents"*"flags revoke --key stored_workflows"* ]] ||
		fail "disable with another rule on $f: $code $out / $calls"
done

printf 'ok: sandbox-beta-account\n'
