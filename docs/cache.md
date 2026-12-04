# Declarative response caching

Serve public API reads without waking your app (beta). Your pricing page can
fetch `/api/pricing` from Gregale's gateway while your app is parked. A cache
rule selects a public `GET` or `HEAD` route and sets how long each response
stays fresh. Purge the cached response when prices change.

## Create a rule

Inside a linked project, declare the common case directly:

```sh
gregale edge cache GET /products/:id for 30s \
  --stale-while-revalidate 1m \
  --stale-if-error 5m \
  --vary-on Accept-Language
```

Pass `--app shop` when the current directory is not linked, and `--host
api.example.com` to override the app's canonical hostname. Named route
segments such as `:id` match one path segment; the command stores the gateway
glob `/products/*`. `GET` and `HEAD` are supported.

The lower-level edge-rule form exposes the same configuration explicitly:

```sh
gregale edge rule create \
  --app shop \
  --kind cache \
  --match-host api.example.com \
  --match-path '/products/*' \
  --match-method GET \
  --cache-max-age-seconds 30 \
  --cache-stale-while-revalidate-seconds 60 \
  --cache-stale-if-error-seconds 300 \
  --cache-vary-on Accept-Language
```

This makes a successful public response fresh for 30 seconds. For the next 60
seconds, Gregale may return the stale response immediately and refresh that
exact key in the background. By default, that refresh can wake a parked app.
If the origin fails, the response remains eligible for stale-on-error for up
to 300 seconds after freshness expires.

### Test a cache rule

In your app’s **Edge rules** tab, choose **Test this URL** beside an enabled
cache rule. Use a concrete HTTPS URL on the app’s Gregale hostname or a verified
custom domain attached to the app. Gregale sends one anonymous request through
its gateway. A miss can reach or wake the app.

The result shows the HTTP status and the selected rule’s confirmed cache
decision. A hit or stale response includes its age when available. Run the
same URL again after a miss to see whether the response was stored. An
unconfirmed result means the selected rule did not report a cache decision.
The check uses the gateway’s response and does not follow redirects.

Choose **Inspect cache without waking** for a public GET URL on a production
hostname. Gregale checks the anonymous variant with no request headers and
reports **Fresh**, **Stale**, **Missing**, or **Unavailable**. A retained
copy shows its age, remaining freshness, and whether it was found in the
gateway cache or shared tier. The inspection keeps the app parked and leaves
the cache untouched. If the gateways are serving a traffic split, or the
selected gateway cannot verify the route or read the cache, the result is
**Unavailable**.

### Save a cache check

After inspecting a public GET URL, choose **Save this check**. Gregale saves
the selected cache rule, hostname, and exact URL including the query string.
An app can keep up to ten saved checks.

Open **Wakes → Cache activity → Saved cache checks** after a deploy or purge
and choose **Run check**. The latest result shows when the inspection ran.
It uses cache metadata so the app stays parked. If the saved hostname or rule
becomes invalid, the result shows **Needs update** with the reason. Remove
that check and save one using the updated URL or rule.

Running a saved check records a new result and requires permission to
configure the app. An API key needs `deploy:write` or `admin`.

Choose **Check all serving gateways** to compare the same URL after a deploy
or purge. The summary counts Fresh, Stale, Missing, and Unavailable results.
Open **Gateway results** to see each gateway’s check time and cache tier.
The summary includes how many gateways returned a result. Gregale records
unreachable gateways and checks that time out as Unavailable. This inspection
also leaves the app parked and the cache untouched.

### Verify a cached content version

Open a saved check and choose **Edit expected content version**. Enter a
case-sensitive version such as `pricing-42` and save it. The check reads the
same `X-Content-Version` header used by verified cache publishes.

Choose **Check all serving gateways** to see how many cached copies match,
differ, or have an unknown version. Expand the results to see the cached
version alongside freshness. Copies with a missing or invalid version header
show **Version unknown**. Gateway results that are **Missing** or
**Unavailable** remain visible in the freshness summary.

After changing the expected version, run the check again to verify it. Each
result keeps the version that it checked against. Clear the field and save
to stop comparing versions on future runs.

### Keep the app parked during refresh

