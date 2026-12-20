#!/usr/bin/env bash
# sandbox-beta-account.sh — let one account into the sandbox beta, or out of it
# (docs/runbooks/SandboxBeta.md, ADR-20261027090013).
#
#   scripts/sandbox-beta-account.sh check   --account-id UUID
#   scripts/sandbox-beta-account.sh enable  --account-id UUID [--reason TEXT] --yes
#   scripts/sandbox-beta-account.sh disable --account-id UUID [--reason TEXT] --yes
#
# check   prints the account's plan and status and whether the agents
#         capability (sandbox sessions, agents, the SDK download) and the
#         sandbox-checkpoints / sandbox-named-volumes flags are on for it.
# enable  refuses a Free or non-active account (Free plans hold no sandbox
#         sessions), allows the agents flag for it, and checks the decision.
# disable revokes the account's explicit agents rule and checks the decision.
#
# Every change goes through gregalectl's flags commands, so apid's MFA
# step-up, operator allowlist and audit apply. GREGALECTL overrides the
# binary (tests use a fake).
set -euo pipefail

GREGALECTL="${GREGALECTL:-gregalectl}"
FLAG="agents"
INFO_FLAGS=(sandbox-checkpoints sandbox-named-volumes)

usage() {
	sed -n '4,7p' "$0" | sed 's/^# \{0,1\}//' >&2
	exit 2
}

die() {
	printf 'sandbox-beta-account: %s\n' "$*" >&2
	exit 1
}

action="${1:-}"
[[ -n "$action" ]] || usage
shift
account="" reason="" yes=""
while [[ $# -gt 0 ]]; do
	case "$1" in
	--account-id) account="${2:-}"; shift 2 ;;
	--reason) reason="${2:-}"; shift 2 ;;
	--yes) yes=1; shift ;;
	*) usage ;;
	esac
done
[[ "$account" =~ ^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$ ]] ||
	die "--account-id must be an account UUID (gregalectl accounts find <email> names it)"
account="$(printf '%s' "$account" | tr 'A-F' 'a-f')"

# field FILE KEY... prints a nested JSON field ("" when absent).
field() {
	python3 -I -c '
import json, sys
v = json.load(open(sys.argv[1]))
for k in sys.argv[2:]:
    v = v.get(k) if isinstance(v, dict) else None
print("" if v is None else (str(v).lower() if isinstance(v, bool) else v))
' "$@"
}

tmp="$(mktemp -d "${TMPDIR:-/tmp}/sandbox-beta.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT

account_json() {
	FAAS_JSON=1 "$GREGALECTL" accounts show --account-id "$account" >"$tmp/account.json" ||
		die "gregalectl accounts show failed for $account"
}

# decision FLAG prints true or false: is FLAG on for the account now.
decision() {
	FAAS_JSON=1 "$GREGALECTL" flags inspect --key "$1" --account-id "$account" >"$tmp/decision.json" ||
		die "gregalectl flags inspect --key $1 failed"
	field "$tmp/decision.json" enabled
}

report() {
	account_json
	local plan status
	plan="$(field "$tmp/account.json" account plan)"
	status="$(field "$tmp/account.json" account status)"
	printf 'account %s plan=%s status=%s\n' "$account" "${plan:-?}" "${status:-?}"
	printf '  %-22s %s (%s)\n' "$FLAG" "$(decision "$FLAG")" "$(field "$tmp/decision.json" reason)"
	for f in "${INFO_FLAGS[@]}"; do
		printf '  %-22s %s\n' "$f" "$(decision "$f")"
	done
}

case "$action" in
check)
	report
	;;
enable)
	[[ -n "$yes" ]] || die "enable changes a production flag; add --yes"
	account_json
	plan="$(field "$tmp/account.json" account plan)"
	status="$(field "$tmp/account.json" account status)"
	[[ "$plan" != "free" && -n "$plan" ]] ||
		die "plan is '${plan:-unknown}': Free holds no sandbox sessions (SandboxPersistentMax 0); move the account to Hobby or above first"
	[[ "$status" == "active" ]] || die "account status is '${status:-unknown}', not active"
	"$GREGALECTL" flags allow --key "$FLAG" --account-id "$account" --reason "${reason:-sandbox beta}" --yes
	[[ "$(decision "$FLAG")" == "true" ]] ||
		die "allowed, but the decision for $account is still off: $(field "$tmp/decision.json" reason)"
	report
	cat <<EOF

Next, send the account:
  - the beta guide: docs/sandbox-beta.md (private; send the text, it is not published)
  - the SDK packages: gregale sandbox sdk download --kind npm|python
  - a key: gregale key create sandbox --scopes sandboxes:write
EOF
	;;
disable)
	[[ -n "$yes" ]] || die "disable changes a production flag; add --yes"
	"$GREGALECTL" flags revoke --key "$FLAG" --account-id "$account" --reason "${reason:-sandbox beta over}" --yes
	if [[ "$(decision "$FLAG")" == "true" ]]; then
		printf 'note: %s is still on for %s through another rule: %s\n' "$FLAG" "$account" "$(field "$tmp/decision.json" reason)" >&2
		exit 1
	fi
	report
	cat <<EOF

The sandbox routes now answer 404 for this account. Sessions it still holds
run until their lifetime or idle timeout ends, and paused persistent sessions
keep their storage: see "Taking an account out" in docs/runbooks/SandboxBeta.md.
EOF
	;;
*)
	usage
	;;
esac
