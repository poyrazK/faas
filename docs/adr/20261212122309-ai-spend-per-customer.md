# ADR-20261212122309 · AI spend per customer

- **Status:** proposed (owner decisions 2026-12-12).
- **Date:** 2026-12-12
- **Extends:** ADR-988 (AI gateway), ADR-990 (price lists and cost limits),
  ADR-994 (per-end-user attribution and limits), ADR-1436 (usage tags and tag
  limits), platform tenants (ADR-238 statements, ADR-975 tenant rate cards),
  ADR-20261209093623 (Customer 360), ADR-20261207230000 (platform events on
  the bus).

## Context

An owner who builds an AI product on Gregale serves customers (platform
tenants) and pays an AI provider through the AI gateway. Today those two never
meet:

- The AI gateway meters every call in USD millicents per integration, app,
  model, tag and end user (`X-Gregale-AI-User`), and refuses calls over
  integration, app, per-end-user and per-tag limits before they reach the
  provider.
- Platform tenants carry request usage, rate cards and statements, and the
  inbound gateway hands each request's verified tenant to the app as
  `X-Faas-Platform-Tenant-Id`.
- Customer 360 shows a customer's cost as its share of the app's compute cost.
  AI spend, often the larger cost of an AI product, is missing, so its margin
  is wrong.

The end-user header does not fill the gap: it is an opaque, per-integration
string the app invents, capped at 10,000 distinct users a day, and it has no
link to a tenant, a rate card or a statement.

## Decision

An AI gateway call can name the customer it serves. The gateway then records
the call's tokens and cost against that customer, Customer 360 shows them,
owners can cap each customer's daily AI spend, crossings publish platform
events, and a tenant rate card can bill the cost on to the customer with a
markup.

### 1. Attribution (owner decision: automatic plus header)

- A call names its customer in `X-Gregale-AI-Customer`: a platform tenant UUID
  or `ref:EXTERNAL_REF`. Like the other `X-Gregale-AI-*` headers it never
  reaches the provider.
- The Node, Python and Go SDKs fill it automatically. Inside a request whose
  verified customer is known (`X-Faas-Platform-Tenant-Id`, carried by the SDKs'
  request context and by durable invocations that keep it), the SDK's AI
  gateway client and `createGregaleFetch` add the header to AI gateway calls
  that do not set it. An explicit header wins.
- The gateway resolves the value to an active tenant of the integration's
  account (owner decision). An unknown tenant, a malformed value, a tenant of
  another account or a suspended (offboarded) tenant answers `400
  outbound_ai_customer_unknown` before the provider and is not billed, so a
  suspended customer's work cannot keep spending on AI.
- The header is owner-asserted: the app (or the owner's external caller with
  an access token) is the owner's code, so a wrong value misattributes only the
  owner's own spend. It is not a customer-facing trust boundary and is never
  used for authorization.
- A call without the header is *unattributed*. It is metered and limited as
  today.

### 2. Recording

- Settlement adds an attributed call to two new rollups, in the same
  transaction as the existing usage rows:
  - `outbound_ai_customer_usage_daily` — integration, UTC day, tenant:
    requests, error requests, input, output, cached and cache-write tokens,
    cost. It backs limits and `gregale ai customers`. Kept
    `OutboundAICustomerUsageRetentionDays` (90).
  - `platform_tenant_ai_usage_minutes` — account, tenant, integration, calling
    app (null for an external caller), UTC minute: the same counters. It backs
    Customer 360 and statements, and is kept as long as tenant usage minutes.
- Every tenant of the account gets its own row: tenant counts are already
  bounded by the plan, so there is no `~other` bucket as for end users.
- The request log gains `platform_tenant_id`. AI log exports carry it.
- Cached answers count as requests with zero tokens and cost, as today.

### 3. Seeing it

- `GET /v1/outbound/integrations/{id}/ai-usage/customers` and
  `gregale ai customers <id>` list customers by cost, with tokens and
  requests (beside `ai-usage/users` and `gregale ai users`; amendment 1). The AI console gets a customer table beside the end-user one.
- Customer 360 gets an `ai` part: tokens and cost per app and integration in
  the period. The cost part adds AI cost to the compute share, and margin
  becomes revenue minus both. The account ranking sorts by the new margin.
- `GET /v1/platform-tenant-self/usage` adds the customer's AI tokens (not its
  cost, which is the owner's), so a downstream portal can show consumption.

### 4. Per-customer limits

- Two integration settings cap each customer per UTC day:
  `customer_daily_token_limit` and `customer_daily_cost_limit_millicents`,
  beside the per-end-user ones in `PUT /v1/outbound/integrations/{id}/ai`.
- `outbound_ai_customer_limits` overrides them for one customer (integration,
  tenant, token and cost limits), so a paying customer can get more than a
  trial one: `gregale ai customer-limits <id> --set ref:acme:tokens=2000000`.
  At most `OutboundAICustomerLimitsPerIntegration` (1,000) overrides.