In the dashboard, open your app's **Wakes** tab. The **What keeps it awake**
panel offers **Review cache rule** for routes where the Route Advisor has a
draft. Review the freshness window, observed response changes, anonymous
request share, and matching hostnames. Save the drafts, then enable them from
the app's **Edge rules** tab when ready.

Use **Refresh only while the app is running** on a cache rule to prevent
background refreshes from waking it. Set a positive stale-while-revalidate
window and set stale-if-error to 0. Run this command from a linked app.

```sh
gregale edge cache GET /api/pricing for 30s \
  --stale-while-revalidate 2m \
  --stale-if-error 0s \
  --refresh-only-when-awake
```

This rule serves a cache entry for up to 150 seconds after it was stored.
After 30 seconds, a request can refresh it in the background if the selected
deployment is already running. While that deployment is parked, the gateway
serves the retained copy until its lifetime ends. A miss, expiry, or purge
lets the next eligible request wake the app and fetch a fresh copy.

Cache keys distinguish the app, deployment cohort, rule, HTTP method, hostname,
path escaping, original query string and configured `vary_on` header values.
Query order is preserved: `?id=1&id=2` and `?id=2&id=1` can select different
resources. Encoded slashes and an explicit empty `?` also keep separate entries.
The allowed vary headers are `Accept-Language` and `Accept-Encoding`. Rule
matching and path purges continue to use decoded paths.

## Safety rules

Requests with `Authorization` or any application cookie bypass the cache.
This checks header presence, including empty or repeated authorization fields
and cookies an origin may parse differently. Responses with
`Set-Cookie`, `Cache-Control: no-store`, or `Cache-Control: private` are not
stored. Only the documented safe status codes and bodies up to 1 MiB are
eligible. A cache miss or cache-backend failure always falls through to the
application.

Outside these rules, Cloudflare sits in front of every app. A response that
sets no `Cache-Control`, `CDN-Cache-Control` or `Cloudflare-CDN-Cache-Control`
is kept out of Cloudflare's cache, so per-user content never reaches another
user. To let Cloudflare cache a public asset, send a cache header such as
`Cache-Control: public, max-age=3600`.

