# ADR 20261103113952 · Request analytics from per-minute rollups

- **Status:** accepted.
- **Date:** 2026-11-03
- **Amends:** ADR-127 (production debugger request telemetry), ADR
  20261026143210 (per-plan telemetry ingest caps)
- **Related:** ADR 20261027093220 (daily billing evidence)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

Customer request analytics (`GET /v1/apps/{slug}/analytics`, the timeseries,
the dashboard panel, `gregale metric requests`, the MCP analytics tools) read
`request_telemetry`. That table is ADR-127's capped, per-request debugger
store. Three properties make it the wrong source for traffic totals:

1. **Ingest caps cut the totals.** apid keeps at most
   `DebugTelemetryRequestsPerMinute` rows per account (Hobby 1,000, Pro
   10,000, Scale 50,000). The gateway's collapse key has 10 ms latency
   buckets, guest measurements, country, UA family, referrer, consumer, wake
   and node in it. In a measurement it stored 77–100% of requests as separate
   rows. So analytics undercounts above about 20 / 190 / 1,000 requests per
   second per account. The rows over the cap are dropped as `rate_limited`
   and are absent from every analytics number.
2. **Every read scans raw rows.** A 7-day window on a busy Pro app reads
   millions of rows within the 10 s analytics statement budget.
3. **Retention of raw rows is the debugger's retention.** It is the expensive
   store, and analytics inherits its cost.

## Decision

apid aggregates every request telemetry row it receives for a plan that keeps
telemetry into per-minute rollups, before the ingest cap is applied. The
rollups go to a Postgres table, and analytics reads use them for every window
they cover. Raw `request_telemetry` rows stay the debugger's evidence and keep
their cap.

### What a rollup row holds

`request_analytics_minutes` has one row per app, UTC minute, deployment,
dimension and HTTP status:

- `dimension_kind` is `route`, `country`, `referrer_host`, `ua_family` or
  `consumer_id`. A `route` row also carries the method. Other kinds carry an
  empty method.
- `dimension` is the value. For each app, minute and kind other than
  `route`, the aggregator keeps at most `RequestAnalyticsRollupDimensionsMax`
  distinct values per flush, and folds the rest into `__other__`. Routes
  are route templates, which the app's route table already bounds, so they
  are not folded.
- The measures are `requests`, `error_requests` (status ≥ 400),
  `cold_boots`, and `latency_hist`. `latency_hist` is a fixed histogram over
  `api.RequestAnalyticsLatencyBoundsMS`.

A percentile from the histogram is the upper bound of the bucket that holds
the rank. That is the same rule the raw queries use over the gateway's
latency representatives, with wider buckets: 10 ms wide up to 100 ms, and at
most 25% above the true value from 100 ms to 10 s. The overflow bucket above
60 s reports the minute's maximum latency. Analytics already documents its latencies as bucketed.

Guest execution, CPU and RSS, dependency spans, wake boot and per-deployment
cost stay on raw rows. They are sampled evidence, and the responses already
say so.

### Where rows are counted

The receiver adds the row to an in-memory aggregator after the plan lookup.
This is the plan's `DebugTelemetryEnabled` gate, so a Free app's rows are
still `not_retained` and never rolled up. The ingest cap is applied after the
aggregator. So `inserted` and `rate_limited` rows are both counted.

The aggregator flushes every `RequestAnalyticsRollupFlushInterval`
(10 s) and on shutdown. Each flush is a single additive
`INSERT … ON CONFLICT DO UPDATE` statement in chunks. Several apid replicas
add to the same rows safely.

A gateway replays a batch when it misses the response. The aggregator keeps
the event IDs of recent rows (`RequestAnalyticsRollupSeenEventsMax`; replays
arrive within seconds) and counts a replayed ID only once. A replay that
reaches a different apid replica, or one that arrives after an apid restart,
can count a row twice. A crash loses the unflushed 10 s. Both are bounded and
far smaller than today's loss above the cap. The design accepts them instead
of a durable per-row ledger, which would reintroduce the per-row write this
change removes.

### Reads

The analytics summary, its groups (route, status, country, referrer host, UA
family, consumer) and the hourly timeseries, grouped or not, read the
rollups in one query per answer (`RequestAnalyticsRollupGroups`). It sums the
measures and merges the histograms (`request_analytics_hist_sum`) per group,
keeps the top groups and folds the rest into `__other__`, as the raw queries
do. apid turns the merged histograms into percentiles. A minute counts when
it starts inside the window, so a window edge that is not on a minute moves
by less than a minute.

