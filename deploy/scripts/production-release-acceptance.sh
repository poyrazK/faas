#!/usr/bin/env bash
set -euo pipefail

: "${RELEASE_SHA:?set RELEASE_SHA to the desired 40-character release SHA}"
: "${RUN_ID:?set RUN_ID to a unique workflow run id}"
: "${ACTIVE_NODE_COUNT:?set ACTIVE_NODE_COUNT from the fleet release report}"

[[ "$RELEASE_SHA" =~ ^[0-9a-f]{40}$ ]] || { echo "invalid RELEASE_SHA" >&2; exit 2; }
[[ "$RUN_ID" =~ ^[0-9]+$ ]] || { echo "invalid RUN_ID" >&2; exit 2; }
RUN_ATTEMPT="${RUN_ATTEMPT:-1}"
[[ "$RUN_ATTEMPT" =~ ^[1-9][0-9]*$ ]] || { echo "invalid RUN_ATTEMPT" >&2; exit 2; }
[[ "$ACTIVE_NODE_COUNT" =~ ^[1-9][0-9]*$ ]] || { echo "invalid ACTIVE_NODE_COUNT" >&2; exit 2; }
SHARED_RETRY_BUDGET_REQUIRED="${SHARED_RETRY_BUDGET_REQUIRED:-false}"
case "$SHARED_RETRY_BUDGET_REQUIRED" in
	true|false) ;;
	*) echo "SHARED_RETRY_BUDGET_REQUIRED must be true or false" >&2; exit 2 ;;
esac
if [[ "$SHARED_RETRY_BUDGET_REQUIRED" == true ]]; then
	: "${PROMETHEUS_URL:?set PROMETHEUS_URL when shared retry-budget mode is required}"
	EXPECTED_GATEWAY_COUNT="${EXPECTED_GATEWAY_COUNT:-$ACTIVE_NODE_COUNT}"
	[[ "$EXPECTED_GATEWAY_COUNT" =~ ^[1-9][0-9]*$ ]] || {
		echo "EXPECTED_GATEWAY_COUNT must be a positive integer" >&2
		exit 2
	}
	# cd-platform pipes this script to the control plane over `bash -s`,
	# where a path relative to the checkout does not exist. Resolve the gate
	# next to this file, or take it from the caller, and check it before any
	# deployment rather than after twenty minutes of them.
	SHARED_RETRY_BUDGET_SCRIPT="${SHARED_RETRY_BUDGET_SCRIPT:-$(dirname "${BASH_SOURCE[0]:-.}")/verify-shared-retry-budget.sh}"
	[[ -x "$SHARED_RETRY_BUDGET_SCRIPT" ]] || {
		echo "shared retry-budget gate is missing: ${SHARED_RETRY_BUDGET_SCRIPT}; set SHARED_RETRY_BUDGET_SCRIPT" >&2
		exit 2
	}
fi

GREGALE_BIN="${GREGALE_BIN:-/opt/faas/current/bin/gregale}"
GREGALECTL_BIN="${GREGALECTL_BIN:-/usr/local/bin/gregalectl}"
FAAS_API="${FAAS_API:-https://api.gregale.dev}"
FAAS_APPS_DOMAIN="${FAAS_APPS_DOMAIN:-gregale.dev}"
DEPLOY_TIMEOUT_SECONDS="${DEPLOY_TIMEOUT_SECONDS:-1200}"
INFRA_RETRY_DELAY_SECONDS="${INFRA_RETRY_DELAY_SECONDS:-30}"
POLICY_RETRY_DELAY_SECONDS="${POLICY_RETRY_DELAY_SECONDS:-20}"
CONTINUITY_PROBE_INTERVAL_SECONDS="${CONTINUITY_PROBE_INTERVAL_SECONDS:-2}"
# ACCEPTANCE_NODE selects the per-node canary below instead of the fleet gate.
ACCEPTANCE_NODE="${ACCEPTANCE_NODE:-}"
NODE_CANARY_MAX_DEPLOYMENTS="${NODE_CANARY_MAX_DEPLOYMENTS:-14}"
if [[ -n "$ACCEPTANCE_NODE" ]]; then
	[[ "$ACCEPTANCE_NODE" =~ ^[A-Za-z0-9][A-Za-z0-9.-]*$ ]] || { echo "invalid ACCEPTANCE_NODE" >&2; exit 2; }
	[[ "$NODE_CANARY_MAX_DEPLOYMENTS" =~ ^[1-9][0-9]*$ ]] || { echo "invalid NODE_CANARY_MAX_DEPLOYMENTS" >&2; exit 2; }
