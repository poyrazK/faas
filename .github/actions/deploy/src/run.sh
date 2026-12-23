#!/usr/bin/env bash
# src/run.sh — Gregale deploy action runner (issue #270 / ADR-093).
#
# Two sub-commands:
#   validate — checks authentication inputs, app, format, and bundled CLI.
#   deploy   — invokes the vendored gregale binary, optionally waits
#              for the deployment to settle, writes outputs to
#              $GITHUB_OUTPUT.
#
# SECURITY: set -euo pipefail only — never -x. Anything routed to
# GITHUB_OUTPUT or ::error is grep-clean of the bearer token. The
# token is set via FAAS_TOKEN env, which the vendored CLI reads via
# pkg/api/client.go:199-201 (Authorization: Bearer header). The
# token never appears in stdout or stderr of gregale itself.
#
# The token never appears in $GITHUB_OUTPUT either — that channel
# propagates customer-output identifiers (deployment_id, status, url)
# only. The api-key input is consumed inside the run step's env block
# and dropped.

set -euo pipefail

# Resolve the action path so the script works whether invoked from
# ${{ github.action_path }} or directly (tests).
ACTION_PATH="${ACTION_PATH:-$(cd "$(dirname "$0")/.." && pwd)}"
# Resolved by cmd_validate: releases vendor bin/gregale.gz (src/cli.sh).
BIN="$ACTION_PATH/bin/gregale"
VERSION_FILE="$ACTION_PATH/src/version.txt"
# Next to this script, so tests that source run.sh find it too.
# shellcheck source=cli.sh
source "$(dirname "${BASH_SOURCE[0]}")/cli.sh"

# Helper: surface a GitHub Actions error and exit.
# Usage: die "message"
die() {
    echo "::error::$1" >&2
    exit 1
}

# deployment_id_from_json prints the first deployment id in a queued receipt.
# The API returns the id as a dashed UUID; 32 bare hex characters are accepted
# too. It prints nothing and still succeeds when there is no id, so the caller
# can report that: this script runs with `set -euo pipefail`, where a grep that
# matches nothing would otherwise end the step without a message.
deployment_id_from_json() {
	printf '%s' "$1" |
		grep -oE '"id"[[:space:]]*:[[:space:]]*"([0-9a-fA-F]{32}|[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12})"' |
		head -1 | cut -d'"' -f4 || true
}

# GitHub-native visibility is deliberately best-effort. A customer may use a
# token that cannot write Checks, or run the action outside GitHub Actions; in
# either case the Gregale deployment must keep working and the deployment URL
# remains available through the action output.
write_step_summary() {
	local status="$1" dep_id="$2" url="$3" rollout="${4:-standard}"
	if [ -z "${GITHUB_STEP_SUMMARY:-}" ]; then
		return
	fi
	{
		echo "### Gregale deployment"
		echo
		echo "- **Status:** \`$status\`"
		echo "- **Rollout:** \`$rollout\`"
		echo "- **Deployment:** [$dep_id]($url)"
		if [ "$status" = "queued" ]; then
			if [ "$rollout" = "safe" ]; then
				echo "- The balanced health-gated rollout will continue on Gregale; follow the deployment link for live progress."
			else
				echo "- The workflow returned without waiting; follow the deployment link for live progress."
			fi
		fi
	} >> "$GITHUB_STEP_SUMMARY"
}