The sampled measures (cold request and wake boot p95, guest execution, CPU,
RSS) still come from raw rows. They are read for the same groups within
`RequestAnalyticsSampledMeasuresTimeout` (3 s). Past that they are left out,
and the counts and latencies are still answered. Dependency spans, the
per-deployment cost split and the route deployment observations stay on raw
rows. A grouped timeseries that filters by route but groups by a dimension
other than route or status also stays on raw rows, because only route rows
carry a route.

### Coverage

`request_analytics_rollup_coverage` stores, per app, the first minute the
rollups hold. Reads use the rollups only for windows that start at or after
that minute plus `RequestAnalyticsSettleLag`. Older windows fall back to raw
rows. The coverage minute never moves, and the row goes with the app. During a
rolling upgrade an old apid replica does not write rollups, so coverage starts
only after the first flush, and the settle lag covers the upgrade.

### Retention

meterd's request telemetry retention loop also sweeps rollups. It uses the
same plan ladder as raw rows (Hobby 3 d, Pro 7 d, Scale 14 d, Free 0, unknown
or deleted 1 d), so analytics windows and their clamp are unchanged. The
table is not partitioned. At one row per route, status and minute it is one
to three orders of magnitude smaller than the raw table, so a bounded batch
`DELETE` by `bucket_start` is enough. The sweep matches on `ctid`, which is
unique only because the table is not partitioned. If it is ever partitioned,
match `(tableoid, ctid)`, as the raw sweep does.

## Consequences

- Analytics totals stop depending on the ingest cap. The gateway's own losses
  (ring overwrite, exhausted retries) are still possible and still reported
  through `telemetry_complete` and `telemetry_gaps`.
- apid writes one rollup statement per flush, not one per request.
- Rollup percentiles are coarser than raw percentiles. The analytics guidance
  text says latencies are bucketed.
- A long window on a busy app no longer scans its raw rows for counts and
  latencies, so it stops failing on the analytics statement budget. The
  response shape is unchanged.

## Alternatives considered

- **Raise the ingest caps.** This keeps one Postgres row and one log event per
  request, which is the cost the caps exist to bound.
- **Aggregate in the gateway.** The minute collapse already exists behind a
  flag, but it keeps every debugger dimension in its key. Gateways also have
  no view across nodes, and the plan gate lives in apid.
- **Upsert rollups per row in the insert transaction.** Exact under replay,
  but five upserts per request is more write load than the raw insert.

## Amendment 1 (2026-11-04): hardening after the first review

A review of the shipped rollups found two faults in them and one in the
telemetry path they read from:

1. **One client could stop an apid's rollups.** The aggregator cut text
   dimensions at 512 bytes, through a multi-byte rune when a value was
   longer. A `Referer` host of 253 three-byte runes passes the gateway's
   normalization, so any client could send one. Postgres refused the whole
   flush (`invalid byte sequence for encoding "UTF8"`), the aggregator kept
   the rows for retry, and every later flush on that apid failed, for every
   app. Coverage was already recorded, so analytics under-reported silently.
   Now text is cut on a rune boundary (invalid UTF-8 and NUL removed), a
   flush that Postgres refuses for its data (SQLSTATE class 22 or 23) is split
   until the refused rows stand alone and those are dropped, and only other
   errors keep the rows for retry.
2. **Lost rollups were invisible.** apid now records each app minute whose
   rollups it lost (refused rows, or a full buffer) in
   `request_analytics_rollup_gaps`. Analytics answered from rollups report a
   window holding such a minute as incomplete with `telemetry_window_incomplete`.
   meterd sweeps markers after 15 days.
3. **The route deployment split mixed stores.** Each route's total came from
   the rollups but its per-deployment counts from the capped raw rows, so
   past the cap "other deployments" absorbed the missing requests and their
   compute cost. Both deployment splits now take their counts from the
   rollups (`RequestAnalyticsRollupRouteDeployments`) when rollups answer;
   commit, tag and CPU still come from raw rows.
4. **The busiest values were not the ones kept.** A flush kept the first 50
   values per app minute and kind, so a busy consumer that arrived late went
   to `__other__`. The buffer now holds up to 200 values and the flush keeps
   the 50 with the most requests.

The gateway publisher drained one 256-row batch per tick. Its wake hook
re-arms only when a drain leaves the recorder under half full, so once rows
arrived faster than one batch could ship, delivery fell to the 5 s ticker,
256 rows per 5 s. At 1.25 times ship capacity 6% of rows were delivered. A
tick now keeps draining while a full batch waits, bounded by one pass over
the ring.