fi

[[ -x "$GREGALE_BIN" ]] || { echo "candidate gregale binary is missing: $GREGALE_BIN" >&2; exit 1; }
[[ -x "$GREGALECTL_BIN" ]] || { echo "candidate gregalectl binary is missing: $GREGALECTL_BIN" >&2; exit 1; }
command -v jq >/dev/null
command -v curl >/dev/null

# phase stamps each step on stderr, so a slow release shows which step held
# it: rc.304's acceptance printed nothing for twenty minutes, all of them one
# canary redeploy.
acceptance_started=$SECONDS
phase() {
	printf '%s +%ds %s\n' "$(date -u +%H:%M:%SZ)" "$((SECONDS - acceptance_started))" "$*" >&2
}

workdir="$(mktemp -d)"
chmod 0700 "$workdir"
credential_file="$workdir/credential.json"
slugs=()
key_id=""

cleanup() {
	set +e
	if [[ -s "$credential_file" ]]; then
		export FAAS_TOKEN
		FAAS_TOKEN="$(jq -r '.token // empty' "$credential_file")"
		for slug in "${slugs[@]:-}"; do
			[[ -n "$slug" ]] && "$GREGALE_BIN" apps -q "$slug" >/dev/null 2>&1
		done
	fi
	if [[ -n "$key_id" ]]; then
		"$GREGALECTL_BIN" release-acceptance revoke-token \
			--key-id "$key_id" --yes --reason=production_release_acceptance >/dev/null 2>&1
	fi
	rm -rf "$workdir"
}
trap cleanup EXIT INT TERM

"$GREGALECTL_BIN" release-acceptance mint-token \
	--yes --reason=production_release_acceptance --ttl=2h >"$credential_file"
chmod 0600 "$credential_file"
key_id="$(jq -er '.key_id' "$credential_file")"
export FAAS_TOKEN
FAAS_TOKEN="$(jq -er '.token' "$credential_file")"
export FAAS_API FAAS_APPS_DOMAIN

short_sha="${RELEASE_SHA:0:8}"
run_suffix="${RUN_ID: -8}"
# A re-run keeps the run id, and the previous attempt's cleanup deleted its
# apps, whose slugs stay reserved through the delete grace period: rc.251's
# re-run failed every deploy with "slug ... is already in use".
if ((RUN_ATTEMPT > 1)); then
	run_suffix+="r${RUN_ATTEMPT}"
fi

deploy_attempt() {
	local template="$1" slug="$2" output="$3" fresh="${4:-}"
	local source=(--template "$template")
	if [[ -n "$fresh" ]]; then
		# A source no build has seen: the build cache cannot answer it, so a
		# builder VM (one per builderd) must build it. See the node canary.
		local dir="$workdir/source-$slug"
		if [[ ! -d "$dir" ]]; then
			"$GREGALE_BIN" init --template "$template" --path "$dir" --no-mcp >"$output.init" 2>&1 || return 1
			printf 'release %s canary %s\n' "$RELEASE_SHA" "$slug" >"$dir/release-canary.txt"
		fi
		source=(--path "$dir")
	fi
	FAAS_JSON=1 "$GREGALE_BIN" deploy \
		"${source[@]}" --name "$slug" --wait --timeout "$DEPLOY_TIMEOUT_SECONDS" \
		--yes --no-require-authn --reason production-release-acceptance >"$output" 2>"$output.stderr"
}

# policy_check_timed_out reports whether a failed deployment was refused only
# because apid's traffic policy check ran out of time: a 422
# traffic_policy_too_complex that carries retry_after_seconds, which apid sets
# for a time ceiling and not for a size one. With FAAS_JSON the CLI writes the
# problem as one JSON line on stderr after its own four resends.
policy_check_timed_out() {
	local output="$1"
	[[ -s "$output.stderr" ]] || return 1
	jq -R -e 'fromjson? | select(.code == "traffic_policy_too_complex" and .retry_after_seconds != null)' \
		"$output.stderr" >/dev/null 2>&1
}

