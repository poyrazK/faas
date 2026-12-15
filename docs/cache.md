# Declarative response caching

Serve public API reads without waking your app (beta). Your pricing page can
fetch `/api/pricing` from Gregale's gateway while your app is parked. A cache
rule selects a public `GET` or `HEAD` route and sets how long each response
stays fresh. Purge the cached response when prices change.

## Guides

- [Cache a public API route at the edge](cache-create-rule.md)
- [Serve cached responses without waking a parked app](cache-keep-app-parked.md)
- [Inspect the cache without waking your app](cache-inspect-without-waking.md)
- [Refresh cached routes after you publish content](cache-refresh-on-publish.md)
- [Refresh and verify the cache from CI](cache-ci.md)
- [Refresh the cache after a production deploy or rollback](cache-after-deploy.md)
- [Prepare the cache before you promote a release](cache-before-promote.md)
- [Purge cached responses](cache-purge.md)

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
glob `/products/*`. `GET` and `HEAD` are supported. The lower-level
`gregale edge rule create --kind cache` takes the same settings as
`--cache-max-age-seconds`, `--cache-stale-while-revalidate-seconds`,
`--cache-stale-if-error-seconds` and `--cache-vary-on`.

This makes a successful public response fresh for 30 seconds. For the next 60
seconds, Gregale may return the stale response immediately and refresh that
exact key in the background. By default, that refresh can wake a parked app.
If the origin fails, the response remains eligible for stale-on-error for up
to 300 seconds after freshness expires.

### Test a cache rule

In your app's **Edge rules** tab, **Test this URL** beside an enabled cache
rule sends one anonymous request through the gateway and shows the status and
the rule's cache decision; a miss can wake the app. **Inspect cache without
waking** reports **Fresh**, **Stale**, **Missing** or **Unavailable** for a
public GET URL from cache metadata and keeps the app parked.

### Save a cache check

**Save this check** keeps the rule, hostname and exact URL of an inspection,
up to ten per app, under **Wakes → Cache activity → Saved cache checks**.
**Run check** inspects it again, and **Check all serving gateways** compares
every gateway. Running a saved check needs permission to configure the app;
an API key needs `deploy:write` or `admin`.

### Verify a cached content version

**Edit expected content version** on a saved check compares each cached copy's
`X-Content-Version` header with a version such as `pricing-42`. Copies match,
differ or show **Version unknown**.

### Keep the app parked during refresh

The **Wakes** tab's **What keeps it awake** panel offers **Review cache rule**
for routes the Route Advisor has drafted. **Refresh only while the app is
running** stops background refreshes from waking the app:

```sh
gregale edge cache GET /api/pricing for 30s \
  --stale-while-revalidate 2m \
  --stale-if-error 0s \
  --refresh-only-when-awake
```

While the deployment is parked, the gateway serves the stored copy until its
lifetime ends; a miss, expiry or purge lets the next request wake the app.

Cache keys distinguish the app, deployment cohort, rule, HTTP method, hostname,
path escaping, original query string and configured `vary_on` header values.
Query order is preserved, and the allowed vary headers are `Accept-Language`
and `Accept-Encoding`. Rule matching and path purges use decoded paths.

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

**Wakes → Cache activity** shows the last 24 hours for each rule: edge
responses, origin requests, refresh wakes and the top bypass reason. Counts
come from sampled gateway counters. **Compare awake time** compares app-wide
billed GB-hours before and after enabling a rule, and **Purge this path**
purges a rule that matches one exact path.

### Alert when cache refreshes wake the app

**Create wake alert** on a rule starts at three refresh wakes in one hour and
counts only wakes caused by background cache refreshes.

### Compare wakes after changing refresh settings

**Compare refresh settings** shows refresh wakes, request wakes and eligible
GET volume in the 24 hours before and after switching **Refresh only while
the app is running**.

### See why requests woke the app

**Why requests woke the app** breaks request wakes down into **Expired copy**,
**No usable copy found**, **Cache store unavailable** and **Unknown**.

