#!/usr/bin/env bash
# Run a qualification and server-side promotion preview as one CI gate.
# Never enable xtrace: OIDC assertions and Gregale bearers stay in memory.
set -euo pipefail
umask 077

ACTION_PATH="${ACTION_PATH:-$(cd "$(dirname "$0")/.." && pwd)}"
VERSION_FILE="$ACTION_PATH/../deploy/src/version.txt"
# shellcheck source=../../deploy/src/cli.sh
source "$ACTION_PATH/../deploy/src/cli.sh"
API_BASE="${INPUT_API_BASE:-https://api.gregale.dev}"
while [[ "$API_BASE" == */ ]]; do API_BASE="${API_BASE%/}"; done
tmp_dir="$(mktemp -d)"
FAAS_TOKEN=""
oidc_jwt=""
schema_missing='{"status":"unknown","code":"postgres_schema_verdict_unavailable","databases":[]}'
writer_missing='{"status":"insufficient_evidence","code":"postgres_writer_preflight_unavailable","retryable":false,"next_step":"Check the reviewed writer manifest and use a Gregale release that supports writer verdicts."}'
schema_manifest_path="${INPUT_POSTGRES_SCHEMA_BASELINES:-}"
schema_review_status=not_requested
schema_review_code=""
reviewed_schema_sha=""
release_schema_sha=""
if [[ -n "${INPUT_POSTGRES_SCHEMA_REVIEW_REPORT:-}" || -n "${INPUT_POSTGRES_SCHEMA_RELEASE_COMMIT:-}" ]]; then
	schema_review_status=failed
	schema_review_code=postgres_schema_release_check_unavailable
fi
trap 'unset FAAS_TOKEN oidc_jwt; rm -rf "$tmp_dir"' EXIT

schema_review_outputs() {
	printf 'postgres-schema-review-status=%s\npostgres-schema-review-code=%s\n' "$schema_review_status" "$schema_review_code"
	printf 'postgres-schema-reviewed-sha256=%s\npostgres-schema-release-sha256=%s\n' "$reviewed_schema_sha" "$release_schema_sha"
}

schema_review_summary() {
	if [[ "$schema_review_status" != "not_requested" ]]; then
		echo "- **PostgreSQL schema review report:** \`$schema_review_status\` (\`$schema_review_code\`)"
		echo "- **Reviewed manifest fingerprint:** \`${reviewed_schema_sha:-unavailable}\`"
		echo "- **Release manifest fingerprint:** \`${release_schema_sha:-unavailable}\`"
	fi
}

fail() {
	echo "::error::$1" >&2
	if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
		{
			printf 'status=%s\ncan-promote=false\n' "${2:-failed}"
			schema_review_outputs
			if [[ "$schema_review_status" != "not_requested" && "$schema_review_status" != verified ]]; then
				printf 'postgres-schema-status=not_requested\npostgres-schema-code=\npostgres-schema-next-action=none\npostgres-schema-databases=[]\n'
			elif [[ -n "$schema_manifest_path" ]]; then
				printf 'postgres-schema-status=unknown\n'
				printf 'postgres-schema-code=postgres_schema_verdict_unavailable\n'
				printf 'postgres-schema-next-action=check_evidence\n'
				printf 'postgres-schema-databases=[]\n'
			fi
			if [[ -n "${INPUT_POSTGRES_WRITER_EVIDENCE:-}" ]]; then
				printf 'postgres-writer-status=insufficient_evidence\n'
				printf 'postgres-writer-code=postgres_writer_preflight_unavailable\n'
				printf 'postgres-writer-retryable=false\n'
			fi
		} >> "$GITHUB_OUTPUT"
	fi
	if [[ -n "${GITHUB_STEP_SUMMARY:-}" && "$schema_review_status" != "not_requested" ]]; then
		{
			echo '### Gregale environment promotion preflight'
			schema_review_summary
		} >> "$GITHUB_STEP_SUMMARY"
	fi
	exit 1
}

