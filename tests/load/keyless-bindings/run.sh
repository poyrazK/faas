#!/usr/bin/env bash
# ADR-20261210085843: the keyless bucket binding beta load run. Runs
# keyless.js against a deployed keyless journey app and prints the readout
# the beta gate needs:
#   - k6's thresholds: no failed round trip, every credential a workload
#     credential (GRGW...), round-trip p95 under 1.5 s;
#   - apid's workload credential answers by grant and result over the run
#     window (apid_workload_object_credentials_total): no keyless
#     "unavailable", and keyless credentials issued when APP was restarted
#     first. The metric is platform-wide; while the capability is in preview
#     only test accounts hold keyless bindings, so the keyless series is the
#     run's own. Other grants' failures are printed, not failed on.
#
# guest-init caches a workload credential until 5 minutes before it expires,
# so an instance asks apid at most every ~25 minutes. With APP set, run.sh
# restarts the app before the run so its fresh instances must fetch.
#
# Production load needs the owner's explicit OK at the time of the run.
#
# Setup (once): deploy tests/journeys/testdata/keyless-bucket as APP, then
#   gregale add bucket keyless-load --app APP --env production --keyless
#   gregale app restart APP
# Needs k6, jq, APP_URL, optionally APP (the app's slug, to restart it first;
# needs the gregale CLI logged in), and for the apid readout NODE_SSH (runs a command on
# a host: NODE_SSH <host> <command>) and CP (the control-plane host).
set -euo pipefail

: "${APP_URL:?set APP_URL to https://<keyless app host>}"
APP=${APP:-}
RATE=${RATE:-20}
DURATION=${DURATION:-5m}
VUS=${VUS:-50}
K6=${K6:-k6}
NODE_SSH=${NODE_SSH:-}
CP=${CP:-gregale-cp}
PROMETHEUS=${PROMETHEUS:-http://127.0.0.1:9095}
OUT=${OUT:-results-keyless-$(date -u +%Y%m%dT%H%M%SZ)}
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
mkdir -p "$OUT"

if [ "$(curl -fsS "$APP_URL/" | jq -r '.keyless and (.stored_key | not)')" != "true" ]; then
  echo "app at $APP_URL is not on a keyless binding without a stored key" >&2
  exit 2
fi

if [ -n "$APP" ]; then
  # --fresh --wait returns once new instances replaced the old ones and pass
  # readiness, so no instance holding a cached credential serves the run.
  gregale app restart "$APP" --fresh --wait >/dev/null
fi

start=$(date +%s)
k6_status=0
APP_URL="$APP_URL" RATE="$RATE" DURATION="$DURATION" VUS="$VUS" \
  "$K6" run --summary-export "$OUT/k6-summary.json" "$HERE/keyless.js" | tee "$OUT/k6.log" || k6_status=$?
end=$(date +%s)

apid_status=0
if [ -n "$NODE_SSH" ]; then
  sleep 30 # one scrape after the window
  window=$((end - start + 30))
  query="sum by (grant, result) (increase(apid_workload_object_credentials_total[${window}s]))"
  printf '%s' "$query" | "$NODE_SSH" "$CP" \
    "curl -fsS --get --data-urlencode query@- --data-urlencode time=$((end + 30)) $PROMETHEUS/api/v1/query" \
    >"$OUT/apid-credentials.json"
  jq -r '.data.result[] | "\(.metric.grant)/\(.metric.result)=\(.value[1] | tonumber | floor)"' "$OUT/apid-credentials.json" | tee "$OUT/apid-credentials.txt"
  issued=$(jq '[.data.result[] | select(.metric.grant=="keyless" and .metric.result=="issued") | .value[1] | tonumber] | add // 0' "$OUT/apid-credentials.json")
  failed=$(jq '[.data.result[] | select(.metric.grant=="keyless" and .metric.result=="unavailable") | .value[1] | tonumber] | add // 0' "$OUT/apid-credentials.json")
  others=$(jq '[.data.result[] | select(.metric.grant!="keyless" and .metric.result=="unavailable") | .value[1] | tonumber] | add // 0' "$OUT/apid-credentials.json")
  if awk "BEGIN{exit !($others >= 1)}"; then
    echo "note: $others unavailable answers on other grants (platform-wide, not this app's)" >&2
  fi
  need_issued=0
  [ -n "$APP" ] && need_issued=1
  if awk "BEGIN{exit !($failed >= 1 || ($need_issued == 1 && $issued < 1))}"; then
    echo "apid readout FAILED: keyless issued=$issued (required: $need_issued), keyless unavailable=$failed" >&2
    apid_status=1
  fi
else
  echo "NODE_SSH unset: skipped the apid credential readout" >&2
fi

if [ "$k6_status" -ne 0 ] || [ "$apid_status" -ne 0 ]; then
  echo "keyless load run: FAIL (k6=$k6_status apid=$apid_status); results in $OUT"
  exit 1
fi
echo "keyless load run: PASS; results in $OUT"
