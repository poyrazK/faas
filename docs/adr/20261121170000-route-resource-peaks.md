# ADR-20261121170000: Route resource peaks

- Status: Proposed (dark behind the `route_resource_peaks` platform flag;
  the owner decides which accounts to release it to)
- Date: 2026-11-21
- Related: ADR-127 (request telemetry), ADR-20261103113952 (analytics
  rollups), ADR-121 (workload OOM), ADR-958 (in-guest telemetry bridge)

## Context

An app runs at one size. In real apps most routes need little memory, but
one route (an export, a PDF render, an image resize) needs several times as
much, and the whole app is sized for it: 98% of requests could run at
256 MB while one `/export` keeps every instance at 1–2 GB. The fix is to move
that path to its own app (a `kind=route` edge rule to a larger app, or
`kind=async` when the client can wait) and size the main app down. Customers
cannot see which route it is.

Gregale has no per-request memory measurement for HTTP apps. Requests reach
the app over the network, not through a guest-side proxy, so nothing inside
the VM sees request boundaries. The only per-request resource numbers are
the function runners' `X-Faas-Guest-Peak-Rss-Mb`, which cover functions only
and measure the whole process. vmmd's per-VM `memory.current` is the
Firecracker process: guest memory, once touched, never comes back to the
host, so after warm-up it no longer shows peaks. Request telemetry rows are
minute buckets whose `instance_id` is dropped as soon as replicas mix, and
they are capped per account, so they cannot be joined to an instance's
memory either.

## Decision

Attribute peaks by correlation over instance-minutes, from two signals that
share the key (app, instance, minute):

1. **Resources, from the guest.** guest-init reads the app cgroup's
   `memory.current` and `cpu.stat` every second and sends a ten-second slot
   (start, peak and end memory, CPU used and the busiest second's rate, the
   cgroup limits, and how long ago the peak was) as guest event type `0x0C`.
   vmmd stamps each slot with its own clock (receive time minus the peak's
   age), so guest clock skew after a restore cannot move a peak, and folds
   slots into wall-clock minutes per instance. Closed minutes go to apid's
   new `SpansWriter.IngestInstanceResourceMinutes`, which checks the instance
   belongs to the calling node, and are kept in `instance_resource_minutes`.
2. **Routes, from the gateway.** For apps the flag releases, the gateway
   counts each finished request into every minute it was in flight on its
   instance (requests in the minute it ended, in-flight milliseconds in each,
   at most the last 15 minutes of a long stream, at most 64 routes per
   instance-minute before `__other__`), and sends closed minutes to the new
   `RequestTelemetry.AddInstanceRouteMinutes`. They are kept in
   `instance_route_minutes`.

`GET /v1/apps/{slug}/analytics/route-resources?since=24h` joins the two
(`pkg/routeresources.Analyze`). A minute is a memory peak when memory rose
above where the minute started by at least max(16 MB, 25% of the window's
largest rise): a rise, not a level, because page cache and garbage-collected
heaps keep memory high after the route that raised it. A CPU peak is a minute
whose busiest second reached 80% of the CPU limit. For every route the
response gives the share of attributed peaks it was in flight for, how
often it ran at all (`presence_share`), the peaks it was the only route for,
and the p95 peak and rise in minutes with and without it.
`mem_peak_p95_without_mb` approximates what the app would need without the
route. Rows that served requests with no samples (an older guest, a lost
frame) are counted in `route_minutes_without_resources` and left out of
every share.

Delivery is best-effort on both sides: a batch is sent once and dropped on
failure, never resent, so a lost answer never counts twice; buffers are
bounded and drops are counted (`gateway_instance_route_minutes_dropped_total`).
When apid answers that an app is not released, vmmd stops forwarding that
app for five minutes. meterd sweeps both tables after 14 days.