if [[ -z "${INPUT_PROJECT:-}" || -z "${INPUT_FROM:-}" || -z "${INPUT_TO:-}" || -z "${INPUT_PROFILE:-}" ]]; then
	fail "project, from, to, and profile inputs are required"
fi
if [[ ! "${INPUT_PROJECT}" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]]; then
	fail "project must be a Gregale project slug"
fi
if [[ ! "${INPUT_FROM}" =~ ^[a-z0-9]([a-z0-9-]{0,31}[a-z0-9])?$ ||
	  ! "${INPUT_TO}" =~ ^[a-z0-9]([a-z0-9-]{0,31}[a-z0-9])?$ ||
	  "${INPUT_FROM}" == "${INPUT_TO}" || "${INPUT_FROM}" == "default" || "${INPUT_TO}" == "default" ]]; then
	fail "from and to must be different registered environment slugs"
fi
if [[ "${INPUT_SYNC_CONFIG:-false}" != "true" && "${INPUT_SYNC_CONFIG:-false}" != "false" ]]; then
	fail "sync-config must be true or false"
fi
if [[ "$API_BASE" != https://* && ! "$API_BASE" =~ ^http://(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?(/|$) ]]; then
	fail "api-base must use HTTPS (HTTP is permitted only for localhost)"
fi
CLI=""
if [[ ! -f "$VERSION_FILE" ]] || ! CLI="$(gregale_cli "$ACTION_PATH/../deploy")"; then
	fail "bundled Gregale CLI is missing or does not match SHA256SUMS; use a tagged Action release"
fi
if ! command -v jq >/dev/null 2>&1 || ! command -v curl >/dev/null 2>&1; then
	fail "jq and curl are required on the GitHub Actions runner"
fi
if [[ -n "${GITHUB_WORKSPACE:-}" ]]; then
	cd "$GITHUB_WORKSPACE"
fi
if [[ ! -r "${INPUT_PROFILE}" ]]; then
	fail "qualification profile is not readable: ${INPUT_PROFILE}"
fi
if [[ "$schema_review_status" == "not_requested" && -n "$schema_manifest_path" && ! -r "$schema_manifest_path" ]]; then
	fail "the PostgreSQL schema manifest is not readable"
fi

if [[ -n "${INPUT_POSTGRES_WRITER_EVIDENCE:-}" &&
	  ( ! -f "$INPUT_POSTGRES_WRITER_EVIDENCE" || ! -r "$INPUT_POSTGRES_WRITER_EVIDENCE" ) ]]; then
	fail "the PostgreSQL writer evidence manifest is not a readable file"
fi

if [[ "$schema_review_status" != "not_requested" ]]; then
	if [[ -z "${INPUT_POSTGRES_SCHEMA_REVIEW_REPORT:-}" ]]; then
		schema_review_code=postgres_schema_review_report_unavailable
		fail 'Provide the successful baseline check report from trusted CI.'
	fi
	if [[ -z "${INPUT_POSTGRES_SCHEMA_RELEASE_COMMIT:-}" || -z "$schema_manifest_path" ]]; then
		schema_review_code=postgres_schema_release_inputs_missing
		fail 'Provide the full release commit SHA and a repository-relative postgres-schema-baselines path for the review report.'
	fi
	review_exit=0
	env -i PATH="$PATH" HOME="${HOME:-$tmp_dir}" "$CLI" --non-interactive postgres schema verify \
		--review-report "$INPUT_POSTGRES_SCHEMA_REVIEW_REPORT" --release-commit "$INPUT_POSTGRES_SCHEMA_RELEASE_COMMIT" \
		--manifest "$schema_manifest_path" --out "$tmp_dir/release-schema.json" --json \
		> "$tmp_dir/schema-review.json" 2> "$tmp_dir/schema-review.stderr" || review_exit=$?
	if ! review="$(jq -cse '
		def digest: type == "string" and test("\\A[0-9a-f]{64}\\z");
		select(length == 1) | .[0] | select(.schema_version == 1 and (.status | IN("verified", "blocked", "failed")))
		| select(.code | strings | test("\\Apostgres_schema_(review_report|release)_[a-z0-9_]{1,64}\\z"))
		| {status, code, release_commit, reviewed: ((.reviewed_manifest_sha256 | select(digest)) // ""),
		    release: ((.release_manifest_sha256 | select(digest)) // "")}
	' "$tmp_dir/schema-review.json" 2>/dev/null)"; then
		fail 'Use a bundled Gregale CLI that supports verifying the committed schema manifest against the PR report.'
	fi
	reviewed_schema_sha="$(jq -r '.reviewed' <<< "$review")"
	release_schema_sha="$(jq -r '.release' <<< "$review")"
	review_result="$(jq -r '.status + ":" + .code' <<< "$review")"
	case "$review_exit:$review_result" in
		0:verified:postgres_schema_release_manifest_verified)
			if [[ -z "$release_schema_sha" || "$release_schema_sha" != "$reviewed_schema_sha" || ! -f "$tmp_dir/release-schema.json" ||
				"$(jq -r '.release_commit' <<< "$review")" != "$INPUT_POSTGRES_SCHEMA_RELEASE_COMMIT" ]]; then
				fail 'The review check did not return a verified file for the exact release commit.'
			fi
			schema_review_status=verified
			schema_review_code=postgres_schema_release_manifest_verified
			schema_manifest_path="$tmp_dir/release-schema.json"
			;;
		1:failed:postgres_schema_review_report_unavailable)
			schema_review_code=postgres_schema_review_report_unavailable
			fail 'Retrieve the successful baseline check report from trusted CI.'
			;;
		2:blocked:postgres_schema_review_report_invalid)
			schema_review_status=blocked
			schema_review_code=postgres_schema_review_report_invalid
			fail 'Use a verified version 1 baseline check report from trusted CI.' blocked
			;;
		2:blocked:postgres_schema_release_manifest_mismatch)
			schema_review_status=blocked
			schema_review_code=postgres_schema_release_manifest_mismatch
			fail 'Review the manifest in the release commit and rerun the baseline check.' blocked
			;;
		1:failed:postgres_schema_release_commit_unavailable|1:failed:postgres_schema_release_commit_invalid|1:failed:postgres_schema_release_manifest_path_invalid|1:failed:postgres_schema_release_manifest_write_failed)
			schema_review_code="${review_result#*:}"
			fail 'Check the exact release commit, manifest path, and runner files, then retry the review check.'
			;;
		2:blocked:postgres_schema_release_manifest_unavailable|2:blocked:postgres_schema_release_manifest_invalid)
			schema_review_status=blocked
			schema_review_code="${review_result#*:}"
			fail 'Commit a valid regular schema manifest at the configured path in the release commit.' blocked
			;;
		*) fail 'The CLI did not return a recognized schema review result.' ;;
	esac