- Admission checks the customer's day before the call, with the same lease
  reservation the end-user limits use. Over a limit answers `429
  outbound_ai_customer_limit` with the limit, the observed value and a docs
  URL, before the provider. An unattributed call is not limited per customer.

### 5. Platform events

On a new `gregale.ai` source:

| Type | When | `data` |
|---|---|---|
| `ai.customer_limit_threshold` | A customer's daily cost or token use first crosses `OutboundAICustomerThresholdPercent` (80%) of its limit that UTC day | `integration_id`, `tenant_id`, `usage_date`, `limit` (`tokens` or `cost`), `percent` |
| `ai.customer_limit_reached` | A customer's first refused call of a UTC day | `integration_id`, `tenant_id`, `usage_date`, `limit` |

Each fires at most once per integration, customer, day and limit kind. They
follow the platform-event rules: IDs and small facts only, kept only when
received. A stored workflow can email the customer through the Auth app or
upgrade their plan.

### 6. Billing (owner decision: cost × markup)

- A tenant rate card can set `ai_markup_basis_points` (0 to 100,000; 0 is
  pass-through). With it set, statements of that customer add one line per
  integration and calling app: units are tokens, the amount is the AI cost of
  the line's minutes × (10,000 + markup) / 10,000, rounded half up once per
  line, in integer millicents.
- AI cost is in USD. A card that sets `ai_markup_basis_points` must be in USD;
  another currency answers 422 rather than converting.
- Without the field, AI usage is not billed and does not block finalization.
  App-level consumer rate cards do not price AI in v1; only tenant cards do.
- AI lines follow the statement rules unchanged: immutable revisions, late
  usage as an additive adjustment, finalize and hand off. A line names its
  source as `ai_integration_id` (and `app_id`), a fourth source kind beside
  consumer, surface and JWT rule.

## Slices

1. Attribution header, rollups, request-log column, usage by customer
   (API, CLI, console data), and the limits in `pkg/api/limits.go`.
2. SDK forwarding in Node, Python and Go.
3. Customer 360 `ai` part, cost and margin.
4. Per-customer limits and overrides.
5. `gregale.ai` platform events.
6. Tenant rate card markup and statement lines; self-service usage shows AI
   tokens.

Each slice ships dark behind the AI gateway's existing release gate and the
`customer-360` capability where it touches Customer 360.

## Consequences

- An AI product's per-customer margin becomes real, and owners can stop one
  customer from spending the shared provider budget.
- Settlement writes up to two more rows per attributed call. Both are upserts
  on small keys, in the transaction it already runs.
- The gateway resolves the header per call. outboundd caches a resolved value
  for `OutboundAICustomerCacheSeconds` (30) and never caches an unknown one, so
  a new tenant resolves on its first call and a suspended one stops resolving
  within 30 seconds.
- Owners billing customers in another currency cannot bill AI until multi-
  currency AI pricing exists.

## Rejected alternatives

- **Reuse `X-Gregale-AI-User` with a tenant ID.** End users are per
  integration, capped at 10,000 a day with an `~other` bucket, and kept 31
  days; billing needs exact, durable, account-level attribution.
- **Infer the customer from the inbound request without the app.** The AI
  call leaves the app on its own connection; matching it to an inbound request
  by time or trace is guesswork. Forwarding the verified tenant in the SDK is
  exact.
- **Price AI per token on the rate card.** Owners already set provider prices
  in price lists; a markup over metered cost tracks provider price changes
  without editing every card (owner decision).
- **Bill AI on app consumer rate cards too.** They price one app's requests;
  AI integrations serve several apps. Tenant cards are account-level, like AI
  integrations.

## Amendments