The `route_resource_peaks` platform flag (capability `route-resource-peaks`,
maturity `internal`) gates the gateway counting, apid's writes and the read
route. `FAAS_ROUTE_RESOURCE_PEAKS=0` stops a node's vmmd or gateway from
sending anything.

## Consequences

- Attribution is a correlation, not a measurement. A route present in every
  minute shares every peak; `presence_share` next to `high_memory_share` is
  what separates the heavy route from the busy one, and
  `sole_high_memory_minutes` is the strongest evidence. Peaks shorter than
  the one-second sample interval are missed.
- guest-init reads two cgroup files a second and opens one vsock stream per
  ten seconds while the app does any work (idle slots are not sent). Quiet-
  paused VMs send nothing.
- Old guests send no slots, so their apps show only
  `route_minutes_without_resources` until redeployed on a new base.
- Native acceptance (`TestRouteResourcePeaksMetal`, lane
  `route-resource-peaks-only`) passed on a nested-KVM host: `/grow` held all
  memory peaks at 25% presence. Its first run found that a single-process
  app's cgroup has no `memory.max`/`cpu.max` of its own; the guest now
  reports the VM's `MemTotal` and vCPUs as the limit in that case.

## Amendment 1 (2026-11-22): split suggestion

The read route adds `split` when one route holds at least 80% of at least
three attributed memory peaks while running in at most 30% of active
minutes, and the rest of the app would fit in less memory than it has now
(`pkg/routeresources.SuggestSplit`). Sizes add 25% headroom and round up to
64 MB:

- the route's app: the route's p95 peak;
- the main app: the median peak plus the p95 rise in minutes without the
  route. Not the p95 peak without it: apps keep the memory a route raised
  for minutes afterwards (the acceptance run's quiet minutes after `/grow`
  stayed at 272 MB), which would size the main app for the route it no
  longer serves.

`route_ram_over_plan` marks a route that needs more than the plan's largest
app. `gregale app scale <slug> --suggest` (hidden with the capability)
prints the split as four commands: deploy the same code under a second
name, size it, add the `kind=route` edge rule for the route's path glob,
then size the main app down. Nothing is applied for the customer; every
resize goes through `app scale --plan`.

## Amendment 2 (2026-11-26): apply the split; CPU splits

Owner decisions (2026-11-26): the split runs server-side; the route's app
inherits variables, secrets and bindings (bindings in a second slice, below);
CPU-heavy routes are split too.

### CPU splits

`SuggestSplit` keeps the memory rule first. When no route qualifies on
memory, a route that holds at least 80% of at least three CPU peaks while
running in at most 30% of active minutes is suggested as a CPU split
(`kind: "cpu"`). Billing is plan RAM per second (§4.7), so a CPU split
saves no money: it isolates the route so its bursts stop starving the
app's other routes. Both apps keep the current size; the route's app can be
resized later. `kind: "memory"` splits keep amendment 1's sizing.

### Applying a split

`POST /v1/apps/{slug}/route-splits` applies the suggestion the read route
returns. The body repeats the suggestion (kind, route, method, both sizes,
window); apid recomputes it over the same window and refuses with 409
`route_split_changed` when it no longer matches, so nobody applies a split
they did not see. One split per app is in flight at a time (409
`route_split_in_flight`, a partial unique index). Splitting takes the
strictest permission of what it does (owner or admin: it writes edge rules
and may delete the app it made).

The split is a durable row (`route_splits`, CHECKed phase) that apid's
`pkg/apid/routesplit` worker advances, every step fenced by a
compare-and-set on the phase so replicas and restarts are safe. A pass first
claims the row (`lease_until`, two minutes, released when the pass ends), so
two apid replicas never run one split's side effects at once. Every step
acts as the source app's resource account under a grant for the one app it
addresses, whoever asked. apid is the
only writer of apps, deployments and edge rules, and it acts through its
own create-app, scale, delete-app and edge-rule handlers in process (as the
dashboard does), so the route's app gets the same validation, quotas,
budget charge, audit and notifications as one a customer makes:

