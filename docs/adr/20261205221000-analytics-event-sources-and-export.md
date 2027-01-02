# ADR 20261205221000 · Analytics event sources and export

- **Status:** accepted
- **Date:** 2026-12-05
- **Amends:** ADR-20261115163113 (flag experiments: conversion events),
  ADR-20261117084505 (product analytics: raw events), ADR-20261114150000
  (flags usability §1 short verbs)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

`track()` in the Node, Python and Go Flags SDKs posts events to
`POST /v1/runtime/flags/events` with the app's workload identity. One call
already feeds both experiments (`flag_conversion_daily`) and product
analytics (`analytics_events`, when the `product_analytics` platform flag and
the plan allow). Two gaps keep teams from adopting it:

- Events can only come from code running in a Gregale app. A team whose
  checkout runs elsewhere, whose web front end is a static site, or that
  wants request outcomes as metrics without code cannot send them.
- Events cannot leave Gregale. Teams with a warehouse refuse an analytics
  store they cannot export from.

The owner chose before this record (2026-12-05): all three new sources
(any backend, browser, automatic request events) and all three exports
(download API + CLI, daily files to the customer's bucket, a signed webhook
stream). The CLI part of the same request (staged `flag rollout set`,
`flag init`, linked-project inference, the `flags-node` starter) needs no
architecture and is not recorded here.

## Decision

### 1. Environment ingest keys

An environment holds up to `api.AnalyticsIngestKeysPerEnvironment` (10)
active ingest keys of two kinds:

| Kind | Prefix | Secret? | Feeds | Extra |
|---|---|---|---|---|
| `server` | `gik_s_` | yes | experiments and analytics | — |
| `browser` | `gik_p_` | no (publishable) | analytics only | 1–10 allowed origins |

The key is shown once; apid stores only its SHA-256 and a display prefix.
Keys are revoked, never edited. `last_used_at` is updated at most once a
minute. Creating and revoking keys needs deploy rights on the project;
listing needs read.

A browser key is public by design, so anyone can send events with it for any
customer of the environment. Its events therefore never reach experiment
results or rollout metrics, which decide releases; they are analytics only.
A server key is a secret held by the customer's own backend and is trusted
like the app's workload identity.

Experiments also read raw events: funnel and retention conversions, every
conversion of a subject experiment and the CUPED pre-period. Those reads leave
out browser events too (fixed 2026-12-24; until then they were counted).
Conversions and pre-period values already recorded are kept, so an experiment
that was running then can mix both rules; restart it for a clean result.

Cohorts leave out browser events too (owner decision 2026-12-25; until then
they were counted). A cohort's members decide flag rules, split experiment
results and start workflows, so a publishable key must not be able to add or
remove one. This holds for every kind and every use: `did` and `funnel` do not
match browser events, and for `did_not` they are neither activity nor the
event. A cohort built only on page events is therefore empty. Production had
no cohorts when this changed.

### 2. Public ingest endpoint