# deploy_one retries a transient failure exactly once. On rc.243 the first
# function build failed with failure_class=infra ("builderd: vm exit 1") less
# than a minute after the last node activated, and the same deploy passed 276 s
# later. On rc.322 both round-3 node-canary deploys were refused 422
# traffic_policy_too_complex ("ran out of time") on every one of the CLI's four
# resends while the control plane was busy with the node's activation; the
# refusal saves nothing, so a later resend is safe. A release defect still
# fails the gate on its first attempt; the retried failure's evidence is
# printed before it is replaced.
deploy_one() {
	local template="$1" slug="$2" output="$3" fresh="${4:-}" rc=0 delay="" why=""
	deploy_attempt "$template" "$slug" "$output" "$fresh" || rc=$?
	if (( rc != 0 )) && jq -e '.failure_class == "infra"' "$output" >/dev/null 2>&1; then
		delay="$INFRA_RETRY_DELAY_SECONDS" why="an infrastructure-class failure"
	elif (( rc != 0 )) && policy_check_timed_out "$output"; then
		delay="$POLICY_RETRY_DELAY_SECONDS" why="a traffic policy check that ran out of time"
	fi
	if [[ -n "$delay" ]]; then
		echo "acceptance deployment ${slug} hit ${why}; retrying once in ${delay}s" >&2
		report_failed_deploy "$slug" "$output" "$rc"
		sleep "$delay"
		rc=0
		deploy_attempt "$template" "$slug" "$output" "$fresh" || rc=$?
	fi
	return "$rc"
}

# report_failed_deploy prints what a failed acceptance deployment left behind
# before cleanup deletes the app and the work directory: the receipt fields
# that explain the failure, then the tail of the CLI's stderr. Without it a
# failed rollout logged only "one or more ... deployments failed".
report_failed_deploy() {
	local slug="$1" output="$2" rc="$3"
	echo "acceptance deployment ${slug} failed (exit ${rc})" >&2
	if jq -e . "$output" >/dev/null 2>&1; then
		jq -c '{id, status, rollout_state, error, error_code, code, title, detail,
			smoke: .hosting_receipt.smoke} | with_entries(select(.value != null))' "$output" >&2 || true
	elif [[ -s "$output" ]]; then
		head -c 4096 "$output" >&2
		echo >&2
	fi
	if [[ -s "$output.stderr" ]]; then
		echo "--- gregale deploy stderr (last 40 lines) ---" >&2
		tail -n 40 "$output.stderr" >&2
	fi
	# The build log lives with the app, which cleanup deletes; keep its tail.
	local deployment_id
	deployment_id="$(jq -r '.id // empty' "$output" 2>/dev/null || true)"
	if [[ -n "$deployment_id" ]]; then
		echo "--- deployment ${deployment_id} log (last 40 lines) ---" >&2
		"$GREGALE_BIN" logs "$slug" --deployment "$deployment_id" --limit 40 2>&1 | tail -n 40 >&2 || true
	fi
}

# verify_receipt checks one deployment receipt and its public routes. The
# optional second argument is the app URL for receipts that do not carry one:
# `gregale deployment wait` prints the bare deployment, which has no app_url.
verify_receipt() {
	local output="$1" app_url="${2:-}" health_path
	jq -e '
		(.id | type == "string" and length > 0) and
		.status == "live" and
		.rollout_state == "complete" and
		.hosting_receipt.smoke.status == "verified" and
		.hosting_receipt.smoke.status_code >= 200 and
		.hosting_receipt.smoke.status_code < 300
	' "$output" >/dev/null || {
		echo "deployment receipt is not live, rollout-complete, and smoke-verified: $output" >&2
		jq -c '{id, status, rollout_state, smoke: .hosting_receipt.smoke}' "$output" >&2 || true
		return 1
	}
	if [[ -z "$app_url" ]]; then
		app_url="$(jq -er '.app_url' "$output")" || {
			echo "deployment receipt has no app_url: $output" >&2
			return 1
		}
	fi
	health_path="$(jq -r '.hosting_receipt.smoke.path // "/healthz"' "$output")"
	curl --fail --silent --show-error --location \
		--retry 10 --retry-delay 2 --retry-all-errors \
		--connect-timeout 3 --max-time 10 "${app_url}${health_path}" >/dev/null
	# The normal /healthz path may be answered from gateway wake state without
	# entering the guest. Exercise an ordinary origin route as well.
	curl --fail --silent --show-error --location \
		--retry 10 --retry-delay 2 --retry-all-errors \
		--connect-timeout 3 --max-time 10 "${app_url%/}/" >/dev/null
}