1. `creating`: the row reserves the target name, `<slug>-<last static path
   segment>` (a random five-character suffix when taken). apid creates a
   standalone app in the source's account and org, sized `route_ram_mb`
   (CPU splits: the source's RAM), and before seeding its deployment puts a
   deny-all `kind=ip` rule on each of its own hosts (its platform host and
   `<slug>--*` port-selector hosts), so it never answers except through the
   source. When its deployment is seeded it takes
   every runtime and security setting of the source (the environment
   promotion's settings set: egress allowlist and ports, auth, IP
   allowlist, rate limits, security policy, declared routes, CORS, start
   command), so the route runs under the rules it ran under before. It
   keeps its own RAM, scales to zero (no min instances) and gets no work
   policies or queue bindings.
2. `deploying`: in the same request apid creates one deployment of the
   source's live artifact (the environment branch's artifact copy: same
   image, rootfs layer, sidecar layers and overrides, no rebuild), reason
   `route-split:<id>`, and copies the source's default-scope variables and
   non-managed secret rows by ciphertext (secrets are sealed to the host
   identity, not to the app). Only the request workload is copied: never
   the release command, workflows, crons, workers, queue consumers, event
   subscriptions or schedules, which would run twice.
3. `rule_live`: once the deployment is live, the worker makes the block
   whole again (a transient failure is retried, a refusal rolls back), then
   adds a `kind=route` edge rule on
   each of the source's hosts (its platform host and verified app-wide
   custom domains) for the method and path glob, pointing at the target.
   The rules are named `route-split:<id>` so a retried pass reuses them and
   undo finds them.
4. `done`: a memory split sizes the source to `main_ram_mb` first.

A failure before the rules are live rolls back: the rules made so far go
first (so the path never routes to a deleted app), then the block and the
target app (deleting an app keeps its rules),
and the row ends `rolled_back` with the error. Once recorded, a split's
creation runs to the end even if the caller disconnects. The worker pages
through every in-flight split each pass, so waiting splits never hold
newer ones back, and two undo requests for one split never both act.
A deployment that is not live after 15 minutes, or a row left in
`creating` for 5 minutes, rolls back the same way. A rollback that cannot
delete the route's app within an hour ends `rolled_back` naming the app for
the customer to delete, so the source can be split again. After the rules
are live the split is serving: a transient resize failure (5xx, 429, 409)
is retried for 15 minutes, and a refusal or one that outlasts the window
ends `done` with a warning. Undo counts a 404 from deleting the route's app
as deleted only when the app is really gone.
`DELETE /v1/apps/{slug}/route-splits/{id}` undoes a finished split: the
source gets its previous size back first (it serves the route again once
the rules go), then the rules, the block and the target app are deleted. A failed step
leaves the split `done`, so undo can be retried.