check_run_request() {
	local status="$1" conclusion="$2" dep_id="$3" url="$4" title="$5"
	local display_status="${6:-$status}"
	local summary="${7:-Deployment ${dep_id} is ${display_status}.}"
	local repo="${GITHUB_REPOSITORY:-}" sha token="${GITHUB_TOKEN:-}"
	sha="$(check_run_commit)"
	local api_base="${GITHUB_API_URL:-https://api.github.com}"
	if [ -z "$repo" ] || [ -z "$sha" ] || [ -z "$token" ]; then
		return
	fi
	if ! command -v jq >/dev/null 2>&1; then
		echo "::warning::jq is unavailable; skipped GitHub Check Run publication" >&2
		return
	fi

	local payload response_file http_status check_name="Gregale deployment"
	if [ -n "${INPUT_STAGE_VERIFICATION_PATH:-}" ]; then
		check_name="Gregale staged production release"
	elif [ "${INPUT_WAIT:-true}" = "false" ]; then
		check_name="Gregale deployment queued"
	fi
	if [ "$status" = "completed" ]; then
		payload="$(jq -n \
			--arg name "$check_name" \
			--arg head_sha "$sha" \
			--arg status "$status" \
			--arg conclusion "$conclusion" \
			--arg details_url "$url" \
			--arg title "$title" \
			--arg summary "$summary" \
			'{name:$name, head_sha:$head_sha, status:$status, conclusion:$conclusion, details_url:$details_url, output:{title:$title, summary:$summary}}')"
	else
		payload="$(jq -n \
		--arg name "$check_name" \
		--arg head_sha "$sha" \
		--arg status "$status" \
		--arg details_url "$url" \
		--arg title "$title" \
			--arg summary "$summary" \
		'{name:$name, head_sha:$head_sha, status:$status, details_url:$details_url, output:{title:$title, summary:$summary}}')"
	fi
	response_file="$(mktemp "${RUNNER_TEMP:-/tmp}/gregale-check-run.XXXXXX")" || return
	http_status="$(curl --silent --show-error --output "$response_file" --write-out '%{http_code}' \
		--request POST \
		-H "Accept: application/vnd.github+json" \
		-H "Authorization: Bearer ${token}" \
		-H "X-GitHub-Api-Version: 2022-11-28" \
		-H "Content-Type: application/json" \
		--data "$payload" \
		"${api_base%/}/repos/${repo}/check-runs" 2>/dev/null || true)"
	if [[ "$http_status" != 2?? ]]; then
		echo "::warning::GitHub Check Run was not created (HTTP ${http_status:-unknown}); grant checks: write to enable it" >&2
		rm -f "$response_file"
		return
	fi
	GITHUB_CHECK_RUN_ID="$(jq -r '.id // empty' "$response_file")"
	rm -f "$response_file"
	if [ -n "$GITHUB_CHECK_RUN_ID" ]; then
		echo "check-run-id=$GITHUB_CHECK_RUN_ID" >> "$GITHUB_OUTPUT"
	fi
}

check_run_update() {
	local status="$1" conclusion="$2" dep_id="$3" url="$4" title="$5"
	local summary="${6:-Deployment ${dep_id} is ${status}.}"
	local repo="${GITHUB_REPOSITORY:-}" token="${GITHUB_TOKEN:-}" check_id="${GITHUB_CHECK_RUN_ID:-}"
	local api_base="${GITHUB_API_URL:-https://api.github.com}"
	if [ -z "$repo" ] || [ -z "$token" ] || [ -z "$check_id" ] || ! command -v jq >/dev/null 2>&1; then
		return
	fi

	local payload
	payload="$(jq -n \
		--arg status "$status" \
		--arg conclusion "$conclusion" \
		--arg details_url "$url" \
		--arg title "$title" \
		--arg summary "$summary" \
		'{status:$status, conclusion:$conclusion, details_url:$details_url, output:{title:$title, summary:$summary}}')"
	local http_status
	http_status="$(curl --silent --show-error --output /dev/null --write-out '%{http_code}' \
		--request PATCH \
		-H "Accept: application/vnd.github+json" \
		-H "Authorization: Bearer ${token}" \
		-H "X-GitHub-Api-Version: 2022-11-28" \
		-H "Content-Type: application/json" \
		--data "$payload" \
		"${api_base%/}/repos/${repo}/check-runs/${check_id}" 2>/dev/null || true)"
	if [[ "$http_status" != 2?? ]]; then
		echo "::warning::GitHub Check Run ${check_id} could not be updated (HTTP ${http_status:-unknown})" >&2
	fi
}