Cached responses count toward monthly egress
([plans](plans.md#what-each-limit-means)). Fresh hits skip app execution.
Stale hits can trigger background compute unless the rule limits refresh to
running instances.

## See cache activity in Wakes

Open your app's **Wakes** tab and find **Cache activity** to see the last
24 hours for each rule. Edge responses include fresh and stale copies. Origin
requests include forwarded attempts, retries and background refreshes. Refresh
wakes count background refreshes that obtained a wake ID. Gregale records
wakes from explicit publishes separately. The top bypass
reason shows the most common request condition that prevented cache lookup.
Counts are rounded from sampled gateway counters and begin after gateways
collect the new metrics. Synthetic route probes and **Test this URL** are
excluded. A dash indicates that no count is available for the rule or no bypass
was observed in that window.

Use **Compare awake time** to see app-wide billed GB-hours before and after
enabling a rule. Gregale uses two 24-hour windows of whole UTC hours around
the recorded change and skips the partial hour when the rule changed. The
comparison needs complete retained request telemetry, at least 20 requests
in each window and a change in volume of at most 20%. Other routes and
background work can contribute to both totals.

Use **Review refresh settings** when the rule has triggered refresh wakes.
For a rule matching one exact path, **Purge this path** requests a purge and
shows its receipt once accepted. Wait for the receipt to show that the purge
applied, then use **Test this URL** to check a specific URL again.

### Alert when cache refreshes wake the app

In **Wakes → Cache activity**, choose **Create wake alert** on the cache rule.
The form starts at three refresh wakes in one hour. Set the threshold and
window, choose notification channels or a webhook, and add the rule.

Gregale evaluates the sampled gateway counters for the selected rule. Only
wakes triggered by background cache refreshes count. The alert links to the
rule's refresh settings. Gregale pauses evaluation when telemetry is missing or
the scrapes cannot establish which wakes occurred within the window.
Notification channels send a recovery notice
when the count falls below the threshold.

### Compare wakes after changing refresh settings

In **Wakes → Cache activity**, choose **Compare refresh settings** on a rule
after switching **Refresh only while the app is running** on or off. Gregale
shows background refresh wakes, wakes caused by eligible GET requests, and
eligible GET volume for the same rule before and after the switch.

The comparison uses two complete 24-hour windows of UTC hours and skips the
hour of the change. It needs a recorded switch, stable rule settings, and the
same gateway counter series with samples for every hour in both windows. Each
window needs at least 20 eligible GETs, with volume within 20% of the earlier
window.

**Collecting data** means the first full day after the switch is still
in progress. **Traffic changed** shows the two request volumes when the
change is too large for a fair comparison. Gregale reads gateway counters
so the comparison keeps parked apps asleep.

### See why requests woke the app

In **Wakes → Cache activity**, open **Why requests woke the app** in the
rule's **Request wakes** column. The breakdown uses the same window as the
cache activity table and counts eligible GET requests that admitted a wake.

- **Expired copy** means the gateway found a copy past its normal serving
  window, including a copy retained for origin errors. Review the rule's
  freshness and stale windows.
- **No usable copy found** means the lookup found no reusable response.
  Check whether the route needs a refresh after publish or deploy.
- **Cache store unavailable** means a shared cache read failed.
  Check cache availability before changing the rule.
- **Unknown** covers incomplete evidence and wakes recorded before gateway
  attribution was available.

Gregale reads the gateway counters to show this breakdown while parked apps
stay asleep.

## Refresh on publish

After publishing a new price or catalog update, open **Wakes → Cache
activity → Refresh on publish**. Choose a hostname and select up to four
additional routes. Each previous response retains its configured cache expiry
while Gregale checks the replacements. Each gateway switches all selected routes
together once every replacement is ready.

The group covers up to five exact public GET paths on one app and hostname. The cache rule
needs a positive freshness window and no conditions or header variants.
Gregale accepts a complete, cacheable HTTP 200 response of up to 128 KiB.
If a route fails validation, the receipt identifies it and the previous copies
keep their normal expiry. Gregale temporarily retains the validated public
responses so gateways can replay them. A later publish can replace one member
while remaining members keep their cache windows.

By default the refresh waits up to 15 minutes for a running instance.
To let a publish start a parked app, select **Allow this refresh to wake a
parked app**. The first route can trigger one wake. The receipt shows whether
the group woke the app and how long it took serving gateways to confirm it.

To verify a release, enter an **Expected release ID** in the dashboard or
send `expected_release_id` in the API request. Every selected route must return
one `X-Content-Version` response header with that ID. IDs are case-sensitive
and allow up to 128 visible ASCII characters, excluding commas. If a route
returns a different ID or its version header is missing or invalid, the
receipt identifies the path and shows the expected ID. A mismatch also shows
the ID the origin returned. The existing responses keep their normal expiry.

### Recheck a cached release

Once a verified publish is confirmed, open its receipt in **Refresh on
publish** and choose **Recheck cached release**. For a grouped publish,
choose one route from the receipt. Gregale uses the receipt’s public
production hostname and verified version.

The recheck shows which gateways currently have the expected content version.
A cached copy can be fresh and show **Version mismatch**. Results also show
missing copies, unknown versions, and unavailable gateways. This inspection
leaves the app parked and the cache untouched.

For a confirmed grouped publish, choose **Recheck all published routes** to
see one result per route. All routes use the receipt’s hostname and verified
version and share one time limit. When a route has changed or a gateway is
unavailable, the other results stay visible. Use **Route to recheck** to
check one route again after investigating.

### Save a published route as a cache check

Choose **Save route as a cache check** on a confirmed, version-verified
publish receipt. For a grouped publish, select one route first. Gregale
copies the hostname, route, cache rule, and verified version into **Wakes →
Cache activity → Saved cache checks**.

If the route already has a check, Gregale uses that check. When its expected
version differs from the receipt, review both versions and choose **Update
expected version** or **Keep saved version**. Existing observations retain
the version they verified. Run the saved check when you’re ready to inspect
the current cache.

### Refresh after production deploy

In **Wakes → Cache activity**, select **Refresh after deploy**. Save one
production hostname and up to five exact public GET cache rules. The plan
starts with the next full production cutover. Gregale verifies that every
response comes from the promoted deployment before publishing the group.

An unavailable promoted instance leaves the refresh waiting for up to
15 minutes after it queues. Enable **Allow a wake** to start that deployment
when needed. If production moves to a newer deployment while the job is
waiting, Gregale closes the older refresh. Save the plan again after changing
a selected rule.

Open the deployment to see **Production cache refresh**, including gateway
confirmation and the route that failed, when available. Enable **Keep an
eligible previous snapshot for undo** to restore a previous confirmed group
from the deployment page. Use **Turn off** in the plan settings to stop
automatic refreshes.

Choose Slack or email channels under **Notify if a production refresh fails**
to hear about failed or expired attempts. Each notification names the deployment,
includes the failure reason and any known failed path, and links to that attempt.
The release page offers **Retry refresh** while the deployment still serves all
production traffic and the saved route plan still applies. A retry covers the
same routes, follows the saved wake setting, and creates a new receipt.

### Refresh hot routes after a wake

Enable **Refresh hot routes after a wake** in the production cache plan.
After a successful production request wakes the app, Gregale checks the saved
public GET routes. It refills missing or nearly expired responses from that
same instance within its existing awake window. Fresh responses and active
published snapshots are left in place. Each wake gets one pass of up to five
seconds. After observing three cache-miss wakes on the current plan's hostname
and selected routes within 24 hours, Gregale checks the routes that triggered
the most wakes first. It uses the saved order when observations are sparse.

**Wakes → Cache activity** shows refreshed and skipped routes, extra origin
GETs, and wakes per 1,000 eligible GETs. It also counts each refilled response
once when a visitor receives it while it is still fresh. Monitor app-wide
awake time in **Wakes → What keeps it awake**.

Use **Pause after-wake refill** or **Resume after-wake refill** beside a
planned route in **Cache activity**. The production cache plan still includes
that route for release cutovers. Gregale shows how many completed refills
were used while fresh in the last seven days and suggests reviewing a pause
after at least 20 completed refills if 10% or fewer were used.

On a paused route, select **Compare pause impact** to compare extra origin
GETs and wakes per 1,000 eligible GETs across two 24-hour windows. Gregale
leaves out the hour of the pause and waits for a full window of telemetry on
both sides with at least 20 eligible GETs each. The comparison shows observed
changes in traffic and cache activity.

### Cache after a rollback

Traffic returns to the selected release as soon as it is ready. Gregale uses
that release's cache entries once each gateway switches traffic. If your
production refresh plan retains the previous snapshot, Gregale restores the
target release's verified responses when they are still fresh and the cache
rules and invalidation history allow it. Otherwise, Gregale refreshes the
selected routes in the background using your saved wake setting.

The rollback receipt shows **Restoring cache**, **Cache restored**, or the
progress of a refresh. When a gateway observes a fresh hit during the first
minute, the receipt shows how long after cutover it arrived.

### Check cache before promoting

When a production refresh plan is saved, open a ready release with no
assigned traffic and select **Check cache before promoting**. Gregale checks
the saved GET paths on an already-running instance of that candidate using
the production hostname. It reports when an instance is unavailable and
explains route failures such as a cookie, a private cache header, or a
response that exceeds the refresh limit.

The release page shows the advisory report alongside **Promote**. Each report
is tied to the deployment and saved plan. The check makes anonymous requests
and returns route verdicts and HTTP status codes. It leaves the live cache
untouched and uses only the running instance. If the plan changes, run the
check again.

If the check is waiting for a ready instance, select **Start candidate and
check**. Starting the candidate can use billable compute. Gregale starts the
selected release if needed, waits for it to be ready, and checks the same
saved routes. The release page shows startup and route checking separately.
If the start times out, use **Check again** to see whether the instance has
since become ready.

### Prepare cache for promotion

Once all saved routes pass the check, select **Prepare cache for promotion**.
Gregale captures fresh anonymous GET responses from that candidate and holds
them privately. Use **Promote** before the displayed expiry. After promotion,
each gateway can serve the group once it sees that exact deployment serving
all production traffic.

Each app can hold one preparation for up to two minutes, bounded by the
shortest freshness window in the group. A changed plan, a purge, or an expired
preparation falls back to the saved refresh plan. **Production cache refresh** shows when the responses
were prepared and how long gateway confirmation took after production cutover.

### Prepare cache and promote

Open **Promote** for a ready production release with no assigned traffic
and choose **Prepare cache and promote**. Gregale checks the release, captures
the saved GET routes from its running instance, and stages the group privately
on every serving gateway. The promotion dialog shows how many gateways are
ready. Each gateway can use its staged responses on the first eligible request
once its routing view sees that exact release take all production traffic.

If the preparation expires, changes, or misses the readiness deadline, traffic
stays in place. **Retry preparation** checks the routes again. **Promote with
regular refresh** discards any unused preparation and applies the saved
refresh plan after cutover. The existing release checks and serving-release
expectation apply to both choices.

**Production cache refresh** also shows the estimated fresh cache hit rate
and request-triggered app wakes for eligible GETs during the first minute
after cutover. This activity comes from gateway samples. Gregale shows when
there are insufficient samples to estimate it.

### Prepare cache for the final canary step

In the production cache plan, choose a policy under **Final canary step**.
Gregale checks the saved GET routes once the canary starts serving traffic.
Open the rollout’s **Early cache check** to see each route’s result. After
addressing an issue, choose **Rerun cache check**. These checks use an
already-running instance and leave the traffic split in place.

Near the end of the final canary stage, Gregale prepares the saved GET
routes from the running candidate and stages them privately. The rollout
shows **Cache ready until** when serving gateways confirm the batch.
Gregale checks approvals, health, freshness, and gateway readiness before
moving to 100% and publishing the responses with the traffic change. If
early preparation fails or the batch expires, Gregale tries a fresh
capture once the final checks pass and applies the saved policy if that
capture fails.

- **Prepare before 100% and hold the split if preparation fails** keeps
  the current canary split. Open **Review cache hold** to see the reason
  and choose a recovery action.
- **Prepare before 100% and continue if preparation fails** lets the
  canary reach 100% once the release gates pass. The ordinary production
  cache refresh settings apply.

Choose **Retry cache preparation** once you resolve the issue. Choose
**Continue with regular refresh** to use the saved refresh plan after this
release reaches 100%. This choice applies to the current release, and
Gregale keeps the split until the rollout checks pass.

Each selected Slack or email channel gets one alert for a hold that needs
action, with the traffic split and a link to the rollout. The timeline
records the hold, the recovery choice, and how the release reached 100%.
**Production cache refresh** shows first-minute cache activity after cutover.

### Schedule a release with prepared cache

After saving a production cache plan, choose **Schedule rollout** on a
zero-traffic release. Select **All traffic at once**, then turn on
**Prepare cache at cutover**. The schedule pins this deployment and the
saved plan version. Gregale tries to capture the saved routes from the
running candidate in the 30 seconds before the scheduled time. The schedule
shows how many serving gateways are ready and when the prepared responses
expire. At cutover, Gregale rechecks the release gates, response freshness,
and gateway readiness before giving the deployment traffic. If the early
preparation is unavailable or invalidated, Gregale tries a fresh capture
within the normal preparation window.

- **Hold release and notify** is the default. If preparation cannot finish,
  the release stays without traffic and Gregale alerts the schedule's selected
  channels.
- **Continue with regular refresh** allows the release to start if only cache
  preparation fails. The production cache refresh settings apply after cutover.

The schedule records the planned time, actual start, cache outcome, and any
observed wait for the candidate, cache preparation, or release checks. Moving or canceling a
schedule discards its unused preparation. If the saved plan changes, choose
**Use current saved cache plan** when moving the schedule to pin the new version.

Enable **Start the candidate before cutover** to let Gregale start the pinned
release if it is parked. This option is off by default. Starting a candidate
can incur compute usage. Gregale checks release gates before the start, and
a short idle timeout can move the attempt closer to the scheduled time.
For releases scheduled immediately, the start can run on the next check.

The schedule shows whether the candidate was already running, was started
for cache preparation, or could not become ready in time. A start failure
uses the selected cache preparation policy when the release is due.

### Wait for cache confirmation in CI

Run this step after publishing the matching content at the origin.

```sh
gregale edge cache refresh shop \
  --path /api/pricing --path /api/plans \
  --expect-release pricing-42 --retain-previous --wait 2m
```

Repeat `--path` for up to five exact GET routes. The CLI resolves the rules
for the app's Gregale hostname, or for the verified hostname you pass as
`--host`. If several eligible rules match, pass the chosen rule IDs using
`--rule` for the entire group. Use `--allow-wake` if the refresh may wake a
parked app.

The command waits two minutes by default and exits successfully when the
serving gateways confirm that receipt. A release mismatch reports the route
and both release IDs. Use `--wait 0` to return the accepted receipt
immediately. With `--json`, the output includes `id` and `rule_id`.

A wait timeout exits with status 124 and prints the receipt and the resume
command. Resume with the same receipt and rule IDs.

```sh
gregale edge cache refresh shop --rule "$RULE_ID" --receipt "$RECEIPT_ID"
```

Rerunning the same verified publish uses the same request key within the
API's idempotency window. To identify a separate attempt, provide a new
`--idempotency-key`. Use the same explicit key across retries of an
unverified publish.

### Verify the current cached release in CI

Run this against a confirmed receipt from a publish with `--expect-release`.
Use the `rule_id` and `id` from the refresh command's JSON output.

```sh
gregale edge cache verify shop --rule "$RULE_ID" --receipt "$RECEIPT_ID" --json
```

Gregale reads cache metadata for every route in the receipt across its serving
gateways. The check leaves a parked app asleep and reports the version each
gateway saw at check time. Both fresh and stale entries can match the version.

To also require at least 30 seconds of freshness on every gateway, add
`--min-fresh-for`.

```sh
gregale edge cache verify shop --rule "$RULE_ID" --receipt "$RECEIPT_ID" \
  --min-fresh-for 30s --json
```

The threshold is a positive duration. Gregale rounds it up to whole seconds
to match the gateway measurements. With a threshold, a matching copy that is
stale or has too little time left fails the freshness check. A fresh copy
with unknown remaining freshness yields an incomplete observation.

| Exit code | JSON status | Meaning |
| --- | --- | --- |
| 0 | `verified` | Every serving gateway reports the expected version for every route and meets any freshness threshold. |
| 10 | `mismatch` | At least one gateway reports a different version. |
| 11 | `incomplete` | The check lacks observations needed to verify every gateway. |
| 12 | `freshness_failed` | At least one matching copy is stale or falls below the freshness threshold. |

The JSON report includes the hostname, expected version, and available route
and gateway results. With a threshold, `min_fresh_for_seconds` records the
requirement and each gateway's `result.fresh_for_seconds` shows a conservative
estimate of remaining freshness at the end of the gateway checks.
Version mismatches take precedence over freshness failures, followed by
incomplete checks. The individual gateway
statuses are available even when outcomes differ. Command and API errors such
as expired credentials use the standard CLI diagnostics.

Use `--wait` to retry temporary gateway failures in CI. The time budget starts
after Gregale reads and validates the receipt.

```sh
gregale edge cache verify shop --rule "$RULE_ID" --receipt "$RECEIPT_ID" \
  --min-fresh-for 30s --wait 45s --json
```

Each retry checks every receipt route again. A confirmed version mismatch or
freshness failure returns immediately. An incomplete check retries only while
its remaining gaps are temporary gateway failures. The default `--wait 0`
runs one check.

When a gateway is removed or its address changes, checks for database-backed
public routing can remain incomplete until older routing snapshots expire. This
can take up to ten minutes after Gregale observes the change.
During a rolling upgrade, checks remain incomplete while any serving public
edge is unreachable or lacks inventory lease support. Ansible publishes the
probe targets from deployment inventory, including during node joins. APID
reads the current file for each check. Operators with additional ingress
edges can add their private control listeners to
`faas_cache_inspection_additional_edge_targets`. Hand-managed split deployments
set `FAAS_CACHE_INSPECTION_EDGE_TARGETS` to the complete list of serving public
edge control addresses, including the control-plane edge. Keep an edge in the
list until it has been removed from public ingress.

If the budget runs out, the command exits `11`. The JSON includes the number
of requests started in `attempts`, `timed_out: true`, and the most recent
gateway observations available. The retries use cache metadata and keep a
parked app asleep.

### Publish from an integration

For CMS or CI using the API, send a deployment-scoped Gregale token and an idempotency key.
Use the app slug and the opaque ID of the first cache rule. Add the other rule
IDs in `additional_rule_ids`. Omit this field to refresh a single route.

```sh
curl -X POST "https://gregale.dev/v1/apps/shop/edge-rules/$CACHE_RULE_ID/cache-refresh" \
  -H "Authorization: Bearer $GREGALE_TOKEN" \
  -H "Idempotency-Key: pricing-release-2026-11-26" \
  -H "Content-Type: application/json" \
  -d '{"host":"shop.example.com","allow_wake":false,"additional_rule_ids":["11111111111111111111111111111111"],"expected_release_id":"pricing-42"}'
```

Poll the same path with GET and `receipt_id` set to the returned ID. The
receipt progresses through `queued`, `waiting_for_app` if needed,
`refreshing` and `publishing`. An `active` receipt and `confirmed_at`
record when the gateways applied the replacement. A `failed` receipt
includes a reason and the failing path when available. A grouped receipt is
available from any of its selected rules. Omitting `receipt_id` reads the
latest receipt for that rule.

### Undo the last cache publish

When you enter an expected release ID, select **Keep the previous verified
release for undo**. Gregale keeps a snapshot if the preceding confirmed
release for the same hostname and exact set of rules is still eligible for
cache replay when you request the refresh.

After the new release is confirmed, its receipt shows the previous release,
its age and when undo expires. Select **Undo last cache publish** and confirm
the release to restore. Gregale applies all saved responses at each gateway
without waking the app and issues a new confirmation receipt. The restored
responses retain their original age and expire together within the shortest
freshness window of the selected rules.

Undo stays available for up to five minutes after confirmation, with a
hard limit of 15 minutes from the previous publish. A purge, an overlapping
publish or a change to a selected cache rule closes the undo window. Fix the
origin before the restored responses expire and normal cache fills resume.

For automation, send `"retain_previous": true` with `expected_release_id`.
An eligible confirmed receipt includes `undo`. To restore it, POST to the
same endpoint with an idempotency key and a body containing only
`{"undo_receipt_id":"<confirmed-publish-id>"}`. Poll the returned receipt ID
for confirmation. Its `restored_from_receipt_id` identifies the source snapshot.

## Purge entries

Purge an app completely:

```sh
gregale edge cache purge shop
```

Purge matching normalized paths:

```sh
gregale edge cache purge shop --path '/products/*'
```

For content shared across routes, the app can mark a cacheable origin response
with `Cache-Tag: product:42, collection-winter`. Gregale stores these tags as
invalidation metadata and removes the header from the client response. Purge
all entries carrying one tag within the app, regardless of path:

```sh
gregale edge cache purge shop --tag product:42
```

Tags are case-insensitive ASCII identifiers using letters, digits, `-`, `_`,
`.`, `:`, or `/`. A response may have up to 32 distinct tags, each at most 128
bytes, in at most 2 KiB of `Cache-Tag` header values. Invalid tags make the
response ineligible for caching. `--tag` and `--path` are mutually exclusive.
The purge request is asynchronous and durable. A successful command records
the request; gateways apply it from a replayable ledger, so a missed
notification does not strand stale entries. Check
`GET /v1/apps/{slug}/policy/status` and its `response_cache` component to see
whether every serving gateway has invalidated its local cache and optional
shared Redis tier. `active` means the purge was applied; `pending` means at
least one gateway is behind or its shared-cache invalidation failed.

Rule changes and deployments also invalidate affected app entries. Purges
apply to every cache tier.

## Where cached responses live

Cached responses are held in memory on Gregale's gateways and can be shared
between them. The cache is an optimization, not a source of truth: when an
entry is missing or the shared tier is unavailable, the request goes to your
app. Cached records expire at the later configured stale boundary. Refresh on
publish temporarily retains its validated response for gateway replay.

## Verify with a public pricing route

Use a dedicated test app with one public pricing route, no scheduled traffic,
and an idle timeout shorter than the combined fresh and revalidation windows.
Run the same anonymous request cadence for equal windows with the rule disabled,
enabled with standard background refresh, and enabled with refresh limited to
running instances. Keep the idle timeout and response body fixed.

- Inspect GET response headers. `X-Faas-Cache: hit` confirms a fresh hit.
  `X-Faas-Cache: stale-while-revalidate` and `Age` show that the gateway
  served a retained copy during the revalidation window.
- Count requests from the route's origin access log, including background
  refreshes. Use the **Wakes** tab or `gregale api route activity <app> --since <window>`
  to record billed GB-hours and app wakes over the same time range.
- Change the origin price. Run `gregale edge cache purge <app> --path /api/pricing`
  and wait for the response-cache component to be active in policy status.
  The next request should return the new price. Then check that a repeat
  request serves that price from the cache.
