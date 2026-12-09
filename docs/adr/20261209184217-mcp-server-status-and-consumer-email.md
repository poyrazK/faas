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

Consumer usage events (one per consumer per minute) gain, all optional:

- `latency_hist`: the request analytics 45-bucket log histogram
  (ADR-20261103113952), sparse, over calls the guest answered;
- `platform_errors`: 5xx the guest never began to answer (the existing
  `platformErrorForSLO` rule: failed wakes, capacity, queue timeouts);
- `refusals`: 4xx the gateway authored (auth, plan caps, edge rules;
  ADR-20261107170000).

`error_count` keeps its meaning. Nothing new is measured: the gateway
already knows each request's latency and which of these it was.

### 2. Status rollup

apid's usage receiver folds each event into `mcp_status_hours` (app, UTC
hour, calls, answered, app_errors, platform_errors, refusals,
latency_hist[45]) for apps with an MCP listing, whatever the plan. Kept
`api.MCPStatusRetentionDays = 90` days; one row per listed app per hour.
meterd's retention loop deletes older hours.

Definitions, per window:

- **Availability** = 1 − platform_errors / (calls − refusals). A refused
  call is the platform working; the app's own 5xx is not an outage of the
  platform but is shown as the error rate.
- **Error rate** = (app_errors + platform_errors) / (calls − refusals).
- **Latency** p50 and p95 of answered calls, from the histogram.
- A day with fewer than `api.MCPStatusMinDailyCalls = 20` counted calls
  shows "not enough calls", never 100 %.
- Hours inside a readiness maintenance window are shown as maintenance and
  left out of availability.

### 3. Public status block (opt-in)

`mcp_listings.show_status boolean NOT NULL DEFAULT false`, set with
`gregale mcp server listing set --status public|private`. When true, the
public listing page shows 30-day availability, a 90-day daily bar strip,
p50/p95 latency, and whether a readiness incident is open (its scope and
start time only, never the rule or values). The listing JSON gains the same
`status` object, `omitempty` when private.

### 4. Seller view and alerts

- Always on for the seller: `GET /v1/apps/{slug}/mcp-status?days=N`,
  `gregale mcp server status --app X [--days N]`, a status section in
  `gregale mcp server stats`, and the management MCP tool
  `gregale_get_mcp_server_status`.
- A new alert preset `mcp_error_spike` (the alert rules system meterd
  runs): error rate over 15 minutes above a threshold (default 5 %, with at
  least 50 calls). `gregale mcp server listing set --status public` offers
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

### 6. Limits

New in `pkg/api/limits.go`: `MCPStatusRetentionDays = 90`,
`MCPStatusMinDailyCalls = 20`, `MCPErrorSpikeDefaultPercent = 5`,
`MCPErrorSpikeMinCalls = 50`, `ConsumerEmailsPerAppPerDay = 1000`. All
plans. Status storage and consumer email are not billed.

## Slices

1. Gateway event fields, `mcp_status_hours`, apid rollup, retention,
   status computation (pure package with table tests).
2. Seller API, CLI, MCP tool; `mcp_error_spike` preset.
3. Listing opt-in and public block.
4. Consumer email: settings, trusted-address rule, opt-outs, breaking
   change notices, invite emails (used by ADR-20261209184216 slice 4).
5. Docs and journey (`tests/journeys`: traffic → status shows calls and
   latency; public block hidden until opted in).

## Compatibility

Expand-only migrations. New usage event fields are optional: an older
gateway's minutes count calls and errors but no latency, and its 5xx count
as app errors (availability then reads conservatively). New pkg/api JSON
keys `omitempty`. Nothing is public until a seller opts in.

## Consequences

- Buyers can judge a server by its real record; good servers sell better.
- No probe wakes, so scale-to-zero economics are unchanged, at the price
  of "not enough calls" on quiet servers.
- Gregale now emails sellers' customers, narrowly: opt-in, verified
  addresses, rate-capped, unsubscribable. Deliverability and abuse of that
  path become Gregale's concern.
