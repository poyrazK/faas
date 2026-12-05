#!/usr/bin/env bash
set -euo pipefail

: "${GREGALE_RELEASE_OUTPUT_TEST_APP:?set the dedicated app slug on your native Gregale test stack}"

dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
cp "$dir/release-event-output-guest.mjs" "$fixture/server.mjs"
cat >"$fixture/package.json" <<'JSON'
{"name":"release-event-output-drill","version":"1.0.0","private":true,"scripts":{"start":"node server.mjs"}}
JSON
cat >"$fixture/gregale.yaml" <<'YAML'
event_triggers: []
event_handler_check:
  timeout_seconds: 180
  fixtures:
    - name: invoice-paid
      source: invoice-retry-drill
      type: invoice.paid
      data: '{"invoice_id":"invoice-42"}'
      expect_result: '{"recorded":true}'
      expect_event:
        source: invoice-retry-drill
        type: invoice.recorded
        data: '{"invoice_id":"invoice-42"}'
YAML

run_check() {
  local mode=$1 verdict=$2 count=$3 code=$4 receipt deployment report status deadline
  printf '%s\n' "$mode" >"$fixture/output-mode"
  receipt=$(gregale deploy --path "$fixture" --source=worktree --name "$GREGALE_RELEASE_OUTPUT_TEST_APP" --app --no-traffic --wait --json)
  deployment=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' <<<"$receipt")
  gregale release event check start "$deployment" --json >/dev/null
  deadline=$((SECONDS + 210))
  while (( SECONDS < deadline )); do
    report=$(gregale release event check status "$deployment" --json)
    status=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["status"])' <<<"$report")
    if [[ "$status" != pending && "$status" != running ]]; then
      python3 -c '
import json, sys
report = json.load(sys.stdin)
deployment, verdict, count, code = sys.argv[1:]
fixture = report["fixtures"][0]
assert report["deployment_id"] == deployment, report
assert report["status"] == verdict and report.get("code", "") == code, report
assert fixture["attempts"] == 2, report
assert fixture["event_assertion"]["accepted_count"] == int(count), report
print(deployment, verdict, fixture["attempts"], fixture["event_assertion"]["accepted_count"])
' "$deployment" "$verdict" "$count" "$code" <<<"$report"
      return
    fi
    sleep 3
  done
  printf 'Timed out waiting for fixture evidence on %s\n' "$deployment" >&2
  return 1
}

run_check distinct failed 2 expected_event_duplicated
run_check stable passed 1 ""