The first slice splits standalone apps only. Apps in a project (their
workloads are source-managed) and previews are refused up front with
422 `route_split_unsupported` and what blocks them. (The first slice also
refused managed and service bindings; amendment 4 carries them.) So are
apps with a static egress IP
(unique to one app) and apps with app-wide (`@app`) edge rules. An
account that may not create `kind=ip` rules is refused before anything is
made. So is an app with an enabled rule whose path may overlap the split's
and that already decides where the request goes (`route`, `rewrite`,
`redirect`, `respond`, `async`; earlier splits' rules excepted), or a
`throttle` rule over it: throttle buckets are kept per serving app, so the
moved path would get a second allowance. Overlap is judged on the paths'
literal prefixes, which may refuse globs that never meet but never misses
ones that do.

The gateway serves a routed request as the route's app but keeps the
source's host. The source's host rules (deny, auth, IP, rate limit, WAF)
therefore still match the moved route, since both apps share an edge-rule
scope, and the target's host-specific block never does. App-wide rules
follow the serving app, so the source's `@app` rules would not run on the
moved route: such an app is refused, naming the rule, until its rules name
hosts. `cmd/gatewayd-internal` `TestRouteSplitRuleScope` pins these three
facts, and that the source's host jwt, limit, throttle, WAF and challenge
rules match a routed request; if the gateway starts applying a routed
source's `@app` rules, the refusal can go. Rules changed after a split is
done (a new `@app` rule on the source, a deleted block) are not watched
yet. (Amendment 3, 2026-11-26, replaces the first slice's refusal
of any edge rule.) Amendment 4 carries request-path bindings and still
never copies consumers.

`gregale app scale <slug> --suggest --apply-split` applies the suggestion it
read, `--split-status` lists the app's splits and `--undo-split <id>`
reverses one. (`--apply` already applies a saved scale plan.)

## Amendment 4 (2026-11-26): bindings

The owner chose that a split carries the app's bindings, so the moved route
reads the same database, bucket and services it did in the app.

**Own credentials, never copies.** Managed bindings are per app: a Postgres
binding is its own login with its own rotation and connection share, a
compute binding its own S3 key. Copying the app's secret would share one
credential between two apps, so rotating or deleting the app's binding
would break the route's app and its connections would go uncounted.
Instead, before the route's app gets its first deployment, apid gives it
its own binding like each of the app's default-scope bindings (the scope a
standalone app serves; other scopes stay with the app):

- **Postgres**: a binding on the same database with the same access mode
  and variable, through the binding service the API uses (same quotas,
  per-app binding cap, provider and audit). The app's binding is ready, so
  the database is, and the new login is issued inline; one that is not
  ready in that request fails the split, which rolls back.