## Refresh on publish

**Wakes → Cache activity → Refresh on publish** replaces up to five exact
public GET paths on one hostname together, once every replacement is ready.
Gregale accepts a complete, cacheable HTTP 200 response of up to 128 KiB, and
the previous copies keep their expiry until then. The refresh waits up to 15
minutes for a running instance unless you select **Allow this refresh to wake
a parked app**. An **Expected release ID** (`expected_release_id` in the API)
requires each route's `X-Content-Version` header to match.

### Recheck a cached release

**Recheck cached release** on a confirmed, verified receipt shows which
gateways hold the expected version, and **Recheck all published routes**
checks every route of a group.

### Save a published route as a cache check

**Save route as a cache check** copies a verified receipt's hostname, route,
rule and version into the saved cache checks.

### Refresh after production deploy

**Refresh after deploy** in **Cache activity** saves one production hostname
and up to five cache rules, refreshed after every full production cutover from
the promoted deployment. **Allow a wake** lets it start that deployment, and
the deployment page shows **Production cache refresh** with **Retry refresh**.

### Refresh hot routes after a wake

**Refresh hot routes after a wake** refills missing or nearly expired saved
routes from the instance a production request just woke, in one pass of up to
five seconds.

### Cache after a rollback

A rollback uses the target release's cache entries once each gateway switches.
With a retained snapshot, Gregale restores its verified responses when they
are still fresh; otherwise it refreshes the saved routes in the background.

### Check cache before promoting

**Check cache before promoting** requests the saved routes from a running
instance of a ready release with no traffic, without touching the live cache.
**Start candidate and check** starts it first, which can use billable compute.

### Prepare cache for promotion

**Prepare cache for promotion** captures fresh responses from the candidate
for up to two minutes; each gateway serves them once that exact deployment
takes all production traffic.

### Prepare cache and promote

**Prepare cache and promote** in the **Promote** dialog checks, captures and
stages the routes on every serving gateway before the cutover.

### Prepare cache for the final canary step

A **Final canary step** policy stages responses before the canary moves to
100% and either holds the split or continues if preparation fails.

### Schedule a release with prepared cache

**Prepare cache at cutover** on a scheduled all-at-once rollout captures the
routes in the 30 seconds before the scheduled time; **Hold release and
notify** is the default when preparation fails.

### Wait for cache confirmation in CI

```sh
gregale edge cache refresh shop \
  --path /api/pricing --path /api/plans \
  --expect-release pricing-42 --retain-previous --wait 2m
```

The command exits successfully when the serving gateways confirm the receipt,
and with status 124 when the wait times out.

### Verify the current cached release in CI

```sh
gregale edge cache verify shop --rule "$RULE_ID" --receipt "$RECEIPT_ID" --json
```

It exits 0 for `verified`, 10 for `mismatch`, 11 for `incomplete` and 12 for
`freshness_failed`, reading cache metadata so a parked app stays asleep.

### Publish from an integration

`POST /v1/apps/{slug}/edge-rules/{rule}/cache-refresh` with a
deployment-scoped token and an idempotency key starts a refresh; poll the same
path with GET and `receipt_id`.

### Undo the last cache publish

**Keep the previous verified release for undo** (`"retain_previous": true`)
keeps a snapshot, and **Undo last cache publish** restores it without waking
the app for up to five minutes after confirmation.

## Purge entries

Purge an app completely:

```sh
gregale edge cache purge shop
```

Purge matching normalized paths:

```sh
gregale edge cache purge shop --path '/products/*'
```

`gregale edge cache purge shop --tag product:42` purges every entry whose
response carried that `Cache-Tag`. The purge is asynchronous and durable;
`GET /v1/apps/{slug}/policy/status` shows its `response_cache` component as
`active` once every serving gateway has applied it. Rule changes and
deployments also invalidate affected app entries. Purges apply to every cache
tier.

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
