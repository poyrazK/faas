#!/usr/bin/env bash
set -euo pipefail
umask 077

ACTION_PATH="${ACTION_PATH:-$(cd "$(dirname "$0")/.." && pwd)}"
# shellcheck source=../../deploy/src/cli.sh
source "$ACTION_PATH/../deploy/src/cli.sh"

if ! command -v jq >/dev/null 2>&1; then
	if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
		printf 'status=failed\ncode=runner_dependency_missing\n' >> "$GITHUB_OUTPUT"
	fi
	echo '::error::jq is required to report the PostgreSQL baseline check.' >&2
	exit 1
fi

result_dir="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/gregale-schema-check.XXXXXX")"
work_dir="$result_dir/work"
mkdir "$work_dir"
trap 'rm -rf "$work_dir"' EXIT

base_sha=""
head_sha=""
candidate_sha=""
approved_sha=""
handoff_sha=""
manifest_path=""
affected='[]'
report="$result_dir/report.json"

finish() {
	local exit_code="$1" status="$2" code="$3" next_step="$4"
	jq -n --arg status "$status" --arg code "$code" --arg next "$next_step" \
		--arg base "$base_sha" --arg head "$head_sha" --arg approved "$approved_sha" \
		--arg candidate "$candidate_sha" --arg handoff "$handoff_sha" --arg manifest "$manifest_path" --argjson affected "$affected" \
		'{schema_version:1, status:$status, code:$code, next_step:$next, base_sha:$base, head_sha:$head,
		  approved_manifest_sha256:$approved, candidate_manifest_sha256:$candidate,
		  handoff_sha256:$handoff, manifest_path:$manifest, affected_database_ids:$affected}' > "$report"
	if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
		{
			printf 'status=%s\ncode=%s\n' "$status" "$code"
			printf 'affected-database-ids=%s\ncandidate-sha256=%s\n' "$affected" "$candidate_sha"
			printf 'handoff-sha256=%s\n' "$handoff_sha"
			printf 'manifest-path=%s\nreport-file=%s\n' "$manifest_path" "$report"
		} >> "$GITHUB_OUTPUT"
	fi
	if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
		{
			printf '### PostgreSQL baseline check\n\n**%s** (%s)\n\n%s\n' "$status" "$code" "$next_step"
			jq -r '.[] | "- Database `\(.)`"' <<< "$affected"
		} >> "$GITHUB_STEP_SUMMARY"
	fi
	if (( exit_code != 0 )); then
		printf '::error::PostgreSQL baseline check %s (%s). %s\n' "$status" "$code" "$next_step" >&2
	fi
	exit "$exit_code"
}

commit_pattern='^([0-9a-f]{40}|[0-9a-f]{64})$'
manifest_name="${INPUT_MANIFEST:-}"
pin="${INPUT_EXPECTED_CANDIDATE_SHA256:-}"
approved_dir="${INPUT_APPROVED_SNAPSHOTS_DIR:-}"
candidate_dir="${INPUT_CANDIDATE_DIR:-}"
handoff_dir="${INPUT_HANDOFF_DIR:-}"
handoff_pin="${INPUT_EXPECTED_HANDOFF_SHA256:-}"
if [[ ! "${INPUT_BASE_SHA:-}" =~ $commit_pattern || ! "${INPUT_HEAD_SHA:-}" =~ $commit_pattern ]]; then
	finish 1 failed invalid_commit_sha 'Supply the full base and head commit SHAs.'
fi
base_sha="$INPUT_BASE_SHA"
head_sha="$INPUT_HEAD_SHA"
if [[ -z "$manifest_name" || "$manifest_name" == /* || "$manifest_name" == */ ||
	"$manifest_name" == *$'\n'* || "$manifest_name" == *$'\r'* || "$manifest_name" == *$'\t'* ||
	"/$manifest_name/" == *'//'* || "/$manifest_name/" == *'/../'* || "/$manifest_name/" == *'/./'* ]]; then
	finish 1 failed invalid_manifest_path 'Supply the same repository-relative manifest path for both commits.'