fi

cli_version="$(<"$VERSION_FILE")"
echo "gregale CLI version: $cli_version"

if [[ -n "${INPUT_API_KEY:-}" ]]; then
	FAAS_TOKEN="$INPUT_API_KEY"
else
	if [[ -z "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" || -z "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}" ]]; then
		fail "authentication unavailable: pass api-key or grant permissions: id-token: write"
	fi
	if [[ -z "${INPUT_OIDC_AUDIENCE:-}" ]]; then
		fail "oidc-audience must not be empty"
	fi
	if ! oidc_jwt="$(curl --fail --silent --show-error --get \
		-H "Authorization: Bearer ${ACTIONS_ID_TOKEN_REQUEST_TOKEN}" \
		--data-urlencode "audience=${INPUT_OIDC_AUDIENCE}" \
		"$ACTIONS_ID_TOKEN_REQUEST_URL" | jq -er '.value | strings | select(length > 0)')"; then
		fail "could not request a GitHub Actions OIDC assertion"
	fi
	exchange_body="$(jq -n --arg token "$oidc_jwt" --arg aud "$INPUT_OIDC_AUDIENCE" \
		'{provider:"github",token:$token,aud:$aud,capability:"environment-preflight"}')"
	http_status="$(curl --silent --show-error --output "$tmp_dir/exchange.json" --write-out '%{http_code}' \
		-H 'Content-Type: application/json' -H 'Accept: application/json' \
		--data-binary "$exchange_body" "${API_BASE}/v1/auth/oidc/exchange" 2>/dev/null || true)"
	unset oidc_jwt exchange_body
	if [[ "$http_status" != 2?? ]] || ! jq -e '
		(.scopes | sort) == ["project_environments:qualify", "project_environments:read"] and
		(.bearer | type == "string" and test("^fp_oidc_[0-9a-f]{48}$"))
	' "$tmp_dir/exchange.json" >/dev/null 2>&1; then
		fail "Gregale did not issue the expected environment-preflight-only bearer; verify the GitHub OIDC trust binding"
	fi
	FAAS_TOKEN="$(jq -er '.bearer' "$tmp_dir/exchange.json")"