1. **2026-12-12, slice 1.** Usage by customer is
   `GET /v1/outbound/integrations/{id}/ai-usage/customers` and
   `gregale ai customers`, beside the existing `ai-usage/users` and
   `ai-usage/tags` reads, instead of a `by` parameter on a route that does not
   exist. Only customer-owned integrations attribute calls; on a
   Gregale-managed (operator) integration the header is ignored, because its
   account is not the caller's. A failed tenant lookup answers `503
   outbound_ai_customer_unavailable`.
2. **2026-12-12, slice 2.** The SDKs fill the header from the request
   context they already keep for releases and deadlines: Node's
   `withGregaleRequestContext` (which function adapters call), Python's
   `with_gregale_request_context` and ASGI `GregaleReleaseMiddleware`, and
   Go's `GregaleReleaseMiddleware` capture a UUID-shaped
   `X-Faas-Platform-Tenant-Id`. Node's `createGregaleFetch` and
   `withAIGatewayHeaders`, Python's `GregaleReleaseTransport` and Go's
   `NewGregaleReleaseTransport` then set the header on `/i/`, `/r/` and `/p/`
   calls under `GREGALE_OUTBOUND_URL` only. A durable or async invocation is
   attributed only when its delivery carries `X-Faas-Platform-Tenant-Id` into
   that context; slice 2 adds no separate path for them.
3. **2026-12-12, slice 3.** Customer 360's `ai` part sums
   `platform_tenant_ai_usage_minutes` per integration and calling app for the
   month; the ranked list reads per-tenant totals. AI cost is in USD
   (`api.BillingCurrency`) and joins `cost.cost_millicents` (and so margin)
   only when the app cost is in USD too; otherwise it stays visible in `ai`
   and `cost.ai_cost_millicents` but out of the total. The cost method
   becomes `app_cost_by_request_time_share_plus_ai_gateway_v2`. A store
   without the reads leaves the part empty instead of failing the page.
   Tenant self-service usage gains AI tokens in slice 6, with the markup.
4. **2026-12-13, slice 4.** Overrides are set and removed one customer at a
   time (`PUT`/`DELETE /v1/outbound/integrations/{id}/ai-customer-limits/{customer}`,
   listed by `GET .../ai-customer-limits` with the integration's defaults),
   not replaced as one list like tag limits, because there can be 1,000. A
   NULL override column keeps the integration's limit for that kind. A full
   integration answers `409 outbound_ai_customer_limits_full`. The lease
   carries `ai_platform_tenant_id`, so live reservations count against the
   customer as they do for an end user; the admission batch reads the
   override, the day row and the leases in one query. A refusal by the
   customer's settled use answers `429 outbound_ai_customer_limit` with
   `limit`, `observed`, `limit_kind` (`ai_customer_daily_tokens` or
   `ai_customer_daily_cost`) and `docs_url`; a call whose own reservation does
   not fit keeps answering `outbound_ai_reservation_exceeds_budget`, since a
   smaller `max_tokens` fixes it. The CLI is `gregale ai policy
   --customer-daily-tokens/--customer-daily-cost` and `gregale ai
   customer-limits`.
5. **2026-12-13, slice 5.** outboundd inserts a marker row in
   `outbound_ai_customer_limit_events` (integration, tenant, UTC day, limit
   kind, event) whose primary key gives "at most once", and an `AFTER INSERT`
   trigger publishes the `gregale.ai` event in the same transaction, as the
   budget alerts do. The threshold marker is written by the settlement
   statement that adds the call to the customer's day, against the effective
   limits (the customer's own, else the integration's); `percent` is the
   share used when it was first crossed, so a call that jumps past the limit
   reports more than 100. The reached marker is written by the refusing
   admission, also when calls in flight hold the rest. Markers are kept
   `OutboundAICustomerLimitEventRetentionDays` (2; 7 since
   ADR-20261223120000, which also records each marker's last refusal). `gregale.ai` joins the
   sources kept only when received. Account webhooks do not carry these
   events.
6. **2026-12-14, slice 6.** The markup is taken from the tenant's
   *request* card in force at each AI minute (the newest request card whose
   `effective_from` is not after it): a card of another unit neither sets
   nor stops it, and a newer request card without the field stops AI
   billing from its minute. Only USD request cards carry it (422 otherwise,
   also enforced by a CHECK), and such a card cannot be backdated, so AI
   minutes no markup priced stay unbilled for good rather than being
   charged by a later card. A statement keeps the AI minutes it billed in a
   private `ai_coverage` column (tokens, USD cost, card, markup), beside the
   request coverage; the plan reads the AI delta above finalized AI
   coverage in the same snapshot, and AI lines are excluded wherever
   earlier revisions' lines are diffed (legacy minute coverage, month
   re-pricing, minimum top-ups), since AI is never re-priced. Lines are
   grouped per app, integration and card; the cost is never on a line, so
   the finalized-statement webhook, which copies lines, does not carry it.
   A revision may bill AI alone, and billing runs include tenants with AI
   use under a markup card. On an invoice export, AI lines become one item
   per card, "N AI gateway tokens, billed at provider cost plus markup".
   Tenant usage (owner and self-service) adds `ai_tokens` and per-integration
   tokens from the slice 1 rollup. Tenant plans do not set a markup in v1.
7. **2026-12-14, code review of #8792.** A customer's limit is reached only
   by its settled use. A call refused because the customer's calls in
   flight hold the rest answers `429 outbound_ai_customer_limit_held` with a
   short retry, publishes no `ai.customer_limit_reached` and writes no
   reached marker; this replaces amendment 5's "also when calls in flight
   hold the rest". `outbound_ai_customer_limit` and its event now always
   report a settled use at or above the limit.
8. **2026-12-14, code review of #8792.** A batch created by a call naming a
   customer carries that customer (`outbound_ai_batches.platform_tenant_id`):
   its reservation counts against the customer's limits until it settles,
   and its settled usage is attributed and billed to the customer. A policy
   PUT that names neither per-customer field keeps the stored defaults, so
   an N-1 client cannot wipe them; `customer_limits_set: true` clears them,
   and the CLI always sends it. A value that names no customer is
   remembered for `OutboundAICustomerMissCacheSeconds` (5) in a cache apart
   from resolved ones. A billing run discovers a tenant for AI use only
   when the request card in force at one of its AI minutes sets a markup,
   matching what the statement bills.
