# ADR-20261209184217: Public status for sold MCP servers, and consumer email

- Status: Proposed (status is per-listing opt-in; consumer email is
  per-app opt-in; both dark behind the `mcp_server_status` platform flag)
- Date: 2026-12-09
- Related: ADR-20261126175800 (MCP listing), ADR-20261126082046 (seller
  stats), ADR-20261127191645 (tool contract gate), ADR-20261103113952
  (request analytics rollups), ADR-20261107170000 (unbilled gateway
  refusals), ADR-20261209184216 (consumer teams), #4877 (MCP readiness)

## Context

A buyer deciding whether to pay for an MCP server cannot see whether it
works. The seller has readiness incidents (#4877) and seller stats, both
private. The request analytics rollups (ADR-20261103113952) hold latency
histograms, but Free apps send no telemetry and rollups expire after 3 to
14 days, so they cannot back a 90-day public record for every plan.

The tool contract gate (ADR-20261127191645) blocks breaking tool changes
unless the seller records an override, shows a changelog on the listing
and sends the seller an `mcp.contract.changed` webhook. The people a
breaking change hurts, the server's customers, hear nothing unless the
seller tells them. Gregale has never emailed a seller's customers.

## Decision

Owner choices (2026-12-09): status numbers come from **real traffic**, not
synthetic probes; public status is **opt-in per listing**, while the seller
always sees it privately and is alerted on error spikes; Gregale **emails
consumers**, opt-in per server, only at trusted addresses, with
unsubscribe.

### 1. What the gateway reports

Each consumer usage event (one per consumer call) gains two optional
fields:

- `status_outcome`: `ok` or `app_error` (the guest answered, below 500 or
  not), `platform_error` (a 5xx the guest never began to answer: the
  existing `platformErrorForSLO` rule, failed wakes, capacity, queue
  timeouts) or `refused` (any other error the gateway authored: auth, plan
  caps, edge rules, the app's own budget; ADR-20261107170000);
- `latency_ms` of a call the guest answered.

`error_count` keeps its meaning. Nothing new is measured: the gateway
already knows each request's latency and which of these it was. Calls by
nobody in particular (no consumer, tenant or evidence) are not journaled
today and are not counted; a sold MCP server's calls always have a
consumer.

### 2. Status rollup

apid's usage receiver adds each newly applied event (a redelivery is not
applied twice) to an in-memory aggregator, which every minute adds its sums
to `api_status_hours` (app, UTC hour, calls, app_errors, platform_errors,
refusals, latency_hist[45] in the request analytics buckets of
ADR-20261103113952, latency_max_ms) for every app that has consumers,
whatever the plan. A failed flush keeps its rows for the next one, up to
`api.APIStatusMaxPendingRows`; status is telemetry, so a crash may lose a
minute. Kept `api.APIStatusRetentionDays = 90` days: the flusher deletes
older hours once an hour. One row per app per hour with calls.

Definitions, per window:

- **Availability** = 1 − platform_errors / (calls − refusals). A refused
  call is the platform working; the app's own 5xx is not an outage of the
  platform but is shown as the error rate.
- **Error rate** = (app_errors + platform_errors) / (calls − refusals).
- **Latency** p50 and p95 of answered calls, from the histogram.
- A day with fewer than `api.APIStatusMinDailyCalls = 20` counted calls
  (a window: that many per day) shows "not enough calls", never 100 %.
- Hours inside a readiness maintenance window are shown as maintenance and
  left out of availability. A clock hour counts as maintenance when any
  part of it overlaps a window of any scope (a cancelled window up to its
  cancellation); its calls still count toward the error rate and latency.
  A span whose counted calls all fell in maintenance shows 100 %.

### 3. Public status block (opt-in)

`mcp_listings.show_status boolean NOT NULL DEFAULT false`, set with
`gregale mcp server listing publish --show-status` beside `--show-usage`
(a republish keeps it; `--show-status=false` hides it). Turning it on needs
the `mcp_server_status` release; a listing already showing it keeps it
through a republish, and the page hides the block while the release is off.
When shown, the public listing page shows 30-day availability, error rate
and p50/p95 latency, a 90-day daily strip, and whether a readiness incident
is open (its scope and first firing only, never the rule or values). Call
counts are never public: they are the seller's usage, which `--show-usage`
governs. The listing JSON gains the same `status` object, `omitempty` when
private.

### 4. Seller view and alerts

- Always on for the seller once the flag releases it:
  `GET /v1/apps/{slug}/mcp-status?days=N` (default 7, at most 90),
  `gregale mcp server uptime --app X [--days N]` (`mcp server status`
  already reports deployment status), an uptime line in
  `gregale mcp server stats`, and the management MCP tool
  `gregale_get_mcp_server_status`.
- A new alert preset `mcp_error_spike` over the existing
  `mcp_protocol_error_rate_pct` metric (vmmd's per-call MCP outcomes, the
  rule evaluator's traffic gate and sustain): more than 5 % of calls
  failed over 15 minutes, with at least 20 calls, for 10 minutes. The
  hourly `api_status_hours` cannot resolve 15 minutes, and a second
  error-rate metric would disagree with the one sellers already alert on. `gregale mcp server listing set --status public` offers
  to enable it; it routes like any alert rule (email, webhook, PagerDuty).

### 5. Consumer email

`gregale mcp server email set --app X on|off` (default off; stored with
the sign-up settings). When on, Gregale sends, from its transactional
sender (`pkg/mail`), a plain email naming the server and the seller:

- **Team invites** (ADR-20261209184216 §4).
- **Breaking tool changes**: when the contract gate accepts a production
  deploy under a breaking override, or a tool is removed, each active
  consumer gets one notice listing the changed tools and the changelog
  link. At most one such email per consumer per app per UTC day (later
  changes that day join a digest sent the next day).

Trusted addresses only: an OAuth identity whose issuer marked the email
verified, or an address that accepted a team invite (it received and
followed a link). Typed-in sign-up addresses are not mailed. Every email
carries a one-click unsubscribe link (HMAC token, per consumer and app);
`api_consumer_email_optouts` records it. Sends are idempotent per
(consumer, event) and capped at `api.ConsumerEmailsPerAppPerDay = 1000`
per app. Webhooks (`mcp.contract.changed`, team events) still fire.

How it is stored and checked:

- The setting is `api_consumer_signup_settings.consumer_email`, written
  only by `PUT /v1/apps/{slug}/consumer-email`: the sign-up settings PUT
  replaces its row and leaves the column alone. Turning it on needs the
  `mcp_server_status` release; turning it off never does.
- The gateway sends the token's `email_verified` claim with every
  enrollment and link (`email_verified` on the two RPCs), but only when a
  provider Gregale trusts verified it: the token's issuer is on a fixed list
  (Google, Apple) and the seller's JWT rule checks it against that
  provider's own JWKS. The seller configures its rule's issuer and keys, so
  a claim from any other rule is the seller's word and is sent as false;
  otherwise a seller could mint tokens naming anyone's address and have
  Gregale mail them (review of PR #8870). apid keeps it on
  `api_consumer_identities.email_verified`. Only a verified address
  replaces the stored one, so an unverified sign-in, or a gateway older
  than the field (which sends false), never downgrades or swaps it.
- The unsubscribe link is `/v1/consumer-email/{slug}/unsubscribe?t=…`, a
  token signed with the upgrade-link key (prefix `ceu1`, valid a year,
  `api.ConsumerEmailUnsubscribeTTL`) naming app and consumer. The app is
  found by the token's app ID, so the link survives a rename; the slug is
  only for reading. GET shows a
  button and changes nothing, so mail scanners do not unsubscribe anyone;
  POST (the button, or a mail client's RFC 8058 one-click) records the
  opt-out. It sits outside the monetization gate so a link keeps working
  whatever the feature's state; rotating apid's session binding key voids
  old links.
- Notices: an apid loop (every minute, every replica) queues one
  `api_consumer_email_notices` row per active consumer with a verified
  address who did not unsubscribe, for each accepted `breaking` contract
  check of an app with consumer email on, accepted after it was last
  turned on (`consumer_email_since`, so turning it on never mails old
  changes); `mcp_contract_checks.notices_queued_at` marks the check. The
  sender skips rows that can no longer go out (email off, unsubscribed, no
  verified address, release withdrawn), then claims each consumer's
  pending rows for 5 minutes (`SKIP LOCKED`, safe across replicas) and
  sends one email listing the broken tools, the listing changelog and the
  unsubscribe link, with `List-Unsubscribe` headers and a message ID
  stable for that set of rows, so a retry after a crash is deduplicated by
  the provider. A consumer mailed since UTC midnight waits for the next
  day, when its pending rows go out together. Finished rows are deleted
  after 30 days. Replicas claiming at once can pass the per-app cap by the
  emails in flight; it is a safety limit.

### 6. Limits

New in `pkg/api/limits.go`: `APIStatusRetentionDays = 90`,
`APIStatusMinDailyCalls = 20`, `APIStatusFlushInterval = 1m`,
`APIStatusMaxPendingRows = 50,000`, `APIStatusDefaultDays = 7`,
`ConsumerEmailsPerAppPerDay = 1000`. The error-spike preset's 5 % and
15 minutes live in its catalog row, its 20 calls and 10 minutes in the
existing `MCPProtocolDefaultMinCalls` / `MCPProtocolDefaultForMinutes`. All
plans. Status storage and consumer email are not billed.

## Slices

1. Gateway event fields, `api_status_hours`, apid aggregator and flusher,
   retention, status computation (`pkg/apistatus`, table tests).
2. Seller API, CLI, MCP tool; `mcp_error_spike` preset.
3. Listing opt-in and public block.
4. Consumer email: settings, trusted-address rule, opt-outs, breaking
   change notices, invite emails (used by ADR-20261209184216 slice 4).
5. Docs and journey (`tests/journeys`: traffic → status shows calls and
   latency; public block hidden until opted in).

## Compatibility

Expand-only migrations. New usage event fields are optional: an older
gateway's events carry no outcome and are left out of status, so a call it
served never reads as answered (status starts once the node runs the new
gateway). New pkg/api JSON
keys `omitempty`. Nothing is public until a seller opts in.

## Consequences

- Buyers can judge a server by its real record; good servers sell better.
- No probe wakes, so scale-to-zero economics are unchanged, at the price
  of "not enough calls" on quiet servers.
- Gregale now emails sellers' customers, narrowly: opt-in, verified
  addresses, rate-capped, unsubscribable. Deliverability and abuse of that
  path become Gregale's concern.