fi
if [[ -n "$handoff_dir" || -n "$handoff_pin" ]]; then
	if [[ -n "$approved_dir" || -n "$candidate_dir" || -n "$pin" ]]; then
		finish 1 failed invalid_evidence_inputs 'Supply the private handoff and its checksum, or supply the separate review evidence inputs.'
	fi
	if [[ -z "$handoff_dir" || ! "$handoff_pin" =~ ^[0-9a-f]{64}$ ]]; then
		finish 1 failed handoff_fingerprint_invalid 'Supply the handoff directory and the checksum from the trusted review output.'
	fi
elif [[ ! "$pin" =~ ^[0-9a-f]{64}$ ]]; then
	finish 1 failed candidate_fingerprint_invalid 'Supply the fingerprint pinned by the trusted review workflow.'
fi
if ! command -v git >/dev/null 2>&1; then
	finish 1 failed runner_dependency_missing 'Install Git on the trusted runner.'
fi

repository="${GITHUB_WORKSPACE:-$PWD}"
export GIT_NO_LAZY_FETCH=1 GIT_ALLOW_PROTOCOL="" GIT_TERMINAL_PROMPT=0
git_read=(git --no-replace-objects --literal-pathspecs -C "$repository")
if [[ "$("${git_read[@]}" rev-parse --verify --end-of-options "$base_sha^{commit}" 2>/dev/null)" != "$base_sha" ||
	"$("${git_read[@]}" rev-parse --verify --end-of-options "$head_sha^{commit}" 2>/dev/null)" != "$head_sha" ]]; then
	finish 1 failed commits_unavailable 'Fetch both exact commits before running this offline check.'
fi

read_manifest() {
	local commit="$1" target="$2" entry blob size
	local blob_pattern='^100(644|755) blob ([0-9a-f]{40}|[0-9a-f]{64})$'
	entry="$("${git_read[@]}" ls-tree --full-tree --format='%(objectmode) %(objecttype) %(objectname)' "$commit" -- "$manifest_name" 2>/dev/null)" || return 1
	[[ "$entry" =~ $blob_pattern ]] || return 1
	blob="${BASH_REMATCH[2]}"
	size="$("${git_read[@]}" cat-file -s "$blob" 2>/dev/null)" || return 1
	[[ "$size" =~ ^[0-9]{1,5}$ ]] && (( size <= 65536 )) || return 1
	"${git_read[@]}" cat-file blob "$blob" > "$target" 2>/dev/null
}

if ! read_manifest "$base_sha" "$work_dir/approved.json"; then
	finish 1 blocked base_manifest_unavailable 'Provide a regular digest manifest at the configured path in the base commit.'
fi
if ! read_manifest "$head_sha" "$work_dir/proposed.json"; then
	finish 1 blocked head_manifest_unavailable 'Commit a regular adopted digest manifest at the configured path in the head commit.'
fi