## Amendment 2 (2026-11-05): an hourly tier, and sampled detail is best-effort

A review of long windows found three more problems.

1. **Long windows read too slowly.** A 7-day window of a busy app took 17 to
   28 s on rollups. Reads summed every minute row (10,080 buckets per group)
   through a PL/pgSQL histogram aggregate, inside a materialized CTE that
   also held the histograms for the top-groups pass. Three changes:
   - apid also adds every flush to `request_analytics_hours`, in the same
     transaction as `request_analytics_minutes`. It has the same columns and
     key at hour grain. Reads take the whole hours inside the window from it
     and the partial edge hours from minutes, so 14 days read 336 buckets per
     group instead of 20,160, and the answer is the same as minutes alone
     give.
   - `request_analytics_rollup_coverage.hours_covered_since` is the first
     minute the hourly tier holds. The tier is read only from the hour after
     that minute plus `RequestAnalyticsSettleLag`, so an app whose minutes
     predate the tier reads minutes until whole hours exist. A flush sets it
     the way it sets `covered_since`, so the first flush after the upgrade
     sets it for an existing app. During a rolling upgrade an old apid replica
     writes minutes but not hours. That is the same window as an old replica
     not writing rollups at all, which the coverage section above already
     accepts.
   - The histogram is summed with native `SUM` per bucket, and the CTEs are
     `NOT MATERIALIZED`. The top-groups pass ranks on requests without
     carrying histograms.
   meterd sweeps hourly rows on the same plan ladder, by `bucket_start`.
   On a local Postgres 16 holding 7 days of 80 route and status groups
   (806,400 minute rows), the 7-day route read took 32.5 s from minutes
   alone and 1.3 to 1.9 s with the hourly tier (15,760 rows read).
2. **Sampled measures went missing silently.** The raw read for CPU and the
   latency of sampled rows is bounded by
   `RequestAnalyticsSampledMeasuresTimeout`. Past it the measures were left
   out, and nothing in the response said so. The response now has
   `sampled_measures`: `included`, or `omitted` when any sampled-detail read
   failed or ran out of time. Counts, error rates and percentiles never
   depend on it.
3. **Raw deployment reads were fatal.** The per-deployment cost read and the
   per-route deployment read run on raw rows even when rollups answer. Either
   one failing failed the whole analytics response. Both are now
   best-effort. Beside rollups they share the sampled-measures time budget;
   on raw-row windows they run unbounded. A failure leaves out
   `deployment_costs` or the route deployment splits, logs a warning, and
   sets `sampled_measures` to `omitted`. A cancelled request still fails.

## Amendment 3 (2026-11-07): smaller rollups

A size review found the minute tier holding about 2.8 GB a day for one app
at 100 requests/s (689 bytes per row on Postgres 16, 2,840 rows a minute),
so about 20 GB at Pro's 7-day retention and 39 GB at Scale's 14 days: about
half the raw telemetry it was meant to replace. Two causes, both fixed:

1. **Dimension rows were split by status and deployment.** Every
   `country`, `referrer_host`, `ua_family` and `consumer_id` row carried the
   request's HTTP status and deployment in its key, as route rows do. No
   reader uses either for those kinds: `group_by=status` and the deployment
   splits read route rows only, and error counts are a column. apid now
   writes those rows with status `0` and the nil deployment, so a value is
   one row per minute. Route rows keep their method, status and deployment.
   Migration `20261107164340118` lets the status CHECK of both tiers accept
   `0` on non-route rows (added `NOT VALID`, validated, then the old CHECK
   dropped); the previous release writes rows it accepts and reads status on
   route rows only. Rows written before the upgrade age out with retention;
   readers merge old and new rows of a value as they already merge groups.
2. **The top-N fold was per flush, not per minute.** Each 10-second flush
   kept its own busiest `RequestAnalyticsRollupDimensionsMax` values, so a
   minute stored up to six different sets (about 180 consumers instead of
   50), and each minute row was upserted about six times. apid now writes a
   minute once, at the first flush after it closed
   `RequestAnalyticsRollupMinuteGrace` (30 s) ago, with one fold over the
   whole minute; rows of a minute that arrive later are added by the next
   flush. The grace covers gateways holding a minute until it closes, and
   the minute is still inside `RequestAnalyticsSettleLag`, which readers
   already report as arriving. A clean shutdown writes the open minutes too.
   An apid crash now loses up to about 100 s of rollups instead of 10 s;
   the debugger's raw rows are unaffected. The per-minute value buffer is
   `RequestAnalyticsRollupDimensionsBufferMax` (now 500), as a value costs
   one buffered row.

