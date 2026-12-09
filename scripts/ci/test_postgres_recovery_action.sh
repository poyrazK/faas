#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
release="$tmp/downloaded action"
consumer="$tmp/consumer checkout"
deploy="$release/.github/actions/deploy"
runner="$tmp/runner"
mkdir -p "$deploy/bin" "$deploy/src" "$release/examples/postgres-recovery-webhook" "$consumer" "$runner"
git init --quiet "$consumer"
cp -R "$root/.github/actions/postgres-recovery-check" "$release/.github/actions/"
cp "$root/.github/actions/deploy/src/cli.sh" "$deploy/src/"
for file in ci-check.mjs context.mjs handoff.mjs; do
	cp "$root/examples/postgres-recovery-webhook/$file" "$release/examples/postgres-recovery-webhook/"
done
fixture="$root/scripts/ci/fixtures/postgres_recovery_fake_gregale.cjs"
gzip -c "$fixture" > "$deploy/bin/gregale.gz"
# shellcheck source=/dev/null
source "$deploy/src/cli.sh"
printf '%s  gregale\n' "$(gregale_cli_sha256 "$fixture")" > "$release/SHA256SUMS"

export ACTION_PATH="$release/.github/actions/postgres-recovery-check"
export RUNNER_TEMP="$runner"
export GITHUB_OUTPUT="$tmp/outputs"
export GITHUB_STEP_SUMMARY="$tmp/summary"
export ACTION_FIXTURE_CALLS="$tmp/calls"
export ACTION_FIXTURE_DEADLINE
ACTION_FIXTURE_DEADLINE="$(node -e 'console.log(new Date(Date.now() + 300_000).toISOString())')"
export GREG_PROJECT=shop
export GREG_PROJECT_ID=00000000-0000-0000-0000-000000000001
export GREG_MCP_URL=https://management.example.test/mcp
export GREG_MCP_ACCESS_TOKEN=fixture-management-bearer
export GITHUB_SHA=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
export GITHUB_REPOSITORY=acme/shop
export GITHUB_REPOSITORY_ID=12345
export GITHUB_WORKFLOW_REF=acme/shop/.github/workflows/release.yml@refs/heads/main
export GITHUB_RUN_ID=98765
export GITHUB_RUN_ATTEMPT=2
export INPUT_RELEASE_RECORD
if [[ $# == 1 ]]; then
	INPUT_RELEASE_RECORD="$(cat "$1")"
elif [[ $# == 0 ]]; then
	INPUT_RELEASE_RECORD="$(cat <<'JSON'
{
  "schema_version": 1,
  "project_id": "00000000-0000-0000-0000-000000000001",
  "schedule_plan_id": "00000000-0000-0000-0000-000000000002",
  "database_id": "00000000-0000-0000-0000-000000000003",
  "operation_id": "00000000-0000-0000-0000-000000000004",
  "environment_id": "00000000-0000-0000-0000-000000000005",
  "promotion_plan_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "reviewed_commit_sha": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
}
JSON
)"
else
	printf 'Usage: %s [RELEASE_RECORD.json]\n' "$0" >&2
	exit 2
fi
cd "$consumer"

run_case() {
	local scenario="$1" expected_status="$2" expected_outcome="$3" expected_code="$4" wait_seconds="$5" actual=0
	: > "$GITHUB_OUTPUT"
	: > "$GITHUB_STEP_SUMMARY"
	ACTION_FIXTURE_SCENARIO="$scenario" INPUT_WAIT_SECONDS="$wait_seconds" \
		bash "$ACTION_PATH/src/run.sh" > "$tmp/stdout" 2> "$tmp/stderr" || actual=$?
	if [[ "$actual" != "$expected_status" ]]; then
		printf 'Expected exit %s for %s, got %s\n' "$expected_status" "$scenario" "$actual" >&2
		cat "$GITHUB_OUTPUT" "$tmp/stderr" >&2
		return 1
	fi
	grep -Fxq "outcome=$expected_outcome" "$GITHUB_OUTPUT"
	grep -Fxq "code=$expected_code" "$GITHUB_OUTPUT"
	report="$(sed -n 's/^report-file=//p' "$GITHUB_OUTPUT")"
	[[ "$report" == "$runner/"* && -s "$report" ]]
	[[ ! -e "$(dirname "$report")/release-record.json" ]]
	jq -e --arg outcome "$expected_outcome" --arg code "$expected_code" \
		--arg sha "$GITHUB_SHA" --argjson record "$INPUT_RELEASE_RECORD" \
		'.schema_version == 1 and .evidence_source == "receipt" and .outcome == $outcome and .code == $code
		 and .github == {repository: "acme/shop", repository_id: "12345", workflow_ref: "acme/shop/.github/workflows/release.yml@refs/heads/main",
		                run_id: "98765", run_attempt: "2", commit_sha: $sha}
		 and .project_id == $record.project_id and .plan_id == $record.schedule_plan_id
		 and .operation_id == $record.operation_id and .environment_id == $record.environment_id
		 and .commit_sha == $record.reviewed_commit_sha' "$report" > /dev/null
	if grep -Fq -e 'fixture-management-bearer' -e 'gmcp_at_fixture_oidc_bearer' \
		-e 'fixture-github-request-token' -e 'fixture.github.assertion' \
		"$GITHUB_OUTPUT" "$GITHUB_STEP_SUMMARY" "$report" "$tmp/stdout" "$tmp/stderr"; then
		printf 'The Action exposed the fixture MCP credential.\n' >&2
		return 1
	fi
}

run_case retry 0 retry backups_ready 0
grep -Fxq "retry-until=$ACTION_FIXTURE_DEADLINE" "$GITHUB_OUTPUT"
grep -Fq 'Destination' "$GITHUB_STEP_SUMMARY"
jq -e --arg sha "$GITHUB_SHA" '.commit_sha == $sha and .destination.environment == "production"' "$report" > /dev/null

run_case wait 1 wait backup_schedule_recovery_in_progress 3
grep -Fxq 'retry-until=' "$GITHUB_OUTPUT"
jq -e '.polling.reads == 1 and .polling.stop_reason == "wait_budget_exhausted"' "$report" > /dev/null

run_case renew_approval 1 renew_approval approval_expired 0
grep -Fxq 'retry-until=' "$GITHUB_OUTPUT"
grep -Fq 'Renew the promotion approval' "$GITHUB_STEP_SUMMARY"

run_case retry 2 error invalid_wait_seconds 181
GITHUB_SHA=cccccccccccccccccccccccccccccccccccccccc run_case retry 2 error reviewed_commit_mismatch 0

(
	export INPUT_OIDC_BINDING_ID=00000000-0000-0000-0000-000000000010
	export ACTION_FIXTURE_OIDC_CALLS="$tmp/oidc-calls"
	export NODE_OPTIONS="--import=$root/scripts/ci/fixtures/postgres_recovery_oidc.mjs"
	run_case retry 2 error invalid_recovery_auth 0

	unset GREG_MCP_ACCESS_TOKEN ACTIONS_ID_TOKEN_REQUEST_URL ACTIONS_ID_TOKEN_REQUEST_TOKEN
	run_case retry 2 error recovery_oidc_permission_required 0

	export ACTIONS_ID_TOKEN_REQUEST_URL='https://github-oidc.example.test/runner?runner=fixture'
	export ACTIONS_ID_TOKEN_REQUEST_TOKEN=fixture-github-request-token
	GITHUB_SHA=cccccccccccccccccccccccccccccccccccccccc run_case retry 2 error reviewed_commit_mismatch 0
	[[ ! -e "$ACTION_FIXTURE_OIDC_CALLS" ]]

	ACTION_FIXTURE_OIDC_DENIED=1 run_case retry 2 error recovery_oidc_workflow_mismatch 0
	ACTION_FIXTURE_OIDC_DENIED=revoked run_case retry 2 error recovery_oidc_binding_revoked 0
	run_case retry 0 retry backups_ready 0
	[[ "$(cat "$ACTION_FIXTURE_OIDC_CALLS")" == $'identity\nexchange\nidentity\nexchange\nidentity\nexchange' ]]
)

key="$(gregale_cli_sha256 "$deploy/bin/gregale.gz")"
printf 'corrupted cached CLI\n' > "$runner/gregale-cli-${key:0:16}/gregale"
run_case retry 2 error bundled_cli_unavailable 0
[[ "$(wc -l < "$ACTION_FIXTURE_CALLS" | tr -d ' ')" == 4 ]]
printf 'PostgreSQL recovery Action contract: OK\n'
