# ADR: Data API change hooks

Date: 2026-10-22
Status: Accepted
Related: [ADR-650](650-schema-generated-data-api.md), [ADR-929](929-application-scoped-producer-key-publication.md), [ADR-432](432-event-workflow-starts.md), [ADR 20261021101510](20261021101510-data-api-file-storage.md), [ADR 20261019102108](20261019102108-data-api-usage-and-owner-caps.md)

## Context

A Data API turns tables into REST endpoints, but an application usually has to
do something when its data changes: send a welcome email when a user row is
inserted, charge a card when an order is paid, refresh a search index. Today
the owner must poll, write an outbox by hand (the `data-api-outbox` example) or
call another service from a SQL function.

Gregale already delivers events well. The internal event router accepts
app-scoped events with producer-key deduplication (ADR-929), and delivers them
to `event_triggers` subscriptions and workflow event starts (ADR-432) with
retries, replay, ordering diagnostics and delivery inspection. What is missing
is a safe way to turn committed row changes into those events.

Constraints that shaped the design:

- **The serving login is restricted.** A Data API's `data_api` login may hold
  table privileges only in the exposed schema, may not execute SECURITY
  DEFINER functions there, and is replaced on every credential rotation.
  Anything the relay needs must reach a new login without per-login grants.
- **Neon scales to zero.** A logical replication connection keeps a compute
  awake, and a replication slot needs a role the Data API does not have.
- **Data APIs park.** A runtime only runs while it serves traffic.

## Decision

### Capture: a transactional outbox filled by an owner trigger

`gregale data-api hooks sql` prints a migration that the owner applies with
the existing migration binding:

- **`<schema>.gregale_change_events`** in the first exposed schema records one
  row per change: relation, operation, primary key, old and new rows (as
  JSONB), changed column names, transaction ID, capture time and relay state.
- **`gregale_hooks.capture()`**, a SECURITY DEFINER row trigger function in a
  private schema owned by the schema owner, writes those rows inside the
  writing transaction. EXECUTE is revoked from PUBLIC; PostgreSQL does not
  check EXECUTE or schema USAGE when a trigger fires, so writes by the
  restricted login still record changes. A rolled-back write records nothing.
- **`gregale_hooks.enable(relation, payload, exclude)`** adds the
  `gregale_change_hook` trigger to a table with a primary key. `payload` is
  `row` (old and new rows) or `keys` (primary key and changed column names
  only); `exclude` drops columns such as password hashes from events.
  `disable(relation)` removes it. Updates that change no included column emit
  nothing.
- **`SET LOCAL gregale_hooks.skip = 'on'`** suppresses capture for one
  transaction, for backfills.
- **`gregale_hooks.retry_failed()`** and **`discard_failed()`** let the owner
  handle events the platform rejected.

### Isolation: the gateway-owned `hooks` access kind

The outbox lives in the exposed schema so the Data API login reaches it
through the existing default privileges, including after rotation. Row-level
security admits only requests whose claims carry `gregale_access = 'hooks'`.
The gateway already overwrites `gregale_access` on every request
(`user`, `anonymous`, `server`); it never stamps `hooks`, so clients, server
keys and live reads see no rows. In addition:

- the gateway answers 404 for the table's REST path, removes it from OpenAPI,
  and type generation and the serving fingerprint skip it;
- the relay functions `gregale_change_claim` and `gregale_change_settle` are
  SECURITY INVOKER, carry no `@gregale:rpc` marker (so the gateway never routes
  them) and refuse any caller without the `hooks` claim.

### Relay: inside the Data API runtime

When `DATA_API_CHANGE_EVENTS_URL` is set, the runtime runs a relay:

- **Engine use.** The relay calls PostgREST over loopback with an internal
  token, like file storage. It takes an admission slot only when one is free
  and never queues ahead of requests; it waits briefly for a slot only to
  settle work it has already published.
- **One relay at a time, in order.** `gregale_change_claim` serializes on a
  transaction advisory lock and refuses to claim while another relay holds an
  unexpired lease (60 seconds), so one instance publishes at a time, in outbox
  order. A crashed relay's lease expires and another instance takes over.
- **Head-of-line retries.** The relay stops a batch at the first retryable
  failure and backs off; later rows wait. A row's changes are captured in
  commit order (a later writer waits on the row lock), so each row's events
  are published in commit order. Permanent rejections become failed rows and
  do not block others. Published rows are deleted.
- **Triggers.** A successful write through the API (REST, RPC or storage)
  wakes the relay; otherwise it polls with backoff from 1 to 30 seconds while
  the instance runs. Changes made outside the API are published the next time
  the Data API runs.
- **Restores.** A snapshot restore, seen as the wall clock jumping against
  the monotonic clock, gives the relay a new identity so restored copies never
  share a lease.

### Publication: a private runtime route onto ADR-929

