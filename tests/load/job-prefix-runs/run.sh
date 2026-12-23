#!/usr/bin/env bash
# ADR-20261215090000: the jobs-over-a-prefix beta load run. Seeds OBJECTS
# small objects under load/in/ of a bucket, starts CONCURRENT prefix runs over
# them at once (PER_TASK objects per task, each run writing its own output
# prefix), and prints the readout the beta gate needs:
#   - every run succeeded and wrote one output per object;
#   - apid's prefix metrics over the run window: no failed or retrying
#     listing (apid_job_prefix_listings_total), no "unavailable" task
#     credential or object-list answer (apid_job_prefix_task_requests_total),
#     and listing p95 under LISTING_P95_MAX seconds
#     (apid_job_prefix_listing_duration_seconds). The metrics are
#     platform-wide; while the capability is in preview only test accounts
#     run prefix jobs, so the series are the run's own.
#
# Production load needs the owner's explicit OK at the time of the run.
#
# Setup (once), on an account with job-object-prefix-runs allowed:
#   gregale add bucket prefix-load --app APP
#   then a read_write S3 key for seeding: POST <bucket path>/s3-credentials
#   with {"permission": "read_write"} (as mintS3Credential in tests/journeys)
# Needs the gregale CLI logged in to that account, the aws CLI with that key
# (AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_ENDPOINT_URL_S3), APP and
# BUCKET (the bucket's name), and for the apid readout NODE_SSH (runs a
# command on a host: NODE_SSH <host> <command>) and CP (the control-plane host).
set -euo pipefail

