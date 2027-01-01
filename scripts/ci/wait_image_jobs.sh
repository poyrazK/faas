#!/usr/bin/env bash
# Wait until images.yml has published the images a release needs.
#
#   wait_image_jobs.sh SOURCE_SHA JOB_NAME [JOB_NAME ...]
#
# Judges only the named jobs of the images.yml push run for SOURCE_SHA on
# main. Each of them builds, scans, promotes and attests its image by itself,
# so once it succeeded its sha-<commit> tag is final. The run's other jobs
# must not hold a release: rc.423 (2026-12-26) timed out twice, the second
# time with every image published, because the run's closing gate job waited
# 29 minutes for a runner.
#
# Fails at once when a named job did not succeed, and when the run ended
# without it. The wait covers a busy runner queue, not only the builds: that
# day the last image was published 97 minutes after the push.
#
# Environment: GH_TOKEN, GITHUB_REPOSITORY, and optionally
#   IMAGE_WAIT_MINUTES      longest wait for the jobs (default 100)
#   IMAGE_WAIT_UNTIL        when that wait ends (Unix time). The first call in
#                           a workflow job sets it for the later ones, so
#                           several waits together stay within the limit
#   IMAGE_RUN_WAIT_MINUTES  longest wait for the run to exist (default 15)
#   IMAGE_WAIT_SECONDS      pause between checks (default 30)
set -euo pipefail

if (( $# < 2 )) || ! [[ "$1" =~ ^[0-9a-f]{40}$ ]]; then
  echo "usage: $0 SOURCE_SHA JOB_NAME [JOB_NAME ...]" >&2
  exit 2
fi
source_sha="$1"
shift
wait_minutes="${IMAGE_WAIT_MINUTES:-100}"
run_wait_minutes="${IMAGE_RUN_WAIT_MINUTES:-15}"
interval="${IMAGE_WAIT_SECONDS:-30}"
for value in "$wait_minutes" "$run_wait_minutes" "$interval"; do
  [[ "$value" =~ ^[0-9]+$ ]] || { echo "waits must be whole numbers, got '$value'" >&2; exit 2; }
done

names="$(printf '%s\n' "$@" | jq -Rnc '[inputs]')"
if [[ -z "${IMAGE_WAIT_UNTIL:-}" ]]; then
  IMAGE_WAIT_UNTIL=$(( $(date +%s) + wait_minutes * 60 ))
  [[ -z "${GITHUB_ENV:-}" ]] || echo "IMAGE_WAIT_UNTIL=$IMAGE_WAIT_UNTIL" >> "$GITHUB_ENV"
fi
[[ "$IMAGE_WAIT_UNTIL" =~ ^[0-9]+$ ]] || { echo "IMAGE_WAIT_UNTIL must be a Unix time, got '$IMAGE_WAIT_UNTIL'" >&2; exit 2; }
run_deadline=$(( SECONDS + run_wait_minutes * 60 ))
# A long wait makes hundreds of API calls; one failed call is not a verdict.
api_failures=0
api_failure_limit=10

# read_state sets run_url, run_status and jobs: per named job, its state
# ("success", "waiting", "missing", or the conclusion it failed with).
read_state() {
  local runs run_id pages
  run_url="" run_status="" jobs="[]"
  runs="$(gh api --method GET "repos/${GITHUB_REPOSITORY}/actions/workflows/images.yml/runs" \
    -f branch=main -f event=push -f head_sha="$source_sha" -f per_page=100)" || return 1
  runs="$(jq -c --arg sha "$source_sha" \
    '[.workflow_runs[] | select(.head_sha == $sha)] | sort_by(.id) | last // empty' <<< "$runs")" || return 1
  [[ -n "$runs" ]] || return 0
  run_id="$(jq -r '.id' <<< "$runs")"
  pages="$(gh api --paginate "repos/${GITHUB_REPOSITORY}/actions/runs/${run_id}/jobs?per_page=100")" || return 1
  jobs="$(jq -sc --argjson names "$names" '
    [.[].jobs[]] as $all
    | [$names[] as $name
       | ([$all[] | select(.name == $name)] | sort_by(.id) | last) as $job
       | {name: $name, url: ($job.html_url // ""),
          state: (if $job == null then "missing"
                  elif $job.status != "completed" then "waiting"
                  else ($job.conclusion // "unknown") end)}]' <<< "$pages")" || return 1
  run_status="$(jq -r '.status' <<< "$runs")"
  run_url="$(jq -r '.html_url' <<< "$runs")"
}

pending=""
while true; do
  if ! read_state; then
    api_failures=$(( api_failures + 1 ))
    if (( api_failures >= api_failure_limit )); then
      echo "::error::cannot read images.yml runs for $source_sha: $api_failures failed attempts in a row" >&2
      exit 1
    fi
    echo "cannot read images.yml runs for $source_sha (attempt $api_failures of $api_failure_limit)"
  elif [[ -z "$run_url" ]]; then
    api_failures=0
    if (( SECONDS >= run_deadline )); then
      echo "::error::images.yml has no push run on main for $source_sha after $run_wait_minutes minutes" >&2
      exit 1
    fi
    echo "waiting for images.yml to start for $source_sha"
  else
    api_failures=0
    failed="$(jq -r '.[] | select(.state | IN("success", "waiting", "missing") | not) | "\(.name): \(.state) \(.url)"' <<< "$jobs")"
    if [[ -n "$failed" ]]; then
      echo "::error::images.yml did not publish every image for $source_sha: ${failed//$'\n'/; }" >&2
      exit 1
    fi
    pending="$(jq -r '[.[] | select(.state != "success") | .name] | join(", ")' <<< "$jobs")"
    if [[ -z "$pending" ]]; then
      echo "images.yml published: $(jq -r 'map(.name) | join(", ")' <<< "$jobs") ($run_url)"
      exit 0
    fi
    if [[ "$run_status" == completed ]]; then
      echo "::error::$run_url for $source_sha ended without: $pending" >&2
      exit 1
    fi
    echo "waiting for $pending ($run_url)"
  fi
  if (( $(date +%s) >= IMAGE_WAIT_UNTIL )); then
    echo "::error::timed out after $wait_minutes minutes in all waiting for images.yml to publish ${pending:-the images} for $source_sha ${run_url}" >&2
    exit 1
  fi
  sleep "$interval"
done