assert_policy_bool() {
	local file="$1" field="$2" expected="$3"
	jq -e --arg field "$field" --argjson expected "$expected" '.[$field] == $expected' "$file" >/dev/null || {
		echo "app policy receipt has unexpected $field (wanted $expected)" >&2
		jq -c --arg field "$field" '{slug, ($field): .[$field]}' "$file" >&2
		return 1
	}
}

read_app_policy() {
	local slug="$1" output="$2"
	FAAS_JSON=1 "$GREGALE_BIN" app "$slug" --json >"$output"
}

set_app_policy() {
	local slug="$1" output="$2"
	shift 2
	FAAS_JSON=1 "$GREGALE_BIN" app "$slug" "$@" --json >"$output"
}

# capability_released reports whether a catalog capability is released to the
# acceptance account, from the `gregale capabilities` response verify_app_policy_controls
# saves. Internal capabilities are released per account (ADR-20261023115741);
# while one is hidden apid refuses its settings with 403 capability_not_released.
capability_released() {
	jq -e --arg id "$1" '(.hidden_capabilities // []) | index($id) == null' "$workdir/capabilities.json" >/dev/null
}

wait_for_http_status() {
	local url="$1" expected="$2" headers="$3" body="$4" status=""
	for _ in $(seq 1 15); do
		status="$(curl --silent --show-error --connect-timeout 3 --max-time 10 \
			--dump-header "$headers" --output "$body" --write-out '%{http_code}' "$url" 2>/dev/null || true)"
		if [[ "$status" == "$expected" ]]; then
			return 0
		fi
		sleep 2
	done
	echo "${url} returned HTTP ${status}, wanted ${expected}" >&2
	if [[ -s "$headers" ]]; then
		sed -n '1p' "$headers" >&2
	fi
	if [[ -s "$body" ]]; then
		head -c 1024 "$body" >&2
		echo >&2
	fi
	return 1
}

