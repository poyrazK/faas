#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

action_path="$tmp/action/.github/actions/environment-preflight"
mkdir -p "$action_path/src" "$tmp/action/.github/actions/deploy/bin" "$tmp/action/.github/actions/deploy/src" "$tmp/runner-bin"
cp "$root/.github/actions/environment-preflight/src/run.sh" "$action_path/src/run.sh"
cp "$root/.github/actions/deploy/src/version.txt" "$tmp/action/.github/actions/deploy/src/version.txt"
cp "$root/.github/actions/deploy/src/cli.sh" "$tmp/action/.github/actions/deploy/src/cli.sh"
cp "$root/scripts/ci/fixtures/environment_preflight_fake_gregale.sh" "$tmp/action/.github/actions/deploy/bin/gregale"
cp "$root/scripts/ci/fixtures/environment_preflight_fake_curl.sh" "$tmp/runner-bin/curl"
chmod +x "$tmp/action/.github/actions/deploy/bin/gregale" "$tmp/runner-bin/curl"

setup_run() {
	export ACTION_PATH="$action_path"
	export PATH="$tmp/runner-bin:$PATH"
	export GITHUB_WORKSPACE="$root"
	export GITHUB_OUTPUT="$tmp/output"
	export GITHUB_STEP_SUMMARY="$tmp/summary"
	export ACTION_TEST_ARGS="$tmp/args"
	export ACTION_TEST_TOKEN="$tmp/token"
	export ACTION_TEST_API="$tmp/api"
	export ACTION_TEST_EXCHANGE_REQUEST="$tmp/exchange-request.json"
	export ACTION_TEST_CURL_SEEN="$tmp/curl-seen"
	export ACTIONS_ID_TOKEN_REQUEST_URL="https://actions.example.test/token?api-version=2.0"
	export ACTIONS_ID_TOKEN_REQUEST_TOKEN=actions-request-token-secret
	export INPUT_API_KEY=""
	export INPUT_OIDC_AUDIENCE=gregale
	export INPUT_API_BASE=https://api.example.test/
	export INPUT_PROJECT=shop
	export INPUT_FROM=staging
	export INPUT_TO=production
	export INPUT_PROFILE="$root/.github/actions/environment-preflight/README.md"
	export INPUT_SYNC_CONFIG=false
	export ACTION_TEST_STATUS=ready
	export ACTION_TEST_SCHEMA_MODE=""
	export INPUT_POSTGRES_SCHEMA_BASELINES=""
	export INPUT_POSTGRES_SCHEMA_REVIEW_REPORT="" INPUT_POSTGRES_SCHEMA_RELEASE_COMMIT=""
	export INPUT_POSTGRES_WRITER_EVIDENCE=""
	export ACTION_TEST_WRITER_STATUS=""
	export ACTION_TEST_BAD_SCOPES=false
	: >"$GITHUB_OUTPUT"
	: >"$GITHUB_STEP_SUMMARY"
	rm -f "$ACTION_TEST_ARGS" "$ACTION_TEST_TOKEN" "$ACTION_TEST_API" "$ACTION_TEST_CURL_SEEN" "$ACTION_TEST_EXCHANGE_REQUEST"
}

assert_no_token_leak() {
	local token="$1" file
	for file in "$GITHUB_OUTPUT" "$GITHUB_STEP_SUMMARY" "$tmp/stdout" "$tmp/stderr"; do
		if grep -Fq "$token" "$file"; then
			echo "credential leaked to $file" >&2
			exit 1
		fi
	done
}

setup_run
if ! bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
	cat "$tmp/stderr" >&2
	exit 1
fi
grep -qx 'status=ready' "$GITHUB_OUTPUT"
grep -qx 'qualification-id=q-123' "$GITHUB_OUTPUT"
grep -qx 'can-promote=true' "$GITHUB_OUTPUT"
grep -qx 'approval-required=true' "$GITHUB_OUTPUT"
grep -qx 'blocking-reasons=\[\]' "$GITHUB_OUTPUT"
grep -qx 'postgres-schema-status=not_requested' "$GITHUB_OUTPUT"
grep -qx 'postgres-schema-code=' "$GITHUB_OUTPUT"
grep -qx 'postgres-schema-next-action=none' "$GITHUB_OUTPUT"
grep -qx 'postgres-writer-status=not_requested' "$GITHUB_OUTPUT"
grep -qx 'postgres-writer-code=' "$GITHUB_OUTPUT"
grep -qx 'postgres-writer-retryable=false' "$GITHUB_OUTPUT"
grep -Fqx 'fp_oidc_0123456789abcdef0123456789abcdef0123456789abcdef' "$ACTION_TEST_TOKEN"
grep -Fqx 'https://api.example.test' "$ACTION_TEST_API"
grep -Fq -- '--sync-config' "$ACTION_TEST_ARGS" && {
	echo 'sync-config=false unexpectedly enabled the config preview' >&2
	exit 1
}
jq -e '.provider == "github" and .capability == "environment-preflight" and .aud == "gregale" and .token == "fake-github-id-token"' "$ACTION_TEST_EXCHANGE_REQUEST" >/dev/null
assert_no_token_leak 'fp_oidc_0123456789abcdef0123456789abcdef0123456789abcdef'
assert_no_token_leak 'fake-github-id-token'