fi

args=(projects environments preflight "$INPUT_PROJECT" --from "$INPUT_FROM" --to "$INPUT_TO" --profile "$INPUT_PROFILE" --json)
if [[ "${INPUT_SYNC_CONFIG:-false}" == "true" ]]; then
	args+=(--sync-config)
fi
if [[ -n "$schema_manifest_path" ]]; then
	args+=(--postgres-schema-baselines "$schema_manifest_path")
fi
if [[ -n "${INPUT_POSTGRES_WRITER_EVIDENCE:-}" ]]; then
	args+=(--postgres-writer-evidence "$INPUT_POSTGRES_WRITER_EVIDENCE" --postgres-writer-verdict-only)
fi
set +e
FAAS_API="$API_BASE" FAAS_TOKEN="$FAAS_TOKEN" FAAS_JSON=1 "$CLI" "${args[@]}" >"$tmp_dir/result.json" 2>"$tmp_dir/cli.stderr"
cli_status=$?
set -e
if ! jq -e 'type == "object" and (.status == "ready" or .status == "blocked")' "$tmp_dir/result.json" >/dev/null 2>&1; then
	if [[ -s "$tmp_dir/cli.stderr" ]]; then
		sed -E \
			-e 's/fp_oidc_[[:xdigit:]]{48}/[REDACTED]/g' \
			-e 's/(Bearer )[A-Za-z0-9._-]+/\1[REDACTED]/g' \
			-e 's/FAAS_TOKEN=[^[:space:]]+/FAAS_TOKEN=[REDACTED]/g' \
			"$tmp_dir/cli.stderr" >&2
	fi
	fail "Gregale environment preflight did not return a qualification result"
fi