With the same traffic mix, a minute is now 358 rows written once (538 with a
canary's second deployment), against 2,840 rows from 6,952 upserts: about
8x less storage and 19x fewer row writes, in both tiers. The hourly tier is
derived from the same rows, so each hour row is now updated once a minute
instead of every flush.

Two more reductions follow in the same change:

3. **Minutes are kept 48 hours.** The hourly tier already answers every
   whole hour of a window, so minute rows matter only for a window's partial
   edge hours. meterd now sweeps minute rows past
   `RequestAnalyticsMinuteRetention` (48 h) on every plan, or sooner when the
   plan's telemetry retention is shorter; hour rows keep the plan ladder.
   An analytics window whose start or end lies past
   `RequestAnalyticsMinuteReadHorizon` (47 h, an hour of margin for the
   hourly sweep) is widened to whole UTC hours: its start moves back to the
   hour, or forward when that hour precedes the plan's retention, and its
   end moves forward to the next hour; ends inside the horizon stay as asked,
   so a recent window still ends now. The response's `from` and `until` show
   the window answered. Past the horizon the rollups answer only a start the
   hourly tier holds (on the hour, at or after its coverage); otherwise the
   read falls back to raw rows, as before coverage. For a 14-day Scale app
   at 100 requests/s, the minute tier drops from about 5 GB to about 0.7 GB.
   An apid of the previous release reading a long window during the rollout
   finds its first partial hour's minutes swept and under-counts that hour.
   A single cutoff for nearly every row also lets each sweep batch take the
   oldest rows off the bucket index, instead of walking past Scale rows that
   Pro and Hobby cutoffs leave behind.
4. **Integer histograms, expand step.** `latency_hist` is 45 `bigint`s,
   360 of a row's 689 bytes, but a bucket counts one app's requests in one
   minute or hour. Migration `20261107175452204` adds the nullable
   `latency_hist_int4 integer[]` to both tiers, makes `latency_hist`
   nullable, and requires a row to hold at least one of them. Readers add the
   two columns bucket by bucket, and this release's writer, adding to a row
   whose `latency_hist` is NULL, starts from zeros. The writer still writes
   `latency_hist`: a previous-release reader scans NULL histogram buckets as
   errors, so a release that wrote integers alone would fail its analytics
   reads during the rollout or after a rollback. The next release's writer
   fills `latency_hist_int4` alone and folds a row's bigint histogram into it
   when it updates the row (`request_analytics_hist_add_int4`); a later
   contract migration drops `latency_hist`. That saves about 26% of every
   rollup row.

## Amendment 4 (2026-11-09): coverage over quiet spans, and crash losses

1. **Coverage is backdated over spans with no traffic.** A tier's coverage
   starts at the app's first rollup minute, and a window starting before it
   fell back to raw rows. That included every window longer than a new
   app's age, and every window of an app idle when rollups started, though
   no raw rows existed before the coverage either: those reads were slow
   and capped by the debugger's ingest limit for nothing. Readers now ask
   whether the app has raw telemetry received in `[window start, coverage)`
   (`RequestTelemetryExistsBetween`, an index probe). When it has none, the
   tier's coverage reads as starting before the window, for the minute tier
   and the hourly tier alike, so the hourly tier answers the app's first
   hour whole. When raw rows exist there, the rollups miss traffic and raw
   rows answer, as before. The probe runs only for a window that starts
   before a tier's coverage.
2. **A crash's lost minutes are marked.** apid holds each minute until 30 s
   after it closes (amendment 3), so a crash or a kill lost up to about
   100 s of rollups with nothing recording it, and analytics under-counted
   those windows as complete. apid now keeps a marker file while its
   aggregator runs (`/var/lib/faas/apid-analytics-rollups.running`,
   `FAAS_ANALYTICS_ROLLUP_CRASH_MARKER`), touched at every successful flush
   and removed after a clean final flush. A start that finds it marks as
   lost (`request_analytics_rollup_gaps`) every app minute with raw
   telemetry from a minute, the grace and a flush interval before the
   marker's last touch until the start. apid writes raw rows as they arrive,
   and an app over its ingest cap still stores its first rows each minute,
   so the active apps are found. With more than one apid replica, a crash
   also marks the minutes the others answered, which errs toward
   "incomplete". A marker that cannot be written turns this off for the run.

## Amendment 5 (2026-11-09): the gateway counts its own requests

apid counted a request only when its raw telemetry row reached apid. A row
the gateway's 4096-row ring overwrote under a burst, or one dropped after
its retries while apid was slow or down, was lost to analytics as well as to
the debugger, and the minute was marked incomplete. Analytics counts are
cheap to keep exactly; raw rows are not.

1. **Counted at record time.** With `FAAS_REQUEST_ANALYTICS_GATEWAY_ROLLUPS=1`
   the gateway counts each request into a per-minute rollup as it records it,
   before the ring, with the aggregator apid uses (`pkg/requestanalytics`):
   the same route rows, folded kinds, top-50 fold and latency histogram. It
   buffers at most `RequestAnalyticsGatewayRollupRowsMax` rows; a request
   that does not fit is left for apid to count.
2. **`analytics_counted` on raw rows.** A raw row the gateway counted is
   shipped with `analytics_counted` set, and apid does not count it again.
   Raw rows still ship as before and the debugger's ingest cap still applies
   to them; only the counting moved.
3. **Batches applied once.** The gateway ships each minute 30 s after it
   closes (the grace of amendment 3), in batches of at most
   `RequestAnalyticsRollupBatchRowsMax` rows through
   `RequestTelemetry.AddRequestAnalyticsRollups`. Each batch carries a
   `batch_id`. apid claims it in `request_analytics_rollup_batches` in the
   same transaction as the rollup upserts, so a batch resent after a lost
   answer adds nothing. meterd deletes ledger rows after a day, far past any
   resend. apid leaves out the rows of apps whose plan keeps no telemetry,
   as its own counting does, and rejects rows that break the minute tier's
   contract.
4. **Failures.** A batch apid could not apply is resent with the same
   `batch_id` on later ticks. Past `RequestAnalyticsGatewayRollupBatchesMax`
   waiting batches, or when apid refuses a batch (`InvalidArgument`), the
   batch is given up and its requests are reported as lost per app in the
   gateway's coverage heartbeat, so the minutes read as incomplete. Requests
   in closed minutes not yet acknowledged are reported as pending, so apid
   does not call a minute complete before its rollup lands. The gateway
   ships every buffered minute in its bounded final flush.
5. **Rollout and rollback.** Deploy order puts apid first. A gateway counts
   nothing until apid answers an empty batch: an apid that predates the RPC,
   or one without rollups, answers `Unimplemented`, and the gateway asks
   again every `RequestAnalyticsGatewayRollupProbeInterval` while apid keeps
   counting raw rows. When apid starts answering `Unimplemented` later (a
   rollback), the gateway stops counting and discards its buffer without
   reporting a loss: the older apid ignores `analytics_counted` and counts
   those rows itself.
6. **What this does not fix.** A gateway crash loses its buffered minutes,
   up to about 90 s, where the raw ring held a few seconds; its last
   heartbeat reported them as pending. With apid replicas on mixed versions
   during an apid rollout, a row an older replica receives is counted there
   and in the gateway's batch. Gateway counting stays off by default until a
   production check compares its counts with apid's.

Metrics: `gateway_request_analytics_rollup_requests_total{outcome}`
(`shipped`, `lost`).

## Amendment 6 (2026-11-09): analytics completeness apart from raw delivery

Analytics judged a window complete with the raw coverage heartbeats route
removal reads: any raw row a gateway lost, or still held, marked the window
incomplete. With gateway counting (amendment 5) a lost raw row the gateway
had counted leaves the rollups whole, so analytics reported windows as
incomplete that were not. Amendment 5 also added the requests of every
closed but unsent rollup minute to the raw pending count, which would have
held raw completeness and route removal "pending" for 30 s of every minute;
that is removed.

1. **The gateway reports an analytics part.** Each heartbeat of a gateway
   with `FAAS_REQUEST_ANALYTICS_GATEWAY_ROLLUPS=1` carries whether it is
   counting, its cumulative analytics losses it cannot attribute to an app,
   and per app `analytics_dropped_count` and `analytics_pending_count`. An
   analytics loss is a rollup batch given up, or a lost raw row the gateway
   did not count (counting off, buffer full); a lost raw row it counted is
   a raw loss only. Analytics pending is rollups past their send time (a
   minute plus the 30 s grace) and not yet acknowledged, and raw rows the
   gateway did not count still waiting to ship. A batch given up no longer
   counts as a raw loss: its raw rows shipped.
2. **apid records it with the raw heartbeat**, in the same transaction
   (`record_request_analytics_coverage`): `request_analytics_node_coverage`
   keeps since when each node has counted without a break, restarting it on
   a reboot, a 30 s heartbeat gap, an unattributed analytics loss or counting
   turned off; `request_analytics_app_gaps` keeps each app's last analytics
   loss or late rollup, as `request_telemetry_app_gaps` does for raw rows.
   Counting reads as off on an apid without rollups. The raw tables and
   `route_removal_coverage_blockers` are unchanged.
3. **Analytics answered by rollups reads
   `request_analytics_completeness_blockers`.** Every active node must
   report, fresh, enabled, unsampled and caught up to the window's end, as
   before. A node whose latest heartbeat carried an analytics part showing it
   counting since before the window is then judged by its analytics gaps;
   any other node by raw delivery, exactly as before. Analytics answered by
   raw rows keeps raw completeness: there a lost raw row is a missing
   request.
4. **Rollout.** A heartbeat without the analytics part, from an older
   gateway, or recorded by an older apid, leaves the node judged by raw
   delivery. The migration only adds tables and functions.

## Amendment 7 (2026-12-23): releases no longer leave windows unknown

A release drains each node, stops its gateway after everything was delivered
and starts a new gateway, usually a minute or two later. That is longer than
the 30 s silence grace, so coverage starts afresh, and every analytics window
over a release read `telemetry_coverage_unknown` (prod 2026-12-23: any 24 h
window). Release cohorts already treat a recorded clean drain
(`request_analytics_clean_drains`) as time out of service.

1. **Analytics answered by rollups does the same.** Each node must prove
   coverage up to the delivery cutoff of a clean drain and again from its
   resume. A node resumes just before its new gateway's first heartbeat
   (about 2 s on prod), so coverage may begin up to 30 s after the resume,
   the grace a clean restart already gets, also when the window itself begins
   or ends in between. A stop without a recorded drain, or a later start,
   still reads unknown.
2. **The grace needs a clean start.** Coverage intervals record
   `clean_start`: the interval begins with a new boot whose predecessor
   stopped cleanly and which has lost nothing it cannot attribute to an app.
   Without it, a gateway that crashed seconds after the resume would be hidden
   by its successor. Intervals from before this amendment have no value and
   get no grace, so windows over earlier releases stay unknown. As with the
   restart grace, a gateway that dies before its first heartbeat reached apid
   leaves no trace.
3. **Analytics losses always count against rollups**, also where raw delivery
   is the proof. A counting gateway stops counting before its last heartbeat,
   so the period before a drain falls back to raw proof, which knows nothing
   of counts the gateway lost.
4. **Raw completeness and release cohorts are unchanged**, including their
   proof from the resume itself.
5. **Settled rollup markers are cleared while their proof exists.** A
   pending `request_analytics_rollup_windows` marker counts as settled when
   its own minute rolled up, but minutes are kept 48 h and markers for days,
   so a settled marker turned into `telemetry_window_incomplete` when its
   minute expired (prod: 29 of 29 stale markers sat in hours whose rollup
   equals the raw count). Retention now deletes settled markers. A marker
   whose minute never rolled up stays, and still reads incomplete.
6. **A late marker is never settled by its minute.** Markers record `late`:
   the minute was already written, or taken for writing, when the marker's
   first row arrived. Its minute row proves only the earlier rows, so an
   uncompleted late marker reads incomplete and retention keeps it. Markers
   from an older apid have no value: readers treat them as before and
   retention leaves them to expire.

## Amendment 8 (2026-12-29): one country or one API consumer

`GET /v1/apps/{slug}/analytics` and `/analytics/timeseries` accept `country`
or `consumer_id`. The answer comes from that value's own rows, with no new
rollup data:

1. **No crossing.** A row describes one dimension, so a country or a consumer
   cannot be combined with a route, a status, each other or another
   `group_by`. Such a request is refused. Answering "which routes does this
   country call" needs rows for the pair, which would multiply the stored
   rows, and is left for when customers ask for it.
2. **The folded rest is reported.** A minute keeps its 50 busiest values and
   folds the others (`__other__`), so a filtered count can be short.
   `unlisted_requests` is the window's folded count for that dimension: the
   answer is short by at most that many. `compare=previous` reports the
   previous window's own count beside its totals (`previous`), because either
   side of the change can be short.
3. **Rollups only**, as for the status filter: a window they do not cover is
   refused, because raw rows are capped per plan.