- **Object storage**: a compute binding on the app's bucket held by the
  route's app, with the source binding's label, permission, variable
  prefix and key scope. This is the one new capability: until now a compute
  binding could only belong to the bucket's owner. A *borrowed* binding is
  one whose holder is another app of the bucket's account
  (`ObjectS3ComputeBindingCreateRequest.Borrowed`; the store locks the
  holder without the owner join, and still refuses another account's app).
  Only a split makes one; the bucket API still binds the owner alone, and
  its list and rotate routes stay the owner's. The S3 gateway resolves a
  key to its bucket, not to the holder, so it needs no change. A borrowed
  key is revoked with its bucket like every other key of it.

A binding still being set up or rotated (Postgres not `ready` or rotating;
a bucket key with a pending rotation) refuses the split with 409, so a copy
is never of a half state. Bindings of the app's other scopes are not
copied.

**Release before delete.** Every path that deletes the route's app
(rollback, undo, a failed apply) first deletes its Postgres bindings (apid
refuses to delete an app with live ones; a delete the provider has not
finished stays `deleting` and does not block) and revokes its borrowed
keys. A release that fails keeps the app and retries, so no credential
outlives its app. Deleting a route's app by hand is refused with 409
`app_has_borrowed_bucket_bindings` pointing at `--undo-split`: deleting it
alone would leave the route pointing at a deleted app.

**Service bindings** carry with the manifest, which the route's app already
takes from the app (its declared bindings, policy, transport and `uses:`
grants; each caller presents its own workload identity). What does not
carry is how *other* apps see it: an app whose `allowed_service_callers` or
`allowed_service_call_scopes` names the app would refuse the route's app,
which has its own name. A split never edits another app's security
settings, so it is refused with 422 naming those apps; the owner adds the
route's app to them or drops the list, then applies again.

Queue bindings, work policies and other consumers are still never copied.

## Amendment 5 (2026-11-27): rule changes after a split

Amendments 2–3 check the source app's edge rules when a split is applied.
Once it is, a later edit could undo what the split relies on without a
word: deleting or disabling its route rule sends the moved path back to an
app now sized for the rest, deleting the block exposes the route's app on
its own hostnames, an `@app` rule on the source does not run on the moved
path (the route's app serves it), and a route/rewrite/redirect/respond/async
or throttle rule over the moved path shadows the split or counts its
requests twice.

So while a split is live (any phase but `rolled_back` and `undone`), apid
refuses such a change with 409 `route_split_rule_conflict`, through every
customer rule write: the edge-rule API (create, update, delete) and the
manifest async routes. Refused:

- changing, disabling or deleting a rule a split made (name
  `route-split:<id>`); the problem names `--undo-split <id>`;
- naming a rule `route-split:…` (422 validation);
- an `@app` rule on the source app;
- an enabled route, rewrite, redirect, respond, async or throttle rule on
  the source whose path may overlap the moved path.

The split's own steps (block, route rule, rollback, undo) pass the same
handlers marked as the split, and skip the check. Attack mode's app-wide
challenge is not refused: under attack partial protection beats none, and
it ends on its own. A split made while the feature was on is guarded even
after the account loses the flag. Two writes racing a split's apply are not
serialized with it; the guard covers every change after the split row is
recorded.

## Amendment 6 (2026-11-28): the route's app serves only through the route

Amendment 3 blocks the route's app with ip rules on its platform host and
its `<slug>--*` port hosts. Edge rules match the request's exact host (plus
the serving app's `@app` rules), so every other name the app has still
reached it: the `deploy-<N>-<slug>` URL each live deployment gets, a
deployment alias, a tenant-surface hostname, a custom domain added later.

So the split now marks the route's app: `apps.route_of_app_id` names its
source app, set before the app's first deployment (and on every pass that
checks the block). gatewayd-internal refuses, 404 "Not served here", any
request to a marked app that its source's route rule did not send, on any
host, fork requests included. The platform's authorized deployment smoke
and route probes still reach it, so the route's app can go live and be
probed. The column change notifies `app_changed` so gateways drop their
cached app.

The ip-rule block stays: a gateway released before this amendment ignores
the mark, and the deploy order is data, apid, then edge. Undo and rollback
delete the app, so nothing clears the mark. Splits made before this
amendment are not backfilled (none were live on prod when it shipped). Raw
TCP/UDP ports and service-to-service calls by service name are outside the
HTTP gateway path and are not covered.

## Amendment 7 (2026-12-15): raw ports and service calls

Amendment 6 left two ways to the route's app: a public raw TCP or UDP port,
and a call from another app by service name or service address. Both now
see the mark:

- **Public TCP and UDP.** `ingressroute.CheckApp`, the public access gate
  every raw session passes (tcpd and udpd, on each target resolution),
  refuses a marked app. apid refuses creating a TCP or UDP listener on it
  with 409 `route_split_route_app`, so the customer learns why instead of
  getting a port that never answers. The gate, not the refusal, is the
  enforcement: the split marks the app only after creating it, and a
  listener made in between, or by an apid older than this amendment, stays
  closed.
- **Service calls.** gatewayd-internal's service resolvers treat a marked
  app as no service: the name resolver behind HTTP service calls, service
  DNS and the pinned service policy (global names, project aliases, PR
  preview siblings, scenario test members, preview-set peers), the GitOps
  and project binding resolver (the binding is denied, as for a deleted
  target), and the service TCP address resolver. That holds for the source
  app too: it reaches its route only through its own route rule, like any
  client.

The route rule itself resolves its target by slug in the edge backend, not
through these resolvers, so routed requests are unaffected. Outbound calls
from the route's app (its copied bindings) are unaffected.

## Amendment 8 (2026-12-17): beta on Hobby, Pro and Scale

Route resource peaks and route splits move from internal to **beta** on the
Hobby, Pro and Scale plans (owner decision, 2026-12-17). Free stays out: a
split creates a second app, which the Free plan's one-app limit cannot hold.

- **Catalog.** `route-resource-peaks` becomes `beta` with plans hobby, pro
  and scale, and its docs move from this ADR to the customer page
  `docs/route-splits.md`, published at `/docs/route-splits`. Its routes join
  the public API description and the generated SDKs.
- **Flag.** `route_resource_peaks` stays the one switch. After the release
  carrying this amendment, an operator adds a plan rule for hobby, pro and
  scale (`gregalectl flags`), confirmed by the owner at the time. The flag's
  default stays off, so Free and any plan added later stay out until chosen.
- **Recording volume.** With the flag on, every running instance of an
  included app writes one resource row per minute, and the gateway one row per
  route it served in that minute, at most
  `api.RouteResourceRoutesPerInstanceMinuteMax` (64) before the rest fold into
  `__other__`. Rows go in batches of at most 500, a node holds at most 20,000
  pending rows and drops the rest (logged), and meterd sweeps rows older than
  14 days. The write cost grows with running instance-minutes, not requests.
  Before the plan rule, the owner checks prod write capacity against the
  current running instance-minutes; the rule can be removed at any time,
  which stops recording on the next flag read.
- **Evidence.** The prod journey `TestRouteSplit` (tests/journeys) passed
  9/9 on 2026-12-15 against rc.406: peaks seen, the heavy route suggested,
  the split applied, the route served by the route's app and not directly,
  the other paths kept, the split undone and the route's app deleted.
  Amendment 7's blocks (raw ports, service calls) are covered by unit tests
  and ship in the same or a later release.

## Amendment 9 (2026-12-22): peaks that start before the first sample; undo waits for the size

Two faults seen on production with an app whose `/report` route holds about
600 MB for 20 seconds.

### Where a minute's memory starts

Four runs of the route counted as one peak, so no split was suggested. A
quiet-paused guest closes the slot it paused in when a request resumes it.
That slot's peak is from before the pause, so it belongs to an earlier
minute, and the next slot's first sample can already have the request's
memory in it. The minute then starts high and shows no rise.

`Analyze` now starts a minute from the lower of its own first sample and the
last sample of the same instance's previous minute, when that is at most 15
minutes old (`RouteResourceSlotPeakAgeMax`, the longest pause a slot spans).
A guest sends no slots while paused or idle, so its memory is where the last
one left it. Nothing stored changes, so minutes already recorded are read the
new way too.

After a counted peak the earlier minute is not used again until memory has
come down from its top by the counting rise. A climb over a minute boundary
is one peak, and an app that keeps its memory is not a new peak every minute.
An instance's first recorded minute has no earlier one, so a request that
boots or restores an instance can still go uncounted. If a batch of minutes
is lost while memory rises, the rise is counted in the next recorded minute.

### Undo replaces the app's instances before the route moves back

A resize applies to instances that start after it. Undo resized the app and
removed the route rules within a second, so the route went to an instance
still running at the split's smaller size and failed there.

Undo now resizes the app, then checks its live instances. With none smaller
than the size it gets back (draining ones take no new requests), it finishes
in the request as before. Otherwise it records `route_splits.undo_requested_at`
and queues the rolling refresh behind `POST /v1/apps/{slug}/restart?fresh=true`:
schedd, the only writer of `instances`, boots replacements at the current size
before it drains the old ones. The split worker removes the rules and deletes
the route's app once no smaller instance is left, so the route's app serves
the route until then. The worker asks for no second refresh while one is
queued or running.

The split stays in phase `done` with `undo_requested_at` in the response,
instead of a new phase, because released SDKs refuse phases they do not know.
A repeated undo returns the same split, and a new split of the app is refused
with `route_split_in_flight` meanwhile. An undo not finished after 15 minutes
(`RouteSplitUndoTimeout`, for example because replacements do not start) is
dropped with a warning: the app has its earlier size, the route stays on its
own app, and undo can be asked for again.

A CPU split never resized the app, so its undo does not wait. Any other
scale-up still applies only to instances started after it.