cmd_validate() {
    if [ -z "${INPUT_APP:-}" ]; then
        die "missing required input: app"
    fi
	if [[ ! "${INPUT_APP}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
		die "invalid app slug: use letters, numbers, dot, underscore, or hyphen"
	fi
    if [ -z "${FAAS_TOKEN:-}" ]; then
		if [ -z "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ] || [ -z "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}" ]; then
			die "authentication unavailable: pass api-key or grant permissions: id-token: write"
		fi
    fi
    if [ "${INPUT_FORMAT:-tarball}" != "tarball" ]; then
        die "unsupported input format: ${INPUT_FORMAT} (only tarball is currently supported)"
    fi
	if [ "${INPUT_WAIT:-true}" != "true" ] && [ "${INPUT_WAIT:-true}" != "false" ]; then
		die "wait must be true or false"
	fi
	if [[ ! "${INPUT_WAIT_TIMEOUT:-1200}" =~ ^[0-9]+$ ]] || [ "${INPUT_WAIT_TIMEOUT:-1200}" -le 0 ]; then
		die "wait-timeout must be a positive integer"
	fi
	if [ "${INPUT_ROLLOUT:-standard}" != "standard" ] && [ "${INPUT_ROLLOUT:-standard}" != "safe" ]; then
		die "rollout must be standard or safe"
	fi
	if [ -n "${INPUT_ENVIRONMENT:-}" ] && { [[ ! "${INPUT_ENVIRONMENT}" =~ ^[a-z0-9]([a-z0-9-]{0,31}[a-z0-9])?$ ]] || [ "${INPUT_ENVIRONMENT}" = "default" ]; }; then
		die "environment must be a registered project environment slug"
	fi
    local cli_status=0
    BIN="$(gregale_cli "$ACTION_PATH")" || cli_status=$?
    if [ "$cli_status" -eq 2 ]; then
        die "vendored binary under $ACTION_PATH/bin does not match SHA256SUMS"
    elif [ "$cli_status" -ne 0 ]; then
        die "vendored binary not found under $ACTION_PATH/bin (action must be released as a tagged version)"
    fi
    if [ ! -f "$VERSION_FILE" ]; then
        die "version file not found at $VERSION_FILE (action must be released as a tagged version)"
    fi
    # Echo the bundled CLI version so the action log shows what's
    # actually running. Note: this is NOT the action version — it's
    # the gregale CLI version. Useful for post-mortem traceability.
    local cli_version
    cli_version="$(cat "$VERSION_FILE")"
    echo "gregale CLI version: $cli_version"
}

# Superseded push runs, reruns of an old commit and CI runs that finish late
# must not roll production back after a newer branch head. The generated
# workflow deploys the event's commit and serializes per app. Explicit custom
# refs remain deliberate operator choices and do not use this guard.
verify_current_push_head() {
	local branch
	branch="${1:-$(current_run_source_branch)}"
	if [ -z "$branch" ]; then
		return 0
	fi
	if [[ ! "${INPUT_REPO}" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || [ -z "${GITHUB_TOKEN:-}" ]; then
		die "cannot verify current GitHub branch head"
	fi
	if ! command -v jq >/dev/null 2>&1; then
		die "jq is required to verify the current GitHub branch head"
	fi
	local api_base="${GITHUB_API_URL:-https://api.github.com}" response current encoded_branch
	encoded_branch="$(jq -rn --arg branch "$branch" '$branch|@uri')"
	if ! response="$(curl --fail --silent --show-error \
		-H "Accept: application/vnd.github+json" \
		-H "Authorization: Bearer ${GITHUB_TOKEN}" \
		"${api_base%/}/repos/${INPUT_REPO}/branches/${encoded_branch}")"; then
		die "could not verify the current GitHub branch head"
	fi
	current="$(printf '%s' "$response" | jq -r '.commit.sha // empty')"
	if [[ ! "$current" =~ ^[0-9a-fA-F]{40}$ ]]; then
		die "GitHub branch head response did not contain a commit SHA"
	fi
	if [ "$current" != "$INPUT_REF" ]; then
		echo "::notice::Skipping superseded push ${INPUT_REF}; current branch head is ${current}" >&2
		echo "status=skipped" >> "$GITHUB_OUTPUT"
		return 1
	fi
	return 0
}

# Return the branch name when this run is deploying the immutable commit
# selected by GitHub for a branch event: a push, or the successful push run a
# workflow_run event reports (`gregale github setup --wait-for`). The Action
# carries this branch to apid so imaged can recheck freshness after the build,
# immediately before promotion; a CI run that finishes after a newer commit's
# is superseded rather than deployed over it. Explicit refs and tags remain
# pinned deployment choices.
current_run_source_branch() {
	if [ "${INPUT_REPO:-}" != "${GITHUB_REPOSITORY:-}" ]; then
		return 0
	fi
	if [ "${GITHUB_EVENT_NAME:-}" = "workflow_run" ]; then
		workflow_run_source_branch
		return 0
	fi
	if [ "${GITHUB_EVENT_NAME:-}" != "push" ] || [[ "${GITHUB_REF:-}" != refs/heads/* ]] ||
		[ "${INPUT_REF_EXPLICIT:-false}" = "true" ] ||
		[ "${INPUT_REF:-}" != "${GITHUB_SHA:-}" ]; then
		return 0
	fi
	printf '%s' "${GITHUB_REF#refs/heads/}"
}

# Print the head branch of the workflow_run event when it reports a
# successful run for a push of INPUT_REF to this repository, else nothing.
workflow_run_source_branch() {
	if [ -z "${GITHUB_EVENT_PATH:-}" ] || [ ! -f "$GITHUB_EVENT_PATH" ] || ! command -v jq >/dev/null 2>&1; then
		return 0
	fi
	jq -r --arg sha "${INPUT_REF:-}" --arg repo "${GITHUB_REPOSITORY:-}" '
		.workflow_run // {}
		| select(.event == "push" and .conclusion == "success"
			and .head_sha == $sha and .head_repository.full_name == $repo)
		| .head_branch // empty' "$GITHUB_EVENT_PATH" 2>/dev/null || true
}

# Send the selected upstream attempt for server-side GitHub verification.
workflow_run_ci_identity() {
	jq -ce --arg sha "${INPUT_REF:-}" --arg repo "${GITHUB_REPOSITORY:-}" '
		.workflow_run
		| select(.event == "push" and .conclusion == "success"
			and .head_sha == $sha and .head_repository.full_name == $repo)
		| select((.id | type) == "number" and (.run_attempt | type) == "number")
		| {run_id:(.id | tostring), attempt:(.run_attempt | tostring), commit_sha:.head_sha}
	' "${GITHUB_EVENT_PATH:-}"
}

# The commit a Check Run reports on: the tested commit a workflow_run deploy
# names, otherwise the workflow's own commit.
check_run_commit() {
	if [ "${GITHUB_EVENT_NAME:-}" = "workflow_run" ] && [[ "${INPUT_REF:-}" =~ ^[0-9a-fA-F]{40}$ ]]; then
		printf '%s' "$INPUT_REF"
		return 0
	fi
	printf '%s' "${GITHUB_SHA:-}"
}

# Release-tag deployments are deliberately narrower than arbitrary ref
# deployments. The generated workflow listens to v* tags, but only a new,
# unforced SemVer tag creation is a release; moved, deleted, and malformed
# refs are successful skips. The deployment itself still uses GITHUB_SHA so
# the source submitted to Gregale is the immutable event commit, not a tag
# name that could move between validation and source fetch.
verify_release_tag_push() {
	if [ "${GITHUB_EVENT_NAME:-}" != "push" ] || [[ "${GITHUB_REF:-}" != refs/tags/* ]] ||
		[ "${INPUT_REF:-}" != "${GITHUB_SHA:-}" ] || [ "${INPUT_REPO:-}" != "${GITHUB_REPOSITORY:-}" ]; then
		return 0
	fi

	local tag="${GITHUB_REF#refs/tags/}"
	local semver_release_re='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*))*))?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$'
	local skip_reason=""
	if [[ ! "$tag" =~ $semver_release_re ]]; then
		skip_reason="Skipping non-SemVer release tag ${tag}"
	fi
	if [ -z "${GITHUB_EVENT_PATH:-}" ] || [ ! -f "$GITHUB_EVENT_PATH" ] || ! command -v jq >/dev/null 2>&1; then
		die "cannot verify release tag event"
	fi

	local before after created forced deleted
	if ! before="$(jq -er '.before | strings' "$GITHUB_EVENT_PATH")" ||
		! after="$(jq -er '.after | strings' "$GITHUB_EVENT_PATH")" ||
		! created="$(jq -r '.created == true' "$GITHUB_EVENT_PATH")" ||
		! forced="$(jq -r '.forced == true' "$GITHUB_EVENT_PATH")" ||
		! deleted="$(jq -r '.deleted == true' "$GITHUB_EVENT_PATH")"; then
		die "cannot read release tag event fields"
	fi
	if [ "$deleted" = "true" ]; then
		skip_reason="Skipping deleted release tag ${tag}"
	elif [ "$created" != "true" ] || [ "$forced" = "true" ] ||
		[ "$before" != "0000000000000000000000000000000000000000" ]; then
		skip_reason="Skipping moved or existing release tag ${tag}"
	fi
	if [ -n "$skip_reason" ]; then
		echo "::notice::${skip_reason}" >&2
		echo "status=skipped" >> "$GITHUB_OUTPUT"
		return 1
	fi
	if [[ ! "${GITHUB_SHA:-}" =~ ^[0-9a-fA-F]{40}$ ]]; then
		die "release tag event did not match its immutable commit SHA"
	fi
	# A lightweight tag's push payload names the commit itself. An annotated
	# tag's payload names the tag object, while GITHUB_SHA is the commit it
	# points at; accept it only when GitHub reports that exact tag object
	# pointing directly at GITHUB_SHA.
	if [ "$after" != "$GITHUB_SHA" ] && ! annotated_tag_points_at "$after" "$tag" "$GITHUB_SHA"; then
		die "release tag event did not match its immutable commit SHA"
	fi
	return 0
}

# annotated_tag_points_at OBJECT TAG COMMIT succeeds when OBJECT is the
# annotated tag TAG in this repository and points directly at COMMIT.
annotated_tag_points_at() {
	local object="$1" tag="$2" commit="$3"
	if [[ ! "$object" =~ ^[0-9a-fA-F]{40}$ ]] ||
		[[ ! "${GITHUB_REPOSITORY:-}" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]]; then
		return 1
	fi
	local api_base="${GITHUB_API_URL:-https://api.github.com}" response
	local -a auth=()
	if [ -n "${GITHUB_TOKEN:-}" ]; then
		auth=(-H "Authorization: Bearer ${GITHUB_TOKEN}")
	fi
	if ! response="$(curl --fail --silent --show-error \
		-H "Accept: application/vnd.github+json" "${auth[@]}" \
		"${api_base%/}/repos/${GITHUB_REPOSITORY}/git/tags/${object}")"; then
		return 1
	fi
	printf '%s' "$response" | jq -e --arg tag "$tag" --arg commit "$commit" --arg object "$object" '
		.sha == $object and .tag == $tag and
		.object.type == "commit" and .object.sha == $commit' >/dev/null
}

exchange_oidc() {
	local refresh="${1:-}"
	if [ "$refresh" != "refresh" ] && [ -n "${FAAS_TOKEN:-}" ]; then
		return
	fi
	if [ "$refresh" = "refresh" ]; then
		unset FAAS_TOKEN
	fi
	local audience="${INPUT_OIDC_AUDIENCE:-gregale}"
	if [[ ! "$audience" =~ ^[A-Za-z0-9._:/-]+$ ]]; then
		die "oidc-audience contains unsupported characters"
	fi
	local github_response github_jwt exchange_response bearer api_base
	if ! github_response="$(curl --fail --silent --show-error --get \
		-H "Authorization: Bearer ${ACTIONS_ID_TOKEN_REQUEST_TOKEN}" \
		--data-urlencode "audience=${audience}" \
		"${ACTIONS_ID_TOKEN_REQUEST_URL}")"; then
		die "could not obtain a GitHub Actions OIDC token"
	fi
	github_jwt="$(printf '%s' "$github_response" | grep -oE '"value"[[:space:]]*:[[:space:]]*"[A-Za-z0-9._-]+"' | head -1 | cut -d'"' -f4)"
	if [ -z "$github_jwt" ]; then
		die "GitHub OIDC response did not contain a token"
	fi
	api_base="${FAAS_API:-https://api.gregale.dev}"
	api_base="${api_base%/}"
	local exchange_body ci_run
	exchange_body="{\"provider\":\"github\",\"token\":\"${github_jwt}\",\"aud\":\"${audience}\",\"app\":\"${INPUT_APP}\"}"
	if [ "${GREGALE_TRACK_CI_GATE:-}" = "true" ] && [ "${GITHUB_EVENT_NAME:-}" = "workflow_run" ]; then
		ci_run="$(workflow_run_ci_identity)" || die "could not read the successful upstream CI attempt"
		exchange_body="$(jq -ce --argjson ci "$ci_run" '. + {github_ci:$ci}' <<< "$exchange_body")" ||
			die "could not prepare CI evidence"
	fi
	if ! exchange_response="$(curl --fail --silent --show-error \
		-H "Content-Type: application/json" \
		--data "$exchange_body" \
		"${api_base}/v1/auth/oidc/exchange")"; then
		die "Gregale rejected the GitHub OIDC identity; verify the account trust policy"
	fi
	bearer="$(printf '%s' "$exchange_response" | grep -oE '"bearer"[[:space:]]*:[[:space:]]*"fp_oidc_[a-fA-F0-9]+"' | head -1 | cut -d'"' -f4)"
	if [ -z "$bearer" ]; then
		die "Gregale OIDC exchange did not return a bearer"
	fi
	export FAAS_TOKEN="$bearer"
	USING_OIDC=true
}

cmd_deploy() {
    cmd_validate
    local cli_version
    cli_version="$(cat "$VERSION_FILE")"
	local rollout="${INPUT_ROLLOUT:-standard}"

    # 1. Surface the cli-version output so downstream steps can lint
    #    for drift. echo "key=value" >> "$GITHUB_OUTPUT" is the
    #    canonical mechanism.
    {
        echo "cli-version=$cli_version"
        echo "app-slug=${INPUT_APP}"
		echo "rollout=$rollout"
    } >> "$GITHUB_OUTPUT"
	if ! verify_current_push_head; then
		return 0
	fi
	if ! verify_release_tag_push; then
		return 0
	fi
	exchange_oidc

    # 2. Invoke the vendored CLI. The wire shape is the same as
    #    `gregale deploy --repo --ref` — POST /v1/apps/{slug}/deployments/source-ref.
	#    --json --no-wait stdout is the canonical queued receipt. The Action
	#    owns optional waiting below so it can renew short-lived OIDC identity
	#    between bounded polling windows.
	#    Safe mode submits the balanced canary policy while retaining this
	#    queued shape; the wait below adds --rollout so the Action does not
	#    report success at readiness before the canary reaches 100% traffic.
    #    stderr in failure mode is the RFC 7807 Problem JSON line
    #    (cmd/gregale/json_flag.go:116-122 writeJSONProblem).
    #
    #    Issue #977 / ADR-116: append --reason / --tag /
    #    --deployed-by / --pr-number only when the input is non-
    #    empty, so unset inputs (the common case for push events
    #    or first-time adopters) keep the pre-#977 wire shape byte-
    #    identical. --deployed-by defaults to ${{ github.actor }} on
    #    the action.yml side; --pr-number defaults to
    #    ${{ github.event.pull_request.number }} for PR events.
    #    The CLI's --tag validator rejects any out-of-set value
    #    with a clean exit 1 BEFORE the wire is touched.
    local annotation_args=()
    if [ -n "${INPUT_REASON:-}" ]; then
        annotation_args+=(--reason "$INPUT_REASON")
    fi
    if [ -n "${INPUT_TAG:-}" ]; then
        annotation_args+=(--tag "$INPUT_TAG")
    fi
    if [ -n "${INPUT_DEPLOYED_BY:-}" ]; then
        annotation_args+=(--deployed-by "$INPUT_DEPLOYED_BY")
    fi
    if [ -n "${INPUT_PR_NUMBER:-}" ]; then
        annotation_args+=(--pr-number "$INPUT_PR_NUMBER")
    fi
	local environment_args=()
	if [ -n "${INPUT_ENVIRONMENT:-}" ]; then
		environment_args+=(--environment "$INPUT_ENVIRONMENT")
	fi
	local source_branch_args=()
	local source_branch
	source_branch="$(current_run_source_branch)"
	if [ -n "$source_branch" ]; then
		source_branch_args=(--source-branch "$source_branch")
	fi
	local rollout_args=()
	if [ "$rollout" = "safe" ]; then
		rollout_args+=(--canary-preset balanced)
	fi
    local dep_json
    if ! dep_json="$(
        "$BIN" deploy --json --no-wait \
            --name "$INPUT_APP" \
			--repo "$INPUT_REPO" \
			--ref "$INPUT_REF" \
			"${source_branch_args[@]}" \
			"${environment_args[@]}" \
			"${rollout_args[@]}" \
            "${annotation_args[@]}" \
            2>&1
    )"; then
        # The CLI exited non-zero. Persist the captured output for
        # the annotate step. The bearer token is NEVER in this
        # output — pkg/api/client.go sets the Authorization header,
        # and the server doesn't echo it back.
        echo "$dep_json" > "${RUNNER_TEMP:-/tmp}/gregale-deploy-action.stderr"
        die "deploy failed (see annotations for details)"
    fi

    # 3. Extract the deployment id from the JSON response. We use a
    #    tiny grep-and-cut rather than jq to keep the dependency
    #    surface zero.
    local dep_id
    dep_id="$(deployment_id_from_json "$dep_json")"
    if [ -z "$dep_id" ]; then
        die "could not extract deployment id from CLI output: $dep_json"
    fi
    echo "deployment-id=$dep_id" >> "$GITHUB_OUTPUT"
    # Compose the deployment-record URL. We strip the trailing slash
    # from FAAS_API (or fall back to the api-base input default) so
    # the concatenation is robust to either form. The output is
    # informational — customers use it to link back to the
    # deployment row in the control-plane dashboard.
    local api_base="${FAAS_API:-https://api.gregale.dev}"
    api_base="${api_base%/}"
    echo "url=${api_base}/v1/apps/${INPUT_APP}/deployments/${dep_id}" >> "$GITHUB_OUTPUT"
	local deployment_url="${api_base}/v1/apps/${INPUT_APP}/deployments/${dep_id}"
	local rollout_title="${rollout}"
	local check_status="queued"
	if [ "${INPUT_WAIT:-true}" = "true" ]; then
		check_status="in_progress"
	fi
	GITHUB_CHECK_RUN_ID=""
	if [ "$check_status" = "queued" ]; then
		# A non-blocking action cannot update the Check Run after the workflow
		# exits. Mark the request neutral and link to the live Gregale record
		# instead of leaving an indefinitely pending check.
		check_run_request "completed" "neutral" "$dep_id" "$deployment_url" "Gregale ${rollout_title} deployment queued" "${rollout_title} rollout queued"
	else
		check_run_request "in_progress" "" "$dep_id" "$deployment_url" "Gregale ${rollout_title} deployment in progress" "${rollout_title} rollout in progress"
	fi
	write_step_summary "$check_status" "$dep_id" "$deployment_url" "$rollout"

    # 4. Optionally wait. The vendored CLI tails the SSE build log
    #    when --wait is set; we use a separate mode here so the
    #    failure path stays distinct (cancelled / timeout vs failed).
    if [ "${INPUT_WAIT:-true}" = "true" ]; then
        local timeout="${INPUT_WAIT_TIMEOUT:-1200}"
		local rollout_wait_args=()
		if [ "$rollout" = "safe" ]; then
			rollout_wait_args+=(--rollout)
		fi
        local wait_output="" started now remaining attempt_timeout wait_succeeded=false
		started="$(date +%s)"
		while true; do
			now="$(date +%s)"
			remaining=$((timeout - now + started))
			if [ "$remaining" -le 0 ]; then
				wait_output="Deployment wait timed out after ${timeout}s"
				break
			fi
			attempt_timeout="$remaining"
			# GitHub assertions and the derived bearer are intentionally short
			# lived. Poll in bounded slices and renew between slices so a slow
			# build can still use the customer-facing 10-minute default.
			if [ "${USING_OIDC:-false}" = "true" ] && [ "$attempt_timeout" -gt 240 ]; then
				attempt_timeout=240
			fi
			if wait_output="$("$BIN" --json deployment wait "$dep_id" "${rollout_wait_args[@]}" --timeout "$attempt_timeout" 2>&1)"; then
				wait_succeeded=true
				break
			fi
			if ! printf '%s' "$wait_output" | grep -qi 'timed out'; then
				break
			fi
			if [ "${USING_OIDC:-false}" != "true" ]; then
				break
			fi
			exchange_oidc refresh
		done
		if [ "$wait_succeeded" != "true" ]; then
            local status="failed"
			if printf '%s' "$wait_output" | grep -qE '"status"[[:space:]]*:[[:space:]]*"cancelled"'; then
				status="cancelled"
			elif printf '%s' "$wait_output" | grep -qE '"status"[[:space:]]*:[[:space:]]*"superseded"'; then
				status="superseded"
			elif printf '%s' "$wait_output" | grep -qi 'timed out'; then
				status="timeout"
			fi
            echo "status=$status" >> "$GITHUB_OUTPUT"
			local conclusion="failure"
			case "$status" in
				cancelled) conclusion="cancelled" ;;
				timeout) conclusion="timed_out" ;;
				superseded) conclusion="stale" ;;
			esac
			check_run_update "completed" "$conclusion" "$dep_id" "$deployment_url" "Gregale ${rollout_title} rollout ${status}"
			write_step_summary "$status" "$dep_id" "$deployment_url" "$rollout"
			echo "$wait_output" > "${RUNNER_TEMP:-/tmp}/gregale-deploy-action.stderr"
			die "deployment $dep_id finished with status $status"
        fi
		echo "status=live" >> "$GITHUB_OUTPUT"
		check_run_update "completed" "success" "$dep_id" "$deployment_url" "Gregale ${rollout_title} rollout live"
		write_step_summary "live" "$dep_id" "$deployment_url" "$rollout"
	else
		echo "status=queued" >> "$GITHUB_OUTPUT"
    fi
}

if [[ "${BASH_SOURCE[0]}" != "$0" ]]; then
	return 0
fi

case "${1:-}" in
    validate)
        cmd_validate
        ;;
    deploy)
        cmd_deploy
        ;;
    *)
        echo "usage: $0 {validate|deploy}" >&2
        exit 64
        ;;
esac