if [[ -n "$handoff_dir" ]]; then
	[[ "$handoff_dir" == /* ]] || handoff_dir="$repository/$handoff_dir"
	evidence_args=(--handoff "$handoff_dir" --expected-handoff-sha256 "$handoff_pin")
else
	if [[ -z "$approved_dir" || -z "$candidate_dir" ]]; then
		finish 1 failed evidence_unavailable 'Retrieve the approved snapshots and reviewed candidate through the trusted workflow.'
	fi
	[[ "$approved_dir" == /* ]] || approved_dir="$repository/$approved_dir"
	[[ "$candidate_dir" == /* ]] || candidate_dir="$repository/$candidate_dir"
	shopt -s nullglob
	approved_snapshots=("$approved_dir"/*.json)
	if [[ ! -d "$candidate_dir" || ${#approved_snapshots[@]} == 0 ]]; then
		finish 1 failed evidence_unavailable 'Retrieve the approved snapshots and reviewed candidate through the trusted workflow.'
	fi
	evidence_args=("$candidate_dir" --expected-candidate-sha256 "$pin" "${approved_snapshots[@]}")
fi
if ! cli="$(RUNNER_TEMP="$work_dir" gregale_cli "$ACTION_PATH/../deploy" 2>/dev/null)"; then
	finish 1 failed cli_unavailable 'Use a pinned release of the Action with a bundled Gregale CLI.'
fi

review_status=0
(
	cd "$work_dir"
	env -i HOME="$work_dir" XDG_CONFIG_HOME="$work_dir" PATH="$PATH" \
		"$cli" --non-interactive postgres schema review "${evidence_args[@]}" \
		--manifest "$work_dir/approved.json" --proposed-manifest "$work_dir/proposed.json" --json
) > "$work_dir/review.json" 2> "$work_dir/review.stderr" || review_status=$?

# Publish only validated identities and the verified Git blob. Catalog object names,
# file paths from private artifacts, and raw CLI errors stay in the temporary directory.
if (( review_status == 2 )); then
	code="$(jq -ers 'select(length == 1) | .[0] | select(.schema_version == 1 and .status == "blocked") |
		.code | strings | select(test("\\A[a-z0-9_]{1,64}\\z"))' "$work_dir/review.json" 2>/dev/null)" || code=""
	case "$code" in
		approved_baseline_changed) finish 1 blocked "$code" 'Regenerate and review a candidate from the current base manifest.' ;;
		proposed_manifest_invalid|proposed_manifest_mismatch) finish 1 blocked "$code" 'Commit the digest manifest produced by adopting the verified candidate.' ;;
		approved_manifest_invalid) finish 1 blocked "$code" 'Verify the approved manifest at the base commit.' ;;
		approved_snapshot_mismatch) finish 1 blocked "$code" 'Retrieve the approved snapshots that match the base manifest.' ;;
		handoff_unavailable) finish 1 failed "$code" 'Retrieve the complete private handoff from the trusted review workflow.' ;;
		handoff_invalid|handoff_fingerprint_mismatch|handoff_file_mismatch)
			finish 1 blocked "$code" 'Retrieve the exact handoff exported by the trusted review workflow and verify its checksum.' ;;
		candidate_fingerprint_mismatch|candidate_directory_unavailable|candidate_manifest_invalid|candidate_review_mismatch|candidate_target_mismatch|candidate_inventory_mismatch|candidate_snapshot_mismatch)
			finish 1 blocked "$code" 'Retrieve the reviewed candidate and verify its fingerprint and private evidence.' ;;
	esac
fi
if (( review_status != 0 )) || ! verified="$(jq -csre --arg pin "$pin" --arg handoff "$handoff_pin" '
	select(length == 1) | .[0] | select(.schema_version == 1 and .status == "proposal_verified" and .code == "schema_proposal_verified"
	  and (.candidate_manifest_sha256 | strings | test("\\A[0-9a-f]{64}\\z"))
	  and .proposed_manifest_sha256 == .candidate_manifest_sha256
	  and (if $handoff == "" then .candidate_manifest_sha256 == $pin else .handoff.sha256 == $handoff end)
	  and (.approved_manifest_sha256 | strings | test("\\A[0-9a-f]{64}\\z"))
	  and (.affected_database_ids | type == "array" and length > 0 and length <= 36 and
	    all(.[]; type == "string" and test("\\A[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\z"))))
' "$work_dir/review.json" 2>/dev/null)"; then
	finish 1 failed review_unavailable 'Use a Gregale release that supports verifying proposed manifests and rerun the check.'
fi

approved_sha="$(jq -r '.approved_manifest_sha256' <<< "$verified")"
affected="$(jq -c '.affected_database_ids' <<< "$verified")"
candidate_sha="$(jq -r '.candidate_manifest_sha256' <<< "$verified")"
handoff_sha="$handoff_pin"
manifest_path="$result_dir/postgres-schema.json"
mv "$work_dir/proposed.json" "$manifest_path"
finish 0 verified schema_proposal_verified 'Use the verified digest manifest for live environment preflight.'