`POST /v1/runtime/data-api/events` accepts at most 100 events and 1 MiB from a
`gregale:data-api:events` workload token of a live instance of an active app.
Each event becomes an app-scoped producer-key publication: source
`app.<app UUID>`, key `data-api.change.<outbox event UUID>`. Retries of the
same row therefore deduplicate while the acceptance receipt is retained, and
the relay is at-least-once. The route stops at the first retryable failure and
reports the rest as retryable rejections (`event_publish_not_attempted`),
matching the relay's ordering; the batch result vocabulary is unchanged.

The route grants no authority beyond the calling app's own event namespace,
which its owner can already publish to (ADR-929). It does not require the app
to be a Data API.

### Event shape

- `type`: `<schema>.<table>.inserted|updated|deleted`, so subscriptions can
  match one table (`api.orders.*`), one operation (`*.inserted`) or all.
- `time`: capture time.
- `data`: `schema`, `table`, `op`, `key` (primary key columns), `new`, `old`,
  `changed` (updates), `sequence` (outbox ID) and `txid`. The trigger leaves
  out rows over 64 KiB together, and the relay drops `new` and `old` when
  `data` would still exceed 64 KiB; either way `truncated` is true and
  consumers read the row by key. This also bounds the outbox and each claim.

### Consumers and CLI

Consumers use existing `event_triggers` and workflow event triggers on source
`app.<UUID>`. `gregale data-api hooks enable|status|disable NAME` stores or
removes the setting, requests a fresh restart and prints the source with a
subscription example.

## Consequences

- Delivery is at-least-once with per-row commit order; consumers must
  deduplicate side effects (event IDs are stable).
- Hooked writes cost one extra row insert in the same transaction. Each event
  counts toward the account's event quotas and storage like any publication.
- While events are pending or the instance is resident, the relay polls the
  database, which can keep a scale-to-zero compute awake until the instance
  parks (its idle timeout).
- Retrying failed events republishes them after newer events of the same row.
- Pending and failed counts are visible only in the outbox table for now;
  reporting them to the dashboard is a follow-up. (Amendment 1 reports them
  to the platform.)

## Rejected alternatives

- **Webhooks from SQL (`pg_net`).** At-most-once, no retries or replay, and
  outbound HTTP from the database bypasses Gregale's delivery controls.
- **Logical replication through livequeryd.** Captures every writer without
  triggers, but needs a replication role per database, keeps Neon computes
  awake, and makes durable slot positions a platform responsibility.
- **A private schema with per-login grants.** Grants would have to follow each
  credential rotation, as SQL deadline enrollment (ADR-1735) does; the
  exposed-schema table with a gateway-owned claim needs none.
- **A separate relay app.** Costs an app per Data API and a broader binding.
- **Account API keys stored as app secrets.** Long-lived, MFA-exempt
  credentials inside a workload; the workload identity is short-lived and
  bound to the app.

## Amendment 1 (2026-11-03): delivery status, drain schedules, runtime report availability

**Context.** Three gaps showed up once hooks merged. Owners could not see
delivery: waiting and rejected changes lived only in the outbox table, which
only the relay may read. Changes written while the Data API was parked (by
other apps, migrations or SQL jobs) waited for the next request to wake it,
which can take hours. And an installation without workload identity
(ADR-1141) accepted `hooks enable` while every publication failed silently.

**Decision.**

- *Delivery reports.* After a cycle the relay reads two counts from the
  outbox through loopback PostgREST, under the same `hooks` claim: waiting
  changes with the oldest `captured_at`, and rejected changes with the latest
  `failure_code`. The head's `available_at` in the future means publications
  keep failing (`publishing: retrying`). It sends `{version, pending, failed,
  oldest_pending_at, last_published_at, last_failure_code, publishing}` to
  the private `POST /v1/runtime/data-api/change-status` under its
  `gregale:data-api:events` identity. It reports at start and after a
  restore, when publications start or stop failing, when changes are
  rejected, when delivery changed (at most once a minute) and every ten
  minutes while awake. The report never carries change data. apid keeps the
  latest report per app in `data_api_change_hook_reports` (counts and codes
  only, deleted with the app). A platform answering 404 (an older release) is
  not asked again until the runtime restarts.
- *Owner status.* `GET /v1/apps/{slug}/data-api/status` answers without
  waking the API. It returns the runtime version the control plane serves
  (so `data-api health` no longer downloads the runtime archive),
  `runtime_reports: available|unavailable` (whether this installation has
  workload trust), and the last delivery report. `gregale data-api hooks
  status` prints them.
- *Drain schedules.* `gregale data-api hooks enable NAME --drain-every 5m`
  creates one platform cron on the app that POSTs
  `/__gregale/hooks/drain`. The runtime answers that path only when the
  request carries `x-faas-cron: true`, which only platform-dispatched
  invocations can carry because the gateway strips inbound `x-faas-*`
  headers. A drain kicks the relay, waits up to 25 s until it has nothing
  more to do (amended 2026-12-07 from 45 s: a path cron sets no timeout and
  runs under the runner's 30 s default, ADR-1150, so a 45 s wait was cut
  off and recorded as a failed run), reports delivery and answers with the counts: 200, or 503 while
  publications are failing, so the cron's run history shows it. Accepted
  intervals are minutes that divide an hour, hours that divide a day, or
  24h. The cron counts against the plan's cron limits (none on Free), and
  each run is billed app time. `--drain-every off` and `hooks disable` remove
  it.
