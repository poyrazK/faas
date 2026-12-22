#!/usr/bin/env bash
# Tests for sandbox-beta-account.sh against a fake gregalectl that records its
# calls and answers from files: a Free or suspended account is refused before
# any flag write, enable allows then confirms, disable revokes then confirms.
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

# The fake reads $FAKE/plan, $FAKE/status and $FAKE/agents (true|false), logs
# each call to $FAKE/calls, and flips $FAKE/agents on allow and revoke.
cat >"$TMP_DIR/gregalectl" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$FAKE/calls"
case "$1 $2" in
"accounts show") printf '{"account":{"plan":"%s","status":"%s"}}\n' "$(cat "$FAKE/plan")" "$(cat "$FAKE/status")" ;;
"flags inspect")
	key="$4"
	case "$key" in
	agents | sandbox_checkpoints | sandbox_named_volumes) ;;
	*) echo "gregalectl flags inspect: --key must name a platform flag" >&2; exit 2 ;;
	esac
	if [[ "$key" == agents ]]; then on="$(cat "$FAKE/agents")"; else on=false; fi
	printf '{"enabled":%s,"reason":"rule %s"}\n' "$on" "$key" ;;
"flags allow") [[ "$(cat "$FAKE/sticky" 2>/dev/null)" == off ]] || echo true >"$FAKE/agents" ;;
"flags revoke") [[ "$(cat "$FAKE/sticky" 2>/dev/null)" == on ]] || echo false >"$FAKE/agents" ;;
*) echo "unexpected: $*" >&2; exit 9 ;;
esac
EOF
chmod +x "$TMP_DIR/gregalectl"

# run CASE plan status agents [sticky] -- ARGS: runs the script, sets $code,
# $out and $calls.
run() {
	local name="$1" plan="$2" status="$3" agents="$4" sticky="$5"
	shift 6
	export FAKE="$TMP_DIR/$name"
	mkdir -p "$FAKE"
	echo "$plan" >"$FAKE/plan"
	echo "$status" >"$FAKE/status"
	echo "$agents" >"$FAKE/agents"
	[[ -z "$sticky" ]] || echo "$sticky" >"$FAKE/sticky"
	set +e
	out="$(GREGALECTL="$TMP_DIR/gregalectl" bash "$SCRIPT" "$@" 2>&1)"
	code=$?
	set -e
	calls="$(cat "$FAKE/calls" 2>/dev/null || true)"
}

run check pro active false "" -- check --account-id "$ACCOUNT"
[[ $code == 0 && "$out" == *"plan=pro status=active"* && "$out" == *"agents                 false"* ]] || fail "check: $code $out"
[[ "$out" == *"sandbox_checkpoints    false"* && "$out" == *"sandbox_named_volumes  false"* && "$out" != *"must name a platform flag"* ]] || fail "check flags: $out"
[[ "$calls" != *"flags allow"* && "$calls" != *"flags revoke"* ]] || fail "check wrote a flag: $calls"

run free free active false "" -- enable --account-id "$ACCOUNT" --yes
[[ $code != 0 && "$out" == *"Free holds no sandbox sessions"* && "$calls" != *"flags allow"* ]] || fail "free: $code $out / $calls"

run suspended pro suspended false "" -- enable --account-id "$ACCOUNT" --yes
[[ $code != 0 && "$out" == *"not active"* && "$calls" != *"flags allow"* ]] || fail "suspended: $code $out / $calls"

run noyes pro active false "" -- enable --account-id "$ACCOUNT"
[[ $code != 0 && "$out" == *"add --yes"* && -z "$calls" ]] || fail "no --yes: $code $out / $calls"

run badid pro active false "" -- enable --account-id nope --yes
[[ $code != 0 && "$out" == *"must be an account UUID"* ]] || fail "bad id: $code $out"

run enable hobby active false "" -- enable --account-id "$ACCOUNT" --yes
[[ $code == 0 && "$calls" == *"flags allow --key agents --account-id $ACCOUNT --reason sandbox beta --yes"* && "$out" == *"agents                 true"* && "$out" == *"sandbox sdk download"* ]] ||
	fail "enable: $code $out / $calls"

run enable-stuck pro active false off -- enable --account-id "$ACCOUNT" --yes
[[ $code != 0 && "$out" == *"still off"* ]] || fail "enable not taking effect: $code $out"

run disable pro active true "" -- disable --account-id "$ACCOUNT" --yes
[[ $code == 0 && "$calls" == *"flags revoke --key agents --account-id $ACCOUNT --reason sandbox beta over --yes"* && "$out" == *"agents                 false"* ]] ||
	fail "disable: $code $out / $calls"

run disable-other-rule pro active true on -- disable --account-id "$ACCOUNT" --yes
[[ $code != 0 && "$out" == *"still on"* ]] || fail "disable with another rule: $code $out"

printf 'ok: sandbox-beta-account\n'