status="$(jq -r '.status' "$tmp_dir/result.json")"
qualification_id="$(jq -r '.qualification.id // empty' "$tmp_dir/result.json")"
can_promote="$(jq -r '.promotion_preview.can_promote // false' "$tmp_dir/result.json")"
approval_required="$(jq -r '.promotion_preview.approval_required // false' "$tmp_dir/result.json")"
blocking_reasons="$(jq -c '.blocking_reasons // []' "$tmp_dir/result.json")"
schema_status=not_requested
schema_code=""
schema_fingerprint=""
schema_next_action=none
schema_next_step=""
schema_databases='[]'
if [[ -n "$schema_manifest_path" ]]; then
	schema_fingerprint="$(jq -r '.promotion_preview.postgres_schema_manifest_sha256 | strings | select(test("\\A[0-9a-f]{64}\\z"))' "$tmp_dir/result.json")"
	schema_verdict="$(jq -c --arg fingerprint "$schema_fingerprint" --arg release_fingerprint "$release_schema_sha" --argjson unavailable "$schema_missing" '
		def sha256: if type == "string" then test("\\A[0-9a-f]{64}\\z") else false end;
		def valid_code: strings | test("\\Apostgres_schema_[a-z0-9_]{1,80}\\z");
		def database_verdict:
			objects
			| select(.database_id | strings | test("\\A[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\\z"))
			| select(.status | IN("match", "drift", "unknown"))
			| select(.code | valid_code)
			| {database_id, status, code};
		.promotion_preview.postgres_schema
		| if $fingerprint == "" or type != "object" then $unavailable
		elif $release_fingerprint != "" and $fingerprint != $release_fingerprint then $unavailable | .code = "postgres_schema_manifest_mismatch"
		elif (.status == "unknown" and .code == "postgres_schema_manifest_mismatch") or
			((.manifest_sha256 | sha256) and .manifest_sha256 != $fingerprint) then
			$unavailable | .code = "postgres_schema_manifest_mismatch"
		elif .manifest_sha256 != $fingerprint or
			(.status | IN("match", "drift", "unknown") | not) or
			((.code | valid_code) // false | not) then $unavailable
		else
			(.databases | if type == "array" then . else [] end) as $rows
			| {status, code, databases: [$rows[] | database_verdict]}
			| if .status == "match" and (.code != "postgres_schema_matches_baselines" or
				(.databases | length) == 0 or (.databases | length) != ($rows | length) or
				any(.databases[]; .status != "match" or .code != "postgres_schema_matches_baseline")) then
				$unavailable
			else . end
		end
	' "$tmp_dir/result.json")"
	schema_status="$(jq -r '.status' <<< "$schema_verdict")"
	schema_code="$(jq -r '.code' <<< "$schema_verdict")"
	schema_databases="$(jq -c '.databases' <<< "$schema_verdict")"
	if [[ "$schema_status" != "match" ]]; then
		status=blocked
		can_promote=false
		case "$schema_status:$schema_code" in
			drift:*)
				schema_next_action=compare_baseline
				schema_next_step="Run \`gregale postgres schema compare --manifest\` with the reviewed manifest and its approved private snapshots. Review the changes before rerunning preflight."
				;;
			unknown:postgres_schema_inventory_mismatch|unknown:postgres_schema_destination_mismatch)
				schema_next_action=review_bindings
				schema_next_step="Review the destination bindings and their approved baselines before rerunning preflight."
				;;
			unknown:postgres_schema_catalog_limit_exceeded)
				schema_next_action=check_evidence
				schema_next_step="A destination schema exceeds the catalog size limit. Review the affected database before preparing a new plan."
				;;
			unknown:postgres_schema_evidence_unavailable|unknown:postgres_schema_inventory_unavailable)
				schema_next_action=retry_preflight
				schema_next_step="Check that PostgreSQL catalog and binding reads are available, then retry preflight with the same reviewed manifest."
				;;
			unknown:postgres_schema_manifest_mismatch)
				schema_next_action=check_evidence
				schema_next_step="Verify the manifest configured for this job and rerun preflight with the reviewed file."
				;;
			*)
				schema_next_action=check_evidence
				schema_next_step="Check the reviewed manifest and use a Gregale release that returns verified schema verdicts."
				;;
		esac
	fi