verify_app_policy_controls() {
	local slug="$1"
	local app_url="https://${slug}.${FAAS_APPS_DOMAIN}"
	local original="$workdir/${slug}-policy-original.json"
	local receipt="$workdir/${slug}-policy-receipt.json"
	local headers="$workdir/${slug}-policy-headers"
	local body="$workdir/${slug}-policy-body"

	read_app_policy "$slug" "$original"
	FAAS_JSON=1 "$GREGALE_BIN" capabilities >"$workdir/capabilities.json"
	# Release acceptance deploys a fresh Scale-plan app. Pin its documented
	# defaults so this contract always exercises a real transition and a later
	# default change gets reviewed alongside the CLI behavior.
	jq -e '
		.maintenance_mode == false and
		.streaming_enabled == true and
		.websocket_enabled == true and
		.route_metrics_enabled == true and
		.consumer_auth_mode == "optional"
	' "$original" >/dev/null || {
		echo "fresh acceptance app has unexpected policy defaults" >&2
		jq -c '{slug, maintenance_mode, streaming_enabled, websocket_enabled, route_metrics_enabled, consumer_auth_mode}' "$original" >&2
		return 1
	}

	# The maintenance toggle must reach the public gateway, produce its
	# documented 503 response, and return the app to its original state.
	set_app_policy "$slug" "$receipt" --maintenance
	assert_policy_bool "$receipt" maintenance_mode true
	wait_for_http_status "${app_url%/}/" 503 "$headers" "$body"
	grep -qi '^Retry-After:' "$headers"
	jq -e '.code == "app_maintenance_mode"' "$body" >/dev/null
	set_app_policy "$slug" "$receipt" --no-maintenance
	assert_policy_bool "$receipt" maintenance_mode false
	wait_for_http_status "${app_url%/}/" 200 "$headers" "$body"

	# Consumer auth is an independent gateway gate. Verify anonymous traffic is
	# rejected in required mode, then restore the original optional mode.
	# Required mode belongs to the flag-customers capability (rc.302,
	# ADR-20261210122852 amendment 2).
	# An apid of the previous release does not know flag-customers, so never
	# lists it hidden, and refuses required mode by api-consumers: that refusal
	# skips the check as well.
	if ! capability_released flag-customers; then
		echo "consumer auth check skipped: flag-customers is not released to the acceptance account" >&2
	elif ! set_app_policy "$slug" "$receipt" --consumer-auth-mode required 2>"$workdir/consumer-auth.err"; then
		if ! grep -q capability_not_released "$receipt" "$workdir/consumer-auth.err"; then
			cat "$receipt" "$workdir/consumer-auth.err" >&2
			return 1
		fi
		echo "consumer auth check skipped: apid has not released consumer auth to the acceptance account" >&2
	else
		jq -e '.consumer_auth_mode == "required"' "$receipt" >/dev/null
		wait_for_http_status "${app_url%/}/" 401 "$headers" "$body"
		jq -e '.code == "consumer_key_required"' "$body" >/dev/null
		set_app_policy "$slug" "$receipt" --consumer-auth-mode optional
		jq -e '.consumer_auth_mode == "optional"' "$receipt" >/dev/null
		wait_for_http_status "${app_url%/}/" 200 "$headers" "$body"
	fi

	# Toggle the plan-enabled transport/telemetry settings together and read
	# back each value. A disabled WebSocket upgrade has a deterministic 501
	# response, which proves the gateway consumed the new app policy. Route
	# metrics belong to the internal route insights capability (rc.303).
	local disable=(--no-streaming-enabled --no-websocket) enable=(--streaming-enabled --websocket-enabled)
	local route_metrics=false
	if capability_released route-insights; then
		disable+=(--no-route-metrics)
		enable+=(--route-metrics)
		route_metrics=true
	else
		echo "route metrics check skipped: route-insights is not released to the acceptance account" >&2
	fi
	set_app_policy "$slug" "$receipt" "${disable[@]}"
	assert_policy_bool "$receipt" streaming_enabled false
	assert_policy_bool "$receipt" websocket_enabled false
	if [[ "$route_metrics" == true ]]; then
		assert_policy_bool "$receipt" route_metrics_enabled false
	fi
	local ws_status
	ws_status="$(curl --http1.1 --silent --show-error --connect-timeout 3 --max-time 10 \
		--dump-header "$headers" --output "$body" --write-out '%{http_code}' \
		-H 'Connection: Upgrade' -H 'Upgrade: websocket' \
		-H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
		"${app_url%/}/" 2>/dev/null || true)"
	[[ "$ws_status" == 501 ]]
	grep -qi '^x-faas-error-reason: websocket_not_on_plan' "$headers"

	# Restore every changed value and verify the CLI readback matches the saved
	# response before the acceptance app is removed by cleanup.
	set_app_policy "$slug" "$receipt" "${enable[@]}"
	assert_policy_bool "$receipt" maintenance_mode false
	assert_policy_bool "$receipt" streaming_enabled true
	assert_policy_bool "$receipt" websocket_enabled true
	assert_policy_bool "$receipt" route_metrics_enabled true
	jq -e '.consumer_auth_mode == "optional"' "$receipt" >/dev/null
}

