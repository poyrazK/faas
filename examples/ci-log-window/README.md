# Read one runtime log window from CI

This is a read of the **retained live ring**, not a durable archive or an
assertion that every line the program wrote was captured. It doesn't start or
wake an app. Use the instance that actually served the acceptance request
(`X-Faas-Instance-Id` as seen by the app), not the startup environment after
snapshot restore.

`GET /v1/apps/{slug}/logs?window=1` takes one `instance` UUID, `start` and
`end` (RFC3339 timestamps; start inclusive, end exclusive), and optional
`limit` (1 to 500, default 500). The window must have ended already and be no
longer than one hour. Do not send tail, archive, or other filter parameters.
It reads at most 4,096 frames in 20 seconds and caps each line at 4 KiB.
The worker also caps the number of retained rows it can inspect per read.
Output is JSON, not SSE. Counted severities refer to the returned lines only;
unclassified lines are counted as `unknown`.

```sh
# GREGALE_TOKEN is your scoped read-only CI credential, not a deployment key.
# Bound the request; quote the header through curl's stdin configuration.
export API=https://api.gregale.dev
printf 'header = "Authorization: Bearer %s"\n' "$GREGALE_TOKEN" |
  curl --silent --show-error --fail-with-body --max-time 25 --config - \
    --get "$API/v1/apps/$APP/logs" \
    --data 'window=1' \
    --data-urlencode "instance=$INSTANCE" \
    --data-urlencode "start=$START" \
    --data-urlencode "end=$END" \
    --data 'limit=100' > log-window.json
# Log a unique marker from the acceptance request and supply it as EXPECTED_LOG.
# Check it after the app is ready and the chosen window has closed.
: "${EXPECTED_LOG:?set EXPECTED_LOG to the unique marker emitted by the app}"
jq -e --arg marker "$EXPECTED_LOG" \
  '.complete == true and any(.lines[]; .line == $marker)' log-window.json >/dev/null
```

A gap, cap, unavailable upstream, or missing ring produces
`complete: false` with a reason. Choose `start` after the instance is ready.
A window that starts before the current ring opened (for example, across
a live migration) is incomplete even if some lines remain. A worker
without bounded-window support returns incomplete until it is upgraded.
Known hourly log-allowance loss returns `allowance_dropped`, even if the
one-time warning line is outside the window. If the worker hits its
read budget before inspecting the whole retained window, it returns
`worker_scan_limit`. Neither response proves that the missing logs were clean.
A covered ring with no matching lines is complete, but the marker
assertion above still fails. A parked instance's window does not silently
fall back to the archive and is never a clean empty result. For a parked
instance use the existing per-instance, per-day archive with its normal
read credential, after its archive is available.

## GitHub OIDC pilot

For the short-lived credential, a platform operator must opt an existing
GitHub trust policy in by setting
`required_claims.gregale_log_window_workflow_ref` to an exact workflow ref,
such as `owner/repo/.github/workflows/acceptance.yml@refs/heads/main`.
Roll out the API version supporting this setting before configuring it.
Do not add the log audience or change `workflow_ref` on the base policy.
The reserved setting is enforced as the signed `workflow_ref` only during
log exchanges; deployment exchanges retain their existing policy. The app
must already be bound to this repository and the ref must be an app deploy
branch. Only push, scheduled, and manually triggered branch runs
are admitted; PR and PR-target jobs cannot request the credential.

Request an IdP token for the dedicated audience in that workflow
(`permissions: id-token: write`). Exchange it through the JSON profile of
`POST /v1/auth/oidc/exchange` with `provider: github`, `token: <IdP JWT>`,
`aud: gregale-ci-logs`, `app: <slug>`, and `capability: log-window-read`.
Use the returned bearer as `GREGALE_TOKEN`; never print it in job output.
It expires in at most five minutes or sooner if the IdP assertion expires.
It cannot deploy, tail, read archives, read other APIs, or access sibling apps.
A log-audience assertion cannot be exchanged for a deployment bearer.