`POST /v1/events` takes `Authorization: Bearer gik_...` and the same event
shape and limits as the runtime endpoint (≤100 events, the event name rule,
≤10 properties, integer value, `FlagEventMaxAge`/`FlagEventMaxSkew`, the
monthly `FlagEventsPerMonth` quota, the environment's name cap). The
differences:

- Every event names its customer: `customer_id` (the platform tenant UUID)
  or `customer_ref` (the tenant's external reference). An event whose
  customer is not a tenant of the account is dropped as `unknown_customer`.
- No exposures: allocation evidence comes only from the app.
- A browser key's request must carry an `Origin` among the key's allowed
  origins; CORS answers only those origins (preflight included). A server
  key's request with an `Origin` header is refused, so a server key pasted
  into a web page fails loudly instead of leaking quietly.
- Each key is rate limited (`api.AnalyticsIngestKeyRequestsPerSecond`, 20/s,
  burst 40) in apid memory; over the limit answers 429 with `Retry-After`.

Browser events are dropped as `bot` when the `User-Agent` says the visitor
is automated: a crawler, an AI assistant, a monitor or a headless browser
(2027-01-02). They use no quota and link or change no user. In the first 17
hours on gregale.dev, 363 of 391 visitors sent one event, and 149 arrived in
one hour. `faas_analytics_browser_events_total{visitor}` shows the share. A bot
that copies a normal browser's `User-Agent` still counts; finding those needs a
sign of a person, such as a click, and is left to the site.

`sdk/browser/gregale-track.js` is a dependency-free snippet (`init`,
`track`, `flush`) that batches events and sends the last batch with
`fetch(..., { keepalive: true })` when the page is hidden.

### 3. Event source

`analytics_events.source` (`app`, `server`, `browser`, `request`; default
`app`) records where each event came from. Exports carry it. Insight queries
count every source; `--where source:browser` style filtering is left for
later.

Names starting with `gregale.` are reserved for platform events; the SDK
endpoints and `POST /v1/events` drop them as `invalid`.

### 4. Automatic request events

An environment can turn on request events
(`gregale insight setting set --request-events on`; off by default). apid's
analytics reconciler then folds `request_telemetry` rows of the
environment's non-preview apps that have a verified customer
(`platform_tenant_id`) into `gregale.request` events:

- `value` is the request's latency in milliseconds, so a mean experiment
  metric on `gregale.request` compares latency per customer;
- `properties` are `route`, `method` and `status` (the status code);
- `flags` are the request's flag decisions from `flag_evidence`;
- a telemetry row that stands for `count` identical requests becomes
  `min(count, 100)` events.

They go through the same ingest as `track()`: they count against the monthly
event quota and the name cap, and they reach experiments and analytics. A
per-environment cursor `(received_at, id)` makes each row count once; when
the setting is turned on, folding starts at that moment (no backfill).

### 5. Export

**Download.** `GET /v1/projects/{p}/environments/{e}/insights/events/export`
streams NDJSON, oldest first, at most `api.AnalyticsExportPageRows` (10,000)
rows per page; `X-Gregale-Next-Cursor` names the next page. Filters: `from`,
`until` (default the last 24 hours, never before the plan's retention),
`event`. Rows carry `id`, `name`, `at`, `customer_id`, `subject_hash` (hex),
`value`, `properties`, `flags` and `source`. `gregale insight export` pages
through it to stdout. Reading needs project read access.

**Destinations.** An environment holds up to
`api.AnalyticsExportDestinationsPerEnvironment` (5) export destinations:

- `bucket`: an S3-compatible endpoint, region, bucket, optional prefix and an
  access key pair. After each UTC day ends, meterd writes that day's events
  as gzipped NDJSON to
  `<prefix>/environment=<slug>/date=YYYY-MM-DD/events-<n>.ndjson.gz`
  (100,000 rows per file), then records the day as exported. A failed day is
  retried every 30 minutes; a destination never skips a day.
- `webhook`: an HTTPS URL. meterd posts batches of up to 500 events after the
  destination's cursor every minute, signed with a secret Gregale generates
  and shows once (`pkg/webhookout` headers and retries). A batch is retried
  until it is accepted; the cursor does not move past a failed batch.

Secrets (the bucket's secret key, the webhook signing secret) are sealed at
rest to the alerting seal domain under the namespace
`analytics_export_target` and opened only by meterd, as notification channel
targets are. URLs and endpoints are checked against the egress denylist when
saved and sent with the guarded HTTP client. Events purged by retention
before a destination caught up are not exported; `last_error` and
`lag_seconds` on the destination say so.

### 6. Gates and limits

- Ingest keys, request events and every export need the `product_analytics`
  platform flag and a plan with analytics retention (Hobby, Pro, Scale);
  server-key events are folded into experiment conversions like `track()`
  events (experiments read them only where `customer_flags` is on); browser
  and request events are never folded.
- New limits live in `pkg/api/limits.go`.

## Consequences

- Teams can send events from any backend, from the browser and, without
  code, from their requests, and can take every event to their warehouse.
- Browser events are untrusted; keeping them out of experiments keeps
  release decisions on verified data at the cost of not supporting
  client-side experiment metrics.
- Request events can use a large share of the event quota on a busy app;
  they are off by default and the plan's quota still bounds them.
- meterd gains an export runner; a bucket or webhook that stays down delays
  only its own destination.

## Alternatives considered

- **Query request telemetry at read time** instead of folding it into
  `analytics_events`: no extra storage, but every insight and experiment
  query would need a second code path over a differently shaped table.
- **A single key kind with scopes:** simpler table, but a publishable key
  must never be able to feed experiments, and a kind makes that structural.
- **Export through log drains:** drains carry runtime logs per app; events
  are per environment and need day-complete files for warehouses.