# Per-node canary: cd-platform runs it after each compute node activates and
# before the next one starts. Placement and build claims are fleet-wide, so it
# deploys fresh apps, both shapes, until the just-activated node serves one
# and has built one. rc.301's fsn-2 served traffic while its builderd failed
# every build, and only an operator's manual hold kept fsn-3 on the old
# release. Any failed deployment ends the canary.
#
# Each round submits a hello-node and a function-node at once. Every builderd
# runs one build at a time (pkg/builderd maxBuilderSlots), so another node can
# take only one of the pair and a healthy activated node claims the other.
# One deployment at a time let the other node win every build: rc.309's fsn-2
# canary deployed twice in its 20 minutes, both built on fsn-3, and failed.
# The pair only splits when both builds need a builder VM. A build-cache hit
# needs no slot and finishes in seconds, so whichever builderd claims first
# takes every one: rc.345's fsn-3 canary followed fsn-2's, the templates were
# cached, and fsn-2 (in the database's zone) built all six in under ten
# seconds each. Each canary deployment therefore builds a fresh source.
#
# A builderd now runs as many builds as the node's reserved builder slots
# (ADR-20261118154632, up to api.BuilderReservedSlotsMax = 4), so a pair no
# longer splits: on rc.368 bhs-3's two slots took both builds of all three
# pairs and bhs-2's canary failed with a healthy builderd. This step does not
# know how many other nodes can claim, so each round doubles (2, 4, 8): once
# a round has more fresh builds than the other nodes' slots, a healthy
# activated node claims one of them.
if [[ -n "$ACCEPTANCE_NODE" ]]; then
	# Slugs stay reserved after cleanup, so each node's apps carry its name
	# (a valid slug is at most 40 characters).
	node_tag="$(printf '%s' "${ACCEPTANCE_NODE%%.*}" | tr '[:upper:]' '[:lower:]' | tr -c 'a-z0-9-' '-' | cut -c1-10)"
	node_report="$workdir/node.json"
	# The node activated before this step started. Placement prefers the node
	# with the most headroom, which after the previous node's drain is rarely
	# this one (rc.347: fsn-3 built a canary app and placed none of six), so
	# an instance the node itself started since now also proves it serves.
	canary_since="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	canary_deadline=$((SECONDS + 20 * 60))
	i=0
	round_size=2
	while ((i < NODE_CANARY_MAX_DEPLOYMENTS && SECONDS < canary_deadline)); do
		pids=()
		round_slugs=()
		round_outputs=()
		for ((r = 0; r < round_size; r++)); do
			((i < NODE_CANARY_MAX_DEPLOYMENTS)) || break
			template=hello-node
			((r % 2 == 0)) || template=function-node
			i=$((i + 1))
			canary_slug="ra-${short_sha}-${run_suffix}-${node_tag}-${i}"
			canary_output="$workdir/${canary_slug}.json"
			slugs+=("$canary_slug")
			round_slugs+=("$canary_slug")
			round_outputs+=("$canary_output")
			phase "node canary ${ACCEPTANCE_NODE}: deployment ${i} (${template})"
			deploy_one "$template" "$canary_slug" "$canary_output" fresh & pids+=("$!")
		done
		failed=0
		for index in "${!pids[@]}"; do
			rc=0
			wait "${pids[$index]}" || rc=$?
			if (( rc != 0 )); then
				failed=1
				report_failed_deploy "${round_slugs[$index]}" "${round_outputs[$index]}" "$rc"
			fi
		done
		if (( failed != 0 )); then
			echo "node canary deployment for ${ACCEPTANCE_NODE} failed" >&2
			exit 1
		fi
		for output in "${round_outputs[@]}"; do
			verify_receipt "$output"
		done
		node_exit=0
		"$GREGALECTL_BIN" release-acceptance verify-node --node "$ACCEPTANCE_NODE" \
			--slugs "$(IFS=,; echo "${slugs[*]}")" --since "$canary_since" >"$node_report" || node_exit=$?
		if (( node_exit == 0 )); then
			printf 'node canary passed: release=%s node=%s deployments=%s\n' \
				"$RELEASE_SHA" "$ACCEPTANCE_NODE" "${#slugs[@]}"
			exit 0
		fi
		(( node_exit == 3 )) || exit "$node_exit"
		round_size=$((round_size * 2))
	done
	echo "node canary did not see ${ACCEPTANCE_NODE} serve and build an acceptance app within ${NODE_CANARY_MAX_DEPLOYMENTS} deployments and 20 minutes" >&2
	jq -c . "$node_report" >&2 || true
	exit 1
fi