for schema_mode in match drift bindings outage wrong_fingerprint cli_mismatch bad_match invalid_code missing old_cli; do
	setup_run
	export INPUT_POSTGRES_SCHEMA_BASELINES="$tmp/schema.json" ACTION_TEST_SCHEMA_MODE="$schema_mode"
	printf '{}\n' >"$INPUT_POSTGRES_SCHEMA_BASELINES"
	expected_status=unknown
	expected_code=postgres_schema_verdict_unavailable
	expected_action=check_evidence
	summary_hint="Check the reviewed manifest"
	expected_row=""
	case "$schema_mode" in
		match)
			expected_status=match expected_code=postgres_schema_matches_baselines expected_action=none summary_hint=""
			expected_row=postgres_schema_matches_baseline
			;;
		drift)
			expected_status=drift expected_code=postgres_schema_drift expected_action=compare_baseline
			summary_hint='gregale postgres schema compare --manifest' expected_row=postgres_schema_drift
			;;
		bindings)
			expected_code=postgres_schema_inventory_mismatch expected_action=review_bindings
			summary_hint="Review the destination bindings" expected_row=postgres_schema_database_not_bound
			;;
		outage)
			expected_code=postgres_schema_evidence_unavailable expected_action=retry_preflight
			summary_hint="retry preflight with the same reviewed manifest" expected_row=postgres_schema_catalog_unavailable
			;;
		wrong_fingerprint|cli_mismatch)
			expected_code=postgres_schema_manifest_mismatch summary_hint="Verify the manifest configured for this job"
			;;
	esac
	if bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
		[[ "$schema_mode" == "match" ]]
		grep -qx 'can-promote=true' "$GITHUB_OUTPUT"
	else
		[[ "$schema_mode" != "match" ]]
		grep -qx 'status=blocked' "$GITHUB_OUTPUT"
		grep -qx 'can-promote=false' "$GITHUB_OUTPUT"
	fi
	grep -qx -- '--postgres-schema-baselines' "$ACTION_TEST_ARGS"
	grep -qxF "$INPUT_POSTGRES_SCHEMA_BASELINES" "$ACTION_TEST_ARGS"
	grep -Fqx "postgres-schema-status=$expected_status" "$GITHUB_OUTPUT"
	grep -Fqx "postgres-schema-code=$expected_code" "$GITHUB_OUTPUT"
	grep -Fqx "postgres-schema-next-action=$expected_action" "$GITHUB_OUTPUT"
	if [[ -n "$summary_hint" ]]; then
		grep -Fq "$summary_hint" "$GITHUB_STEP_SUMMARY"
	fi
	if [[ -n "$expected_row" ]]; then
		grep '^postgres-schema-databases=' "$GITHUB_OUTPUT" | cut -d= -f2- | jq -e --arg code "$expected_row" --arg status "$expected_status" '
			length == 1 and .[0] == {database_id:"d1234567-1234-4123-8123-123456789abc",status:$status,code:$code}
		' >/dev/null
	else
		grep -Fqx 'postgres-schema-databases=[]' "$GITHUB_OUTPUT"
	fi
	expected_fingerprint="$(printf '%064d' 0 | tr '0' 'a')"
	if [[ "$schema_mode" == "old_cli" ]]; then
		expected_fingerprint=unavailable
	fi
	grep -Fq "Approved schema manifest fingerprint:** \`$expected_fingerprint\`" "$GITHUB_STEP_SUMMARY"
	assert_no_token_leak 'ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff'
	assert_no_token_leak 'must-not-be-published'
	assert_no_token_leak 'postgres_schema_fixture'
done

setup_run
export INPUT_POSTGRES_SCHEMA_BASELINES="$tmp/nonexistent-schema.json"
if bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
	echo 'unreadable schema manifest unexpectedly passed the Action' >&2
	exit 1
fi
grep -Fqx 'can-promote=false' "$GITHUB_OUTPUT"
grep -Fqx 'postgres-schema-code=postgres_schema_verdict_unavailable' "$GITHUB_OUTPUT"
grep -Fqx 'postgres-schema-next-action=check_evidence' "$GITHUB_OUTPUT"
[[ ! -e "$ACTION_TEST_CURL_SEEN" && ! -e "$ACTION_TEST_ARGS" ]]