fi
[[ "$qualification_id" =~ ^[A-Za-z0-9-]+$ ]] || qualification_id=""
writer_status=not_requested
writer_code=""
writer_retryable=false
writer_next_step=""
if [[ -n "${INPUT_POSTGRES_WRITER_EVIDENCE:-}" ]]; then
	writer_verdict="$(jq -c --arg qualification "$qualification_id" '
		def sha: strings | select(test("^[0-9a-f]{40}$") and . != ("0" * 40));
		try (
			.promotion_preview.postgres_writer_preflight
			| select(.qualification_id == $qualification and $qualification != "")
			| select(.status | IN("passed", "stale", "failed", "blocked", "pending", "expired", "insufficient_evidence"))
			| select(.code | strings | test("^[a-z0-9_]{1,100}$"))
			| select(.retryable | type == "boolean")
			| select(.next_step | strings | length > 0 and length <= 500)
			| {
				status, code, retryable, next_step,
				running_sha: ((.destination.commit_sha | sha) // ""),
				reviewed_base_sha: ((.reviewed_base_sha | sha) // "")
			}
			| select(.reviewed_base_sha != "")
			| select(.status != "passed" or
				(.code == "writer_cases_passed" and .retryable == false and .running_sha == .reviewed_base_sha))
		) catch empty
	' "$tmp_dir/result.json")"
	writer_verdict="${writer_verdict:-$writer_missing}"
	writer_status="$(jq -r '.status' <<< "$writer_verdict")"
	writer_code="$(jq -r '.code' <<< "$writer_verdict")"
	writer_retryable="$(jq -r '.retryable' <<< "$writer_verdict")"
	writer_next_step="$(jq -r '.next_step' <<< "$writer_verdict")"
	if [[ "$writer_status" != "passed" ]]; then
		status=blocked
		can_promote=false
		blocking_reasons="$(jq -c --argjson verdict "$writer_verdict" '
			if index($verdict.next_step) == null then . + [$verdict.next_step] else . end
		' <<< "$blocking_reasons")"
	fi
fi
if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
	{
		printf 'status=%s\n' "$status"
		printf 'qualification-id=%s\n' "$qualification_id"
		printf 'can-promote=%s\n' "$can_promote"
		printf 'approval-required=%s\n' "$approval_required"
		printf 'blocking-reasons=%s\n' "$blocking_reasons"
		printf 'postgres-schema-status=%s\n' "$schema_status"
		printf 'postgres-schema-code=%s\n' "$schema_code"
		printf 'postgres-schema-next-action=%s\n' "$schema_next_action"
		printf 'postgres-schema-databases=%s\n' "$schema_databases"
		schema_review_outputs
		printf 'postgres-writer-status=%s\n' "$writer_status"
		printf 'postgres-writer-code=%s\n' "$writer_code"
		printf 'postgres-writer-retryable=%s\n' "$writer_retryable"
		printf 'cli-version=%s\n' "$cli_version"
	} >> "$GITHUB_OUTPUT"
fi

if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
	{
		echo '### Gregale environment promotion preflight'
		echo
		echo "- **Project:** \`${INPUT_PROJECT}\`"
		echo "- **Environments:** \`${INPUT_FROM}\` → \`${INPUT_TO}\`"
		echo "- **Result:** **${status}**"
		echo "- **Qualification:** \`${qualification_id:-unavailable}\`"
		echo "- **Promotion allowed:** \`${can_promote}\`"
		echo "- **Separate approval required:** \`${approval_required}\`"
		schema_review_summary
		if [[ "$schema_status" != "not_requested" ]]; then
			echo "- **PostgreSQL schema:** \`$schema_status\` (\`$schema_code\`)"
			echo "- **Approved schema manifest fingerprint:** \`${schema_fingerprint:-unavailable}\`"
			jq -r '.[] | "- **PostgreSQL database:** " + (.database_id | @html) + " " + (.status | @html) + " (" + (.code | @html) + ")"' <<< "$schema_databases"
			if [[ -n "$schema_next_step" ]]; then
				echo "- **Schema next step:** $schema_next_step"
			fi
		fi
		if [[ "$writer_status" != "not_requested" ]]; then
			echo "- **PostgreSQL staged writer:** \`$writer_status\` (\`$writer_code\`)"
			echo "- **Writer check retryable:** \`$writer_retryable\`"
			jq -r '
				"- **Running destination commit:** `" + (.running_sha | select(. != null and . != "")) + "`",
				"- **Reviewed rehearsal base:** `" + (.reviewed_base_sha | select(. != null and . != "")) + "`",
				"- **Writer next step:** " + (.next_step | gsub("[\\r\\n]"; " ") | @html)
			' <<< "$writer_verdict"
		fi
		jq -r --arg writer_next_step "$writer_next_step" '.[] | select(. != $writer_next_step) | gsub("[\\r\\n]"; " ") | "- **Blocker:** " + @html' <<< "$blocking_reasons"
	} >> "$GITHUB_STEP_SUMMARY"
fi

if [[ "$cli_status" -ne 0 || "$status" != "ready" || "$can_promote" != "true" ]]; then
	# The qualification may pass while promotion remains blocked by policy,
	# release drift, or a required approval. The step deliberately fails closed.
	exit 1
fi
