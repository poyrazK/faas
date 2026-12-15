#!/usr/bin/env bash
set -euo pipefail

stage_path="$(cd "$(dirname "$0")/.." && pwd)"
ACTION_PATH="$(cd "$stage_path/../deploy" && pwd)"
export ACTION_PATH
# shellcheck source-path=SCRIPTDIR
# shellcheck source=../../deploy/src/run.sh
source "$ACTION_PATH/src/run.sh"

read_api() {
	curl --fail-with-body --silent --show-error --max-time 300 \
		-H "Authorization: Bearer ${FAAS_TOKEN}" "$@"
}

stage_production() {
	unset FAAS_TOKEN
	local branch commit review predecessor request candidate id record_url release_url exchanged_at app_id report
	[[ "${INPUT_WAIT_TIMEOUT:-1200}" =~ ^[1-9][0-9]{0,3}$ ]] || die "wait-timeout must be a positive integer"
	local publish_workflow="${INPUT_STAGE_VERIFICATION_WORKFLOW:-false}"
	[[ "$publish_workflow" == true || "$publish_workflow" == false ]] ||
		die "publish-verification-status must be true or false"
	commit="${INPUT_REF:-}"
	[[ "${INPUT_APP:-}" =~ ^[a-z0-9][a-z0-9-]*$ && "$commit" =~ ^[a-f0-9]{40}$ ]] ||
		die "verified staging requires an app and a full production commit"
	[ "${INPUT_REPO:-}" = "${GITHUB_REPOSITORY:-}" ] && [ -z "${INPUT_ENVIRONMENT:-}" ] &&
		[ "${INPUT_WAIT:-true}" = "true" ] && [ -n "${INPUT_STAGE_VERIFICATION_PATH:-}" ] ||
		die "verified staging requires this repository, the default production scope, and a response path"
	if [ "${GITHUB_EVENT_NAME:-}" = workflow_run ]; then
		branch="$(workflow_run_source_branch)"
	elif { [ "${GITHUB_EVENT_NAME:-}" = push ] || [ "${GITHUB_EVENT_NAME:-}" = workflow_dispatch ]; } &&
		[[ "${GITHUB_REF:-}" == refs/heads/* ]] && [ "$commit" = "${GITHUB_SHA:-}" ]; then
		branch="${GITHUB_REF#refs/heads/}"
	else
		branch=""
	fi
	[ -n "$branch" ] || die "verified staging requires a production-branch event"
	verify_current_push_head "$branch" || return 0
	exchange_oidc
	exchanged_at="$(date +%s)"

	local api_base="${FAAS_API:-https://api.gregale.dev}"
	api_base="${api_base%/}"
	request="$(jq -cn --arg repo "$INPUT_REPO" --arg ref "$commit" '{repo:$repo,ref:$ref,check_configuration:true}')"
	review="$(read_api -H 'Content-Type: application/json' --data "$request" \
		"$api_base/v1/apps/$INPUT_APP/source-review")" || die "could not review the exact production source"
	app_id="$(jq -er --arg commit "$commit" 'select(.commit_sha == $commit) | .app_id | select(type == "string" and length > 0)' <<< "$review")" ||
		die "Gregale did not return the selected app and commit"
	report="$(jq -c '.configuration_preflight' <<< "$review")"
	report_configuration "$report" "$app_id" "$commit"
	predecessor="$(jq -er --arg commit "$commit" '
		select(.commit_sha == $commit and .release_review.scope == "default") |
		.release_review.serving_deployment_ids | select(length == 1) |
		.[0] | select(test("^[a-f0-9]{32}$|^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$"))
	' <<< "$review")" || die "verified staging requires one serving production release"
	request="$(jq -c --arg repo "$INPUT_REPO" --arg ref "$commit" --arg branch "$branch" \
		--arg path "$INPUT_STAGE_VERIFICATION_PATH" --arg spec "${INPUT_STAGE_BROWSER_CHECK_SPEC:-}" \
		--arg github_check "${INPUT_STAGE_GITHUB_CHECK:-}" --arg deployment_check "${INPUT_STAGE_DEPLOYMENT_CHECK:-}" \
		--argjson publish_workflow "$publish_workflow" '
		{repo:$repo, ref:$ref, source_branch:$branch, no_triggers:true, traffic_percent:0,
		 stage_verification_path:$path, expected_source:del(.configuration_preflight)} +
		(if $spec == "" then {} else {stage_browser_check_spec:$spec} end) +
		(if $github_check == "" then {} else {stage_github_check:$github_check} end) +
		(if $deployment_check == "" then {} else {stage_deployment_check:$deployment_check} end) +
		(if $publish_workflow then {stage_verification_workflow:true} else {} end)
	' <<< "$review")"
	if [ "$(( $(date +%s) - exchanged_at ))" -ge 180 ]; then
		exchange_oidc refresh
		exchanged_at="$(date +%s)"
	fi
	if ! candidate="$(read_api -H 'Content-Type: application/json' \
		-H "Idempotency-Key: github-stage-${GITHUB_RUN_ID:-0}-${GITHUB_RUN_ATTEMPT:-1}" --data "$request" \
		"$api_base/v1/apps/$INPUT_APP/deployments/source-ref")"; then
		report="$(jq -c '.configuration_preflight // empty' <<< "$candidate" 2>/dev/null || true)"
		if [ -n "$report" ]; then
			report_configuration "$report" "$app_id" "$commit"
		fi
		die "the exact commit could not be staged"
	fi
	id="$(jq -er --arg sha "$commit" --arg app_id "$app_id" '
		select(.app_id == $app_id and .commit_sha == $sha and .traffic_percent == 0 and .scope == "default") |
		.id | select(test("^[a-f0-9]{32}$|^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$"))
	' <<< "$candidate")" || die "Gregale did not confirm a zero-traffic candidate for the exact commit"
	record_url="$api_base/v1/deployments/$id"
	release_url="$api_base/dashboard/releases/$id"
	{
		echo "commit-sha=$commit"
		echo "deployment-id=$id"
		echo "release-url=$release_url"
		echo "predecessor-deployment-id=$predecessor"
	} >> "$GITHUB_OUTPUT"
	check_run_request in_progress "" "$id" "$release_url" "Gregale is verifying the production candidate"
	wait_staged_response "$record_url" "$id" "$commit" "$predecessor" "$release_url" "$exchanged_at" "$app_id"
}

report_configuration() {
	local report="$1" app_id="$2" commit="$3" status text url
	status="$(jq -r --arg app "$INPUT_APP" --arg id "$app_id" --arg commit "$commit" '
		select(.app == $app and .app_id == $id and .scope == "default" and .commit_sha == $commit and
			(.checks | type == "array")) |
		(if .status == "ready" and any(.checks[]; .status != "present") then "unknown" else .status end) |
		select(. == "ready" or . == "blocked" or . == "unknown")
	' <<< "$report")"
	if [ -z "$status" ]; then
		status=unknown
		text="Gregale did not return configuration evidence for the selected commit."
	else
		text="$(jq -r '
			[.checks[] | select(.status != "present")] as $issues |
			(["Observed \(.checks | length) declared configuration checks."] +
				[$issues[:20][] | "- \(.key // .kind) \(.status). \(.next_action // "")"] +
				(if ($issues | length) > 20 then ["Additional checks are available in the CLI or MCP."] else [] end)) | join("\n")
		' <<< "$report")"
	fi
	echo "configuration-status=$status" >> "$GITHUB_OUTPUT"
	if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
		printf '### Gregale production configuration %s\n\n%s at %s\n\n%s\n\n' \
			"$status" "$INPUT_APP" "$commit" "$text" >> "$GITHUB_STEP_SUMMARY"
	fi
	if [ "$status" = ready ]; then return; fi
	url="${GITHUB_SERVER_URL:-https://github.com}/${GITHUB_REPOSITORY}/actions/runs/${GITHUB_RUN_ID:-}"
	check_run_request completed failure "" "$url" "Gregale production configuration $status" "$status" \
		"$INPUT_APP at $commit. $text"
	echo "status=configuration_$status" >> "$GITHUB_OUTPUT"
	die "Production configuration is $status for $INPUT_APP at $commit"
}

wait_staged_response() {
	local record_url="$1" id="$2" commit="$3" predecessor="$4" release_url="$5" app_id="$7"
	local timeout="${INPUT_WAIT_TIMEOUT:-1200}" started now renewed="$6" candidate status http_status="" outcome=timeout traffic="" rollout=""
	started="$(date +%s)"
	while true; do
		now="$(date +%s)"
		[ "$((now - started))" -lt "$timeout" ] || break
		if [ "$((now - renewed))" -ge 180 ]; then
			exchange_oidc refresh
			renewed="$now"
		fi
		if candidate="$(read_api --max-time 10 "$record_url")"; then
			status="$(jq -r --arg id "$id" --arg commit "$commit" --arg app_id "$app_id" \
				'select(.id == $id and .app_id == $app_id and .commit_sha == $commit and .scope == "default") | .status' <<< "$candidate")"
			case "$status" in
				live|failed|cancelled|superseded)
					http_status="$(staged_http_status "$candidate" "$id" "$predecessor")"
					outcome="${status}"
					if [ "$status" = live ]; then
						outcome=unverified
						traffic="$(jq -r '.traffic_percent | select(type == "number" and . >= 0 and . <= 100 and floor == .)' <<< "$candidate")"
						rollout="$(jq -r '.rollout_state | select(. == "aborted")' <<< "$candidate")"
						if [[ "$http_status" == 2?? ]] && [ -n "$traffic" ] && jq -e '.hosting_receipt.smoke.status == "verified"' <<< "$candidate" >/dev/null; then
							outcome=verified
						fi
					fi
					break
					;;
				"") outcome=identity_mismatch; break ;;
			esac
		fi
		sleep "${GREGALE_STAGE_POLL_SECONDS:-3}"
	done
	finish_staged_response "$outcome" "$http_status" "$id" "$commit" "$predecessor" "$release_url" "$record_url/logs" "$traffic" "$rollout"
}

staged_http_status() {
	jq -r --arg id "$2" --arg before "$3" --arg path "$INPUT_STAGE_VERIFICATION_PATH" '
		select(.stage_state.staged_response_path == $path and .stage_state.staged_predecessor_deployment_id == $before and
			.hosting_receipt.app_id == .app_id and .hosting_receipt.deployment_id == $id) |
		.hosting_receipt.smoke | select(.deployment_id == $id and .path == $path and
			.verification == "http_health" and .authentication == "platform_challenge") |
		.status_code | select(type == "number" and . >= 200 and . <= 599)
	' <<< "$1"
}

finish_staged_response() {
	local status="$1" http_status="$2" id="$3" commit="$4" predecessor="$5" release_url="$6" logs_url="$7" traffic="$8" rollout="$9"
	local title="Gregale staged release $status" conclusion=failure
	[ -z "$http_status" ] || title="$title (HTTP $http_status)"
	local next="Open the release for staging evidence and logs."
	if [ "$status" = verified ]; then
		conclusion=success
		next="Open the release to review promotion."
		if [ -n "${INPUT_STAGE_GITHUB_CHECK:-}" ]; then
			next="The required GitHub Actions job must pass before promotion. Open the release for its latest result."
		fi
		if [ -n "${INPUT_STAGE_DEPLOYMENT_CHECK:-}" ]; then
			next="The required GitHub Actions job must pass on this exact deployment. Open the release for its latest attempt."
		fi
		if [ -n "${INPUT_STAGE_BROWSER_CHECK_SPEC:-}" ]; then
			next="The required production browser check must pass before promotion. $next"
		fi
		if [ "$rollout" = aborted ]; then
			next="The candidate passed its staged HTTP check. Its production rollout was aborted. Open the release for rollout details."
		elif [ "$traffic" -gt 0 ]; then
			next="The candidate was verified at 0% and is now receiving $traffic% of production traffic. Open the release for the current rollout."
		fi
	fi
	{
		echo "status=$status"
		echo "http-status=$http_status"
	} >> "$GITHUB_OUTPUT"
	check_run_update completed "$conclusion" "$id" "$release_url" "$title" \
		"$title. Commit $commit. Deployment $id. Previous serving deployment $predecessor. $next"
	if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
		{
			printf '### %s\n\n' "$title"
			# shellcheck disable=SC2016 # Markdown inline code.
			printf -- '- Production commit `%s`\n- Candidate [`%s`](%s) ([logs](%s))\n- Previous production release `%s`\n' "$commit" "$id" "$release_url" "$logs_url" "$predecessor"
			if [ "$status" = verified ] && { [ "$rollout" = aborted ] || [ "$traffic" -gt 0 ]; }; then
				printf '\n%s\n' "$next"
			elif [ "$status" = verified ]; then
				local verified_summary="Verified at 0% traffic."
				if [ -n "${INPUT_STAGE_GITHUB_CHECK:-}" ]; then
					verified_summary="HTTP verified at 0% traffic. Review the required GitHub Actions job on the release page."
				fi
				if [ -n "${INPUT_STAGE_DEPLOYMENT_CHECK:-}" ]; then
					verified_summary="HTTP verified at 0% traffic. Review the deployment-specific Actions job on the release page."
				fi
				if [ -n "${INPUT_STAGE_BROWSER_CHECK_SPEC:-}" ]; then
					verified_summary="$verified_summary The production browser check must pass before promotion."
				fi
				# shellcheck disable=SC2016 # Markdown inline code.
				printf '\n%s Review and run `gregale release traffic promote --deployment %s --if-serving %s`.\n' "$verified_summary" "$id" "$predecessor"
			fi
		} >> "$GITHUB_STEP_SUMMARY"
	fi
	[ "$status" = verified ] || die "$title"
}

stage_production