for writer_mode in passed stale pending wrong_qualification wrong_commit malformed ''; do
	setup_run
	export INPUT_POSTGRES_WRITER_EVIDENCE="$tmp/reviewed writer.json" ACTION_TEST_WRITER_STATUS="$writer_mode"
	printf '{}\n' >"$INPUT_POSTGRES_WRITER_EVIDENCE"
	expected_status=insufficient_evidence
	expected_code=postgres_writer_preflight_unavailable
	expected_retryable=false
	case "$writer_mode" in
		passed) expected_status=passed; expected_code=writer_cases_passed ;;
		stale) expected_status=stale; expected_code=postgres_writer_destination_commit_mismatch ;;
		pending) expected_status=pending; expected_code=writer_rehearsal_pending; expected_retryable=true ;;
	esac
	if bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
		[[ "$writer_mode" == "passed" ]]
		grep -qx 'status=ready' "$GITHUB_OUTPUT"
		grep -qx 'can-promote=true' "$GITHUB_OUTPUT"
	else
		[[ "$writer_mode" != "passed" ]]
		grep -qx 'status=blocked' "$GITHUB_OUTPUT"
		grep -qx 'can-promote=false' "$GITHUB_OUTPUT"
	fi
	grep -Fqx -- '--postgres-writer-evidence' "$ACTION_TEST_ARGS"
	grep -Fqx -- "$INPUT_POSTGRES_WRITER_EVIDENCE" "$ACTION_TEST_ARGS"
	grep -Fqx -- '--postgres-writer-verdict-only' "$ACTION_TEST_ARGS"
	grep -Fqx "postgres-writer-status=$expected_status" "$GITHUB_OUTPUT"
	grep -Fqx "postgres-writer-code=$expected_code" "$GITHUB_OUTPUT"
	grep -Fqx "postgres-writer-retryable=$expected_retryable" "$GITHUB_OUTPUT"
	jq -e '.capability == "environment-preflight"' "$ACTION_TEST_EXCHANGE_REQUEST" >/dev/null
	if [[ "$writer_mode" == "stale" ]]; then
		grep -Fq "Running destination commit:** \`cccccccccccccccccccccccccccccccccccccccc\`" "$GITHUB_STEP_SUMMARY"
		grep -Fq "Reviewed rehearsal base:** \`aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\`" "$GITHUB_STEP_SUMMARY"
		grep -Fq 'Writer next step:** Review the writer rehearsal for this release pair.' "$GITHUB_STEP_SUMMARY"
	fi
	assert_no_token_leak 'private-writer-run'
	assert_no_token_leak 'private-case-details'
done

setup_run
export INPUT_POSTGRES_WRITER_EVIDENCE="$tmp/nonexistent.json"
if bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
	echo 'unreadable writer manifest unexpectedly passed the Action' >&2
	exit 1
fi
grep -qx 'can-promote=false' "$GITHUB_OUTPUT"
grep -qx 'postgres-writer-code=postgres_writer_preflight_unavailable' "$GITHUB_OUTPUT"
[[ ! -e "$ACTION_TEST_CURL_SEEN" && ! -e "$ACTION_TEST_ARGS" ]]

setup_run
export INPUT_API_KEY=fp_live_test_api_key
if ! bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
	cat "$tmp/stderr" >&2
	exit 1
fi
[[ "$(<"$ACTION_TEST_TOKEN")" == "$INPUT_API_KEY" ]]
[[ ! -e "$ACTION_TEST_CURL_SEEN" ]]
assert_no_token_leak "$INPUT_API_KEY"

setup_run
export INPUT_API_KEY=fp_live_test_api_key ACTION_TEST_STATUS=blocked
if bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
	echo 'blocked promotion preview unexpectedly passed the Action' >&2
	exit 1
fi
grep -qx 'status=blocked' "$GITHUB_OUTPUT"
grep -qx 'can-promote=false' "$GITHUB_OUTPUT"
grep -Fq 'release is not promotable' "$GITHUB_STEP_SUMMARY"

setup_run
export ACTION_TEST_BAD_SCOPES=true
if bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
	echo 'an OIDC bearer with broad scopes was accepted' >&2
	exit 1
fi
if [[ -e "$ACTION_TEST_TOKEN" ]]; then
	echo 'CLI ran after OIDC returned a bearer with unexpected scopes' >&2
	exit 1
fi

setup_run
export INPUT_API_KEY=fp_live_test_api_key INPUT_API_BASE=http://api.example.test
if bash "$action_path/src/run.sh" >"$tmp/stdout" 2>"$tmp/stderr"; then
	echo 'an insecure non-local API URL was accepted' >&2
	exit 1
fi
grep -qx 'status=failed' "$GITHUB_OUTPUT"
if [[ -e "$ACTION_TEST_ARGS" ]]; then
	echo 'CLI ran against an insecure API URL' >&2
	exit 1
fi

echo 'environment preflight Action contract: OK'
