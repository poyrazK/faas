#!/usr/bin/env bash
set -euo pipefail

fail() { printf '%s\n' "$1" >&2; exit 1; }

app="$GREGALE_CHECK_APP"
api="${GREGALE_CHECK_API%/}"
[[ "$app" =~ ^[a-z0-9][a-z0-9-]*$ && "$api" =~ ^https://[a-zA-Z0-9.-]+(:[0-9]+)?$ &&
   "$GITHUB_EVENT_NAME" == deployment_status && "$ACTIONS_ID_TOKEN_REQUEST_URL" == https://* ]] ||
    fail "This job requires a Gregale GitHub deployment status and GitHub OIDC."

target="$(jq -ce --arg app "$app" '
    select(.deployment_status.state == "success" and
           .deployment_status.description == "Gregale staged candidate ready for required CI" and
           .deployment.environment == ("production/" + $app)) |
    (.deployment.payload | if type == "string" then fromjson else . end) as $payload |
    select($payload.gregale_check_app == $app) |
    {deployment_id: $payload.gregale_deployment_id, github_deployment_id: .deployment.id}
' "$GITHUB_EVENT_PATH")" || fail "The event did not select this app's staged deployment."
deployment="$(jq -er '.deployment_id | select(test("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$"))' <<< "$target")" ||
    fail "The event is missing an exact deployment ID."

separator='?'
[[ "$ACTIONS_ID_TOKEN_REQUEST_URL" != *\?* ]] || separator='&'
assertion="$(curl -fsS --max-time 15 -H "Authorization: Bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
    "${ACTIONS_ID_TOKEN_REQUEST_URL}${separator}audience=gregale" | jq -er '.value')" ||
    fail "Could not obtain a GitHub OIDC assertion."
request="$(jq -cn --arg app "$app" --arg assertion "$assertion" --argjson target "$target" '
    {provider:"github",aud:"gregale",token:$assertion,app:$app,capability:"staged-deployment-check",deployment_check:$target}
')"
exchange=""
for attempt in 1 2 3 4; do
    if exchange="$(printf '%s' "$request" | curl -fsS --max-time 15 \
        -H 'Content-Type: application/json' --data-binary @- "$api/v1/auth/oidc/exchange")"; then
        break
    fi
    [ "$attempt" = 4 ] || sleep 2
done
access="$(jq -er --arg deployment "$deployment" 'select(.deployment_id == $deployment) | .access_url' <<< "$exchange")" ||
    fail "Gregale did not grant access to the exact candidate. Check the configured workflow and job."
path="$(jq -er '.path' <<< "$exchange")"
endpoint="${access%#*}"
token="${access##*#}"
[[ "$endpoint" =~ ^https://[a-zA-Z0-9.-]+(:[0-9]+)?/\.well-known/gregale/preview-browser$ &&
   "$token" =~ ^[a-f0-9]{64}$ && "$path" == /* && "$path" != //* ]] ||
    fail "Gregale returned an invalid preview access URL or check path."
printf '::add-mask::%s\n' "$token"

jar="$(mktemp "${RUNNER_TEMP}/gregale-staged-cookie.XXXXXX")"
headers="$(mktemp "${RUNNER_TEMP}/gregale-staged-headers.XXXXXX")"
cleanup() { rm -f "$headers"; }
trap cleanup EXIT
if ! jq -cn --arg token "$token" '{token:$token}' | curl -fsS --max-time 20 -o /dev/null \
    -c "$jar" -H 'Content-Type: application/json' --data-binary @- "$endpoint"; then
    rm -f "$jar"
    fail "Could not redeem the deployment access credential."
fi
origin="${endpoint%/.well-known/gregale/preview-browser}"
if ! status="$(curl -fsS --max-time 20 -D "$headers" -o /dev/null -w '%{http_code}' -b "$jar" -- "$origin$path")" ||
   [[ "$status" != 2?? ]] ||
   ! awk -v deployment="$deployment" '
       tolower($1) == "x-faas-deployment-id:" {gsub(/\r/, "", $2); count++; observed=$2}
       END {exit !(count == 1 && observed == deployment)}
   ' "$headers"; then
    rm -f "$jar"
    fail "The staged GET did not return HTTP 2xx from the exact deployment."
fi
{
    printf 'deployment-id=%s\n' "$deployment"
    printf 'origin=%s\n' "$origin"
    printf 'cookie-jar=%s\n' "$jar"
} >> "$GITHUB_OUTPUT"