: "${APP:?set APP to the app that owns the bucket}"
: "${BUCKET:?set BUCKET to the bucket name}"
OBJECTS=${OBJECTS:-5000}
PER_TASK=${PER_TASK:-50}
CONCURRENT=${CONCURRENT:-3}
LISTING_P95_MAX=${LISTING_P95_MAX:-60}
JOB=${JOB:-prefix-load}
NODE_SSH=${NODE_SSH:-}
CP=${CP:-gregale-cp}
PROMETHEUS=${PROMETHEUS:-http://127.0.0.1:9095}
OUT=${OUT:-results-job-prefix-$(date -u +%Y%m%dT%H%M%SZ)}
mkdir -p "$OUT"
export AWS_REQUEST_CHECKSUM_CALCULATION=when_required AWS_RESPONSE_CHECKSUM_VALIDATION=when_required

# Each task copies its batch into its run's output prefix through the
# run-scoped credential, reading the batch from GREGALE_INPUT_OBJECTS_URL.
# shellcheck disable=SC2016 # expanded inside the task, not here
TASK_SCRIPT='set -eu
mkdir -p ~/.aws && printf "[default]\ns3 =\n  addressing_style = path\n" > ~/.aws/config
export AWS_REQUEST_CHECKSUM_CALCULATION=when_required AWS_RESPONSE_CHECKSUM_VALIDATION=when_required
curl -fsS -H "Authorization: $AWS_CONTAINER_AUTHORIZATION_TOKEN" "$GREGALE_INPUT_OBJECTS_URL" |
  grep -o "\"key\":\"[^\"]*\"" | cut -d\" -f4 > /tmp/keys
n=0
while read -r key <&3; do
  aws s3 cp --quiet "s3://$GREGALE_INPUT_BUCKET/$key" "s3://$GREGALE_INPUT_BUCKET/${GREGALE_OUTPUT_PREFIX}$(basename "$key")" </dev/null
  n=$((n + 1))
done 3< /tmp/keys
[ "$n" -eq "$GREGALE_INPUT_COUNT" ] || { echo "copied $n of $GREGALE_INPUT_COUNT"; exit 4; }
echo "copied $n"'

echo "seeding $OBJECTS objects under s3://$BUCKET/load/in/"
seed=$(mktemp -d)
trap 'rm -rf "$seed"' EXIT
for i in $(seq -w 1 "$OBJECTS"); do printf 'object %s\n' "$i" >"$seed/o-$i.txt"; done
aws s3 rm --quiet --recursive "s3://$BUCKET/load/" || true
aws s3 sync --quiet "$seed" "s3://$BUCKET/load/in/"

gregale job delete "$JOB" >/dev/null 2>&1 || true
gregale job create "$JOB" --image amazon/aws-cli:2.22.35 -- /bin/sh -c "$TASK_SCRIPT" >/dev/null

start=$(date +%s)
pids=()
for i in $(seq 1 "$CONCURRENT"); do
  gregale job run "$JOB" --prefix "$APP/$BUCKET/load/in/" --per-task "$PER_TASK" --output-prefix "load/out-$i/" \
    --wait --wait-timeout 30m >"$OUT/run-$i.log" 2>&1 &
  pids+=("$!")
done
runs_status=0
for i in "${!pids[@]}"; do
  if ! wait "${pids[$i]}"; then
    echo "run $((i + 1)) failed; see $OUT/run-$((i + 1)).log" >&2
    runs_status=1
  fi
done
end=$(date +%s)
echo "runs finished in $((end - start)) s"

for i in $(seq 1 "$CONCURRENT"); do
  got=$(aws s3 ls --recursive "s3://$BUCKET/load/out-$i/" | wc -l | tr -d ' ')
  echo "run $i outputs: $got of $OBJECTS" | tee -a "$OUT/outputs.txt"
  [ "$got" -eq "$OBJECTS" ] || runs_status=1
done

apid_status=0
if [ -n "$NODE_SSH" ]; then
  sleep 30 # one scrape after the window
  # The window opens 60 s before the runs: increase() needs a sample from
  # before the first listing, or it drops what the first scrape counted.
  window=$((end - start + 30 + 60))
  query() {
    printf '%s' "$1" | "$NODE_SSH" "$CP" \
      "curl -fsS --get --data-urlencode query@- --data-urlencode time=$((end + 30)) $PROMETHEUS/api/v1/query"
  }
  query "sum by (result) (increase(apid_job_prefix_listings_total[${window}s]))" >"$OUT/apid-listings.json"
  query "sum by (route, result) (increase(apid_job_prefix_task_requests_total[${window}s]))" >"$OUT/apid-tasks.json"
  query "histogram_quantile(0.95, sum by (le) (increase(apid_job_prefix_listing_duration_seconds_bucket[${window}s])))" >"$OUT/apid-listing-p95.json"
  jq -r '.data.result[] | "listing/\(.metric.result)=\(.value[1] | tonumber | floor)"' "$OUT/apid-listings.json" | tee "$OUT/apid.txt"
  jq -r '.data.result[] | "\(.metric.route)/\(.metric.result)=\(.value[1] | tonumber | floor)"' "$OUT/apid-tasks.json" | tee -a "$OUT/apid.txt"
  bad_listings=$(jq '[.data.result[] | select(.metric.result=="failed" or .metric.result=="retrying") | .value[1] | tonumber] | add // 0' "$OUT/apid-listings.json")
  listed=$(jq '[.data.result[] | select(.metric.result=="listed") | .value[1] | tonumber] | add // 0' "$OUT/apid-listings.json")
  unavailable=$(jq '[.data.result[] | select(.metric.result=="unavailable") | .value[1] | tonumber] | add // 0' "$OUT/apid-tasks.json")
  p95=$(jq -r '.data.result[0].value[1] // "NaN"' "$OUT/apid-listing-p95.json")
  echo "listing p95=${p95}s" | tee -a "$OUT/apid.txt"
  if awk "BEGIN{exit !($bad_listings >= 1 || $listed < $CONCURRENT || $unavailable >= 1 || !(\"$p95\" + 0 < $LISTING_P95_MAX) || \"$p95\" == \"NaN\")}"; then
    echo "apid readout FAILED: listed=$listed (want $CONCURRENT) failed+retrying=$bad_listings task unavailable=$unavailable p95=$p95 (max $LISTING_P95_MAX)" >&2
    apid_status=1
  fi
else
  echo "NODE_SSH unset: skipped the apid readout" >&2
fi

gregale job delete "$JOB" >/dev/null 2>&1 || true
if [ "$runs_status" -ne 0 ] || [ "$apid_status" -ne 0 ]; then
  echo "job prefix load run: FAIL (runs=$runs_status apid=$apid_status); results in $OUT"
  exit 1
fi
echo "job prefix load run: PASS; results in $OUT"