phase "first wave: $((ACTIVE_NODE_COUNT * 2)) deployments"
# Submit both execution shapes. Placement is capacity-ranked, not round-robin,
# so this first wave proves both shapes but cannot guarantee node coverage.
pids=()
outputs=()
wave_slugs=()
for i in $(seq 1 "$ACTIVE_NODE_COUNT"); do
	app_slug="ra-${short_sha}-${run_suffix}-a${i}"
	function_slug="ra-${short_sha}-${run_suffix}-f${i}"
	slugs+=("$app_slug" "$function_slug")
	app_output="$workdir/${app_slug}.json"
	function_output="$workdir/${function_slug}.json"
	outputs+=("$app_output" "$function_output")
	deploy_one hello-node "$app_slug" "$app_output" & pids+=("$!")
	wave_slugs+=("$app_slug")
	deploy_one function-node "$function_slug" "$function_output" & pids+=("$!")
	wave_slugs+=("$function_slug")
done

failed=0
for index in "${!pids[@]}"; do
	rc=0
	wait "${pids[$index]}" || rc=$?
	if (( rc != 0 )); then
		failed=1
		report_failed_deploy "${wave_slugs[$index]}" "${outputs[$index]}" "$rc"
	fi
done
(( failed == 0 )) || { echo "one or more production acceptance deployments failed" >&2; exit 1; }

for output in "${outputs[@]}"; do
	verify_receipt "$output"
done

# The released customer binary owns the complete app-policy mutation path.
# Exercise it against one fresh production app before placement and rollout
# checks, then restore every tested setting before the app is deleted.
phase "first wave live; app policy controls"
verify_app_policy_controls "${slugs[0]}"

slug_csv="$(IFS=,; echo "${slugs[*]}")"
phase "placement check"
placement_file="$workdir/placement.json"
placement_ok=false
if "$GREGALECTL_BIN" release-acceptance verify-placement --slugs "$slug_csv" >"$placement_file"; then
	placement_ok=true
else
	placement_exit=$?
	(( placement_exit == 3 )) || exit "$placement_exit"
fi

# If the capacity chooser placed the entire first wave on one node, submit
# bounded, serial follow-ups until an actual running/parked instance covers
# every active node. Every added deployment must pass the same receipt and
# public smoke checks; this is not a placement-gate bypass. A saturated or
# unreachable node remains a hard failure after the bounded budget.
max_extra=$((ACTIVE_NODE_COUNT * 4))
coverage_deadline=$((SECONDS + 25 * 60))
for ((i=1; i<=max_extra; i++)); do
	if [[ "$placement_ok" == true ]]; then
		break
	fi
	if ((SECONDS >= coverage_deadline)); then
		break
	fi
	extra_slug="ra-${short_sha}-${run_suffix}-x${i}"
	phase "coverage deployment ${i}"
	extra_output="$workdir/${extra_slug}.json"
	slugs+=("$extra_slug")
	rc=0
	deploy_one hello-node "$extra_slug" "$extra_output" || rc=$?
	if (( rc != 0 )); then
		report_failed_deploy "$extra_slug" "$extra_output" "$rc"
		echo "a production acceptance coverage deployment failed" >&2
		exit 1
	fi
	verify_receipt "$extra_output"
	slug_csv="$(IFS=,; echo "${slugs[*]}")"
	if "$GREGALECTL_BIN" release-acceptance verify-placement --slugs "$slug_csv" >"$placement_file"; then
		placement_ok=true
	else
		placement_exit=$?
		(( placement_exit == 3 )) || exit "$placement_exit"
	fi
done
if [[ "$placement_ok" != true ]]; then
	echo "production acceptance placement did not cover every active node within ${max_extra} extra verified deployments and the 25-minute admission window" >&2
	jq -c . "$placement_file" >&2
	exit 1
fi
jq -e --argjson expected "$ACTIVE_NODE_COUNT" \
	'.ready == true and ((.nodes | length) == $expected)' "$placement_file" >/dev/null

# A redeploy must keep the prior revision publicly serving until the candidate
# finishes post-readiness verification. Probe the hello app's origin / route:
# /healthz defaults to an edge answer and cannot prove workload continuity.
# The final wait uses the shipped CLI, proving it does not return during the
# temporary live state.
phase "redeploy with continuity probes"
redeploy_queued="$workdir/redeploy-queued.json"
FAAS_JSON=1 "$GREGALE_BIN" deploy \
	--template hello-node --name "${slugs[0]}" --no-wait --yes --no-require-authn \
	--reason production-release-redeploy-acceptance >"$redeploy_queued"