- *Runtime report availability.* `hooks enable` warns when the installation
  accepts no runtime reports: changes keep waiting in the outbox and publish
  once workload identity is configured.

**Consequences.** Delivery is visible within a minute while the API is awake
and stays readable while it is parked. Bounded delivery latency for other
writers costs the owner one wake per interval. Without a drain schedule,
changes from other writers still wait for the next request, as before.

**Rejected.** A platform poller reading customer databases (it would hold
customer credentials outside the Data API and wake Neon computes). LISTEN/
NOTIFY from the database (it cannot wake a parked VM). Waking on every
recorded change (needs a database-to-platform channel, the same problem).

## Amendment 2 (2026-11-05): production only, a backlog bound, refusals before storing

**Production only, finally.** Publication and delivery reports already took
only production workloads, but refused a stage with the same `401` as a bad
token, so its relay retried forever. A valid token from a non-production
workload now gets `403 workload_not_production`. The relay returns its claim
untouched and stops; writes no longer wake it, delivery reports stop, and a
drain request answers `409 data_api_change_hooks_not_production`.

**A backlog bound.** When nothing publishes (a stage, an installation without
workload identity) or publishing keeps failing, the trigger kept recording
every write, growing `gregale_change_events` until it filled the customer's
database. `capture()` now records nothing while
`DataAPIChangeHooksBacklogMax` (100,000) changes wait: it compares the
identity sequence's last value with the oldest waiting (not rejected) change,
through a new partial index `gregale_change_events_pending (id) WHERE
failed_at IS NULL`. Counting identifiers errs early (rolled-back writes burn
some) and costs one index lookup per hooked write, with no shared counter row
for writers to contend on. Changes past the bound are lost, not queued:
consumers that need every change must keep publishing healthy, and
`hooks status` warns from 90% of the bound. Installations made before this
amendment keep working unbounded; `gregale data-api hooks export --upgrade`
prints the index and the bounded `capture()` from the same template, and the
runtime logs `data_api_change_hooks_unbounded` at boot until it is applied.

**Refuse before storing.** `hooks enable` now refuses, changing nothing, on a
platform that takes no runtime reports (publishing needs the same workload
identity) and on a non-production scope. With `--drain-every`, the drain cron
is created first, so a plan that allows no crons (Free) refuses the schedule
before hooks turn on, instead of leaving hooks on without it.

## Amendment 3 (2026-11-07): changes left out are visible; retries take new identifiers; discard what waits

**Left-out changes are reported.** Amendment 2 drops changes past the bound
without a trace: identifiers stay contiguous and nothing counts them. The
bounded `capture()` now notes the time in a one-row table,
`<schema>.gregale_change_drops`, when it leaves a change out. It writes at most
once a second and skips the note when another writer holds it
(`FOR UPDATE SKIP LOCKED`), so a full backlog never makes writers wait on each
other. Like the event table, the note has RLS and a read policy for the relay's
`hooks` claim only. The gateway answers `404` for it, and the contract,
OpenAPI document and types leave it out. The relay sends it as
`last_dropped_at` in its delivery report. apid keeps the latest one in
`data_api_change_hook_reports.last_dropped_at`, and `hooks status` warns when
changes were left out. The note is a table, not a function in the exposed
schema, because a managed binding's credential checks refuse any
`SECURITY DEFINER` function the serving login can run there.

**Retries take new identifiers.** `retry_failed()` used to queue rejected
events again under their original identifiers. The bound counts identifiers
from the oldest waiting event, so retrying an event rejected long ago tripped
it at once, and new changes were dropped until that event settled. Retried
events are now moved to new identifiers in their old order. Each keeps its
event id (the platform still deduplicates it), its capture time and its
transaction; `data.sequence` is the new identifier.

**Discard what waits.** The full-backlog warning pointed at
`discard_failed()`, which removes only rejected events. The bound counts
waiting events, so that freed nothing. `gregale_hooks.discard_waiting()`
deletes every event still waiting and clears the drop note. The warning now
names it.

**Disabling says what keeps happening.** `hooks disable` stops publishing, not
recording. It now says that hooked tables keep recording until the bound and
then leave changes out, and how to unhook tables or discard what waits.

**Upgrade.** The template's replayable part (the note, `capture()`,
`retry_failed()`, `discard_failed()` and `discard_waiting()`) sits between
`gregale:upgrade-begin` and `gregale:upgrade-end` markers.
`gregale data-api hooks export --upgrade` prints the pending index and that
section, which can be applied more than once. Installations that lack the
note still report delivery, just without `last_dropped_at`.
