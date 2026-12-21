#!/usr/bin/env bash
set -euo pipefail
umask 077

action_dir="${ACTION_PATH:-$(cd "$(dirname "$0")/.." && pwd)}"
release_dir="$action_dir/../../.."
deploy_dir="$action_dir/../deploy"
report_dir="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/gregale-postgres-recovery.XXXXXXXX")"
record="$report_dir/release-record.json"
report="$report_dir/gregale-postgres-recovery.json"
trap 'rm -f "$record"' EXIT
printf '%s\n' "${INPUT_RELEASE_RECORD:-}" > "$record"

fail() {
	local code="$1" message="$2"
	printf '{"schema_version":1,"evidence_source":"receipt","outcome":"error","code":"%s"}\n' "$code" > "$report"
	if ! node "$action_dir/src/outputs.mjs" "$report" 2 "$record"; then
		printf 'outcome=error\ncode=%s\nretry-until=\nreport-file=%s\n' "$code" "$report" >> "$GITHUB_OUTPUT"
	fi
	if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
		printf '### Gregale PostgreSQL recovery\n\n%s (%s)\n' "$message" "$code" >> "$GITHUB_STEP_SUMMARY" || true
	fi
	printf '::error::%s\n' "$message" >&2
	exit 2
}

if [[ -n "${INPUT_OIDC_BINDING_ID:-}" && -n "${GREG_MCP_ACCESS_TOKEN:-}" ]]; then
	fail invalid_recovery_auth "Provide either oidc-binding-id or mcp-access-token."
fi

if [[ ! -r "$deploy_dir/src/cli.sh" ]]; then
	fail bundled_cli_unavailable "The Gregale release CLI helper is missing."
fi
# shellcheck source=/dev/null
source "$deploy_dir/src/cli.sh"
if [[ ! -r "$release_dir/SHA256SUMS" ]] ||
	! expected="$(awk '$2 == "gregale" || $2 == "*gregale" { print $1; exit }' "$release_dir/SHA256SUMS")" ||
	[[ ! "$expected" =~ ^[0-9a-f]{64}$ ]] ||
	! cli="$(gregale_cli "$deploy_dir")" ||
	! actual="$(gregale_cli_sha256 "$cli")" ||
	[[ "$actual" != "$expected" ]]; then
	fail bundled_cli_unavailable "The bundled Gregale CLI could not be verified. Pin a Gregale release bundle commit."
fi

if [[ -n "${INPUT_OIDC_BINDING_ID:-}" ]]; then
	if ! token="$(node "$action_dir/src/oidc.mjs" "$record")"; then
		if [[ ! "$token" =~ ^[a-z0-9_]{1,100}$ ]]; then
			token=recovery_oidc_exchange_failed
		fi
		fail "$token" "GitHub OIDC recovery authorization failed ($token)."
	fi
	export GREG_MCP_ACCESS_TOKEN="$token"
	unset token ACTIONS_ID_TOKEN_REQUEST_URL ACTIONS_ID_TOKEN_REQUEST_TOKEN
fi
status=0
PATH="$(dirname "$cli"):$PATH" node "$release_dir/examples/postgres-recovery-webhook/ci-check.mjs" \
	--evidence-source receipt --release-record "$record" --wait-seconds="${INPUT_WAIT_SECONDS:-0}" > "$report" || status=$?
if ! node "$action_dir/src/outputs.mjs" "$report" "$status" "$record"; then
	fail invalid_recovery_report "The PostgreSQL recovery check did not produce a valid report."
fi
exit "$status"