redeploy_id="$(jq -er '.id' "$redeploy_queued")"
redeploy_final="$workdir/redeploy-final.json"
FAAS_JSON=1 "$GREGALE_BIN" deployment wait "$redeploy_id" \
	--rollout --timeout "$DEPLOY_TIMEOUT_SECONDS" >"$redeploy_final" &
wait_pid="$!"
probe_headers="$workdir/redeploy-health-headers"
probe_body="$workdir/redeploy-health-body"
continuity_probe() {
	curl --fail-with-body --silent --show-error --connect-timeout 3 --max-time 10 \
		--dump-header "$probe_headers" --output "$probe_body" \
		"https://${slugs[0]}.${FAAS_APPS_DOMAIN}/"
}
report_continuity_failure() {
	echo "continuity probe failed (curl exit $1)" >&2
	if [[ -s "$probe_headers" ]]; then
		# Retain only response metadata. The request-id lets operators
		# correlate this exact failed probe with edge and compute logs.
		sed -n '1p' "$probe_headers" >&2
		grep -i '^x-faas-request-id:' "$probe_headers" >&2 || true
	fi
	if [[ -s "$probe_body" ]]; then
		head -c 2048 "$probe_body" >&2
		echo >&2
	fi
}
# A lost serving revision keeps failing until the candidate is live, so one
# failed probe gets an immediate retry. A failed retry, or a second failure
# anywhere in the redeploy, fails the gate. rc.307's acceptance failed on a
# single 503 (wake queue budget) during a 20 s control-plane Postgres stall.
continuity_failures=0
while kill -0 "$wait_pid" 2>/dev/null; do
	probe_rc=0
	continuity_probe || probe_rc=$?
	if (( probe_rc != 0 )); then
		continuity_failures=$((continuity_failures + 1))
		report_continuity_failure "$probe_rc"
		retry_rc=1
		if (( continuity_failures == 1 )); then
			sleep 1
			retry_rc=0
			continuity_probe || retry_rc=$?
			if (( retry_rc != 0 )); then
				continuity_failures=$((continuity_failures + 1))
				probe_rc=$retry_rc
				report_continuity_failure "$retry_rc"
			fi
		fi
		if (( retry_rc != 0 )); then
			kill "$wait_pid" 2>/dev/null || true
			wait "$wait_pid" 2>/dev/null || true
			echo "previous serving revision became unavailable during redeploy (${continuity_failures} failed probes, last curl exit ${probe_rc})" >&2
			exit 1
		fi
		phase "continuity probe failed once and recovered on an immediate retry; one isolated failure is tolerated"
	fi
	sleep "$CONTINUITY_PROBE_INTERVAL_SECONDS"
done
wait "$wait_pid"
verify_receipt "$redeploy_final" "$(jq -er '.app_url' "${outputs[0]}")"
# Report how the canary finished: advance_probe_evidence is the quiet-release
# path, advance_low_traffic means stages waited CanaryLowTrafficMaxHold.
phase "redeploy rollout complete: $(jq -r '[
	"preset=\(.canary_preset // "none")",
	"last_advance=\(.rollout_decision.rule // "none")",
	"rollout_seconds=\(if .rollout_started_at and .rollout_completed_at then
		(.rollout_completed_at | sub("\\.[0-9]+"; "") | fromdateiso8601) - (.rollout_started_at | sub("\\.[0-9]+"; "") | fromdateiso8601)
	else "unknown" end)"
] | join(" ")' "$redeploy_final" 2>/dev/null || echo "summary unavailable")"

if [[ "$SHARED_RETRY_BUDGET_REQUIRED" == true ]]; then
	phase "shared retry-budget gate"
	PROMETHEUS_URL="$PROMETHEUS_URL" \
		EXPECTED_GATEWAY_COUNT="$EXPECTED_GATEWAY_COUNT" \
		"$SHARED_RETRY_BUDGET_SCRIPT"
fi

printf 'production acceptance passed: release=%s nodes=%s deployments=%s\n' \
	"$RELEASE_SHA" "$ACTIVE_NODE_COUNT" "${#slugs[@]}"
