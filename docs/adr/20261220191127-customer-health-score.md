# ADR 20261220191127 · A health score for each platform tenant

- **Status:** proposed (owner decisions 2026-12-20)
- **Date:** 2026-12-20
- **Amends:** ADR-20261209093623 (Customer 360), ADR-20261207230000
  (platform events on the bus), ADR-247 (platform tenant self-service)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

Customer 360 (ADR-20261209093623) shows an owner one customer's identity,
plan, billing, usage, cost and margin, issues, per-app health and timeline.
Each part answers its own question; none answers "is this customer in
trouble?". An owner who wants to act before a customer leaves must open every
customer, read every part and judge for itself. The hourly
`negative_margin_customers` alert (amendment 1) watches one signal, margin.

The signals that predict churn are all in the store already: a falling
request volume, a customer seeing more errors than the app's other callers,
open issues linked to it, refusals at its plan's request budget or AI limits,
overdue statements, a suspension, a trial about to end.

## Decision

### 1. One score from fixed, documented rules (owner decisions 1 and 2)

Each platform tenant gets a score from 0 to 100 and a band:

| Band | Score |
|---|---|
| `healthy` | ≥ `CustomerHealthAtRiskBelow` (70) |
| `at_risk` | ≥ `CustomerHealthCriticalBelow` (40) and < 70 |
| `critical` | < 40 |
| `unknown` | too little data: no requests in either week and no billing signal |

The score starts at 100 and loses points per signal. Every weight and
threshold is a constant in `pkg/api/limits.go`, the same for every owner;
owners do not tune them. Each lost point is reported as a reason with a
stable code, the points it cost and the observed value.

| Signal | Reason code | Points lost (cap) |
|---|---|---|
| Requests in the last 7 days vs the 7 before: down ≥ 25 % / ≥ 50 % / to zero | `usage_down` | 15 / 30 / 40 |
| An app where Customer 360's verdict is `worse` (its error rate ≥ 2× the app's) | `errors_worse` | 20 |
| Open issues linked to the customer | `open_issues` | 5 each (15) |
| Request-budget or plan-AI-limit refusals in the last 7 days | `limits_hit` | 10 |
| Negative margin in the current or last month (owner view only, §4) | `negative_margin` | 15 |
| A statement overdue past its due date | `invoice_overdue` | 25 |
| A trial that ends within 3 days with no plan after it | `trial_ending` | 10 |
| Suspended | `suspended` | score 0, band `critical` |

The score never goes below 0. Reasons are listed by points lost, largest
first; a response carries at most `CustomerHealthMaxReasons` (5).

### 2. Computed hourly and kept

An apid pass computes every active tenant's score each hour, the same pass
that feeds `negative_margin_customers`, under its advisory lock so one replica
runs it. A tenant is active when it had requests in the last 14 days or has a
billing signal. The pass stores the current score, band and reasons in
`platform_tenant_health` (one row per tenant) and one point per tenant per UTC
day in `platform_tenant_health_days` (kept `CustomerHealthHistoryDays`, 30
days), the history the drop rule and the trend read. A tenant with no row is
`unknown`.

### 3. Two event kinds (owner decision 3)

Health changes publish to the bus as source `gregale.customers` through
`publish_platform_event`, in the transaction that stores the score:

| Type | When | `data` |
|---|---|---|
| `customer.health_band_changed` | the band differs from the band last published (not to `unknown`) | `tenant_id`, `band`, `previous_band`, `score`, `reasons` (codes) |
| `customer.health_dropped` | the score is ≥ `CustomerHealthDropPoints` (20) below the highest daily point of the last 7 days since the last drop event | `tenant_id`, `score`, `from_score`, `reasons` (codes) |

Each kind publishes at most once per tenant per UTC day. A band change the
daily limit holds back publishes the next day if the band still differs from
the one last published, and a band that returns to it publishes nothing. One
fall publishes one drop event. The first score a tenant ever gets publishes
nothing; its band counts as published. Payloads carry IDs and codes, never a name
or email (ADR-20261207230000 §4). `gregale.customers` joins
`platform_event_drops_unreceived`, so unreceived events are not kept and do
not count against plan event caps.

### 4. Who reads it (owner decision 4)

- **The owner** reads the score, band, reasons and 30-day trend in the
  Customer 360 overview (`health_score` part), sorts the ranking by it
  (`?sort=health`, lowest first) and receives the events.
- **The tenant** reads its own score with a token holding the new scope
  `platform_tenant:health:read`: `GET /v1/platform-tenant-self/health`. It
  must never learn the owner's margin, so the tenant's score is computed
  without the `negative_margin` signal and lists only its other reasons. An
  owner whose customer has a negative margin therefore sees a lower score
  than that customer does; the owner view marks the margin reason as private.

### 5. Gate

The capability `customer-health` (internal, parent `customer-360`) gates the
owner view, the ranking sort, the events and the self-service route. The
hourly pass computes only for accounts where it is on.

## Consequences

- An owner sees at a glance which customers need attention, and why, and can
  start a workflow, a customer email or a support task from an event.
- Fixed weights keep the score explainable and equal across owners; an
  owner who needs other rules reads the parts and the events and decides
  itself.
- A customer can show its own health in its product, without the owner's
  costs.
- The hourly pass reads usage, issues, refusals and statements for every
  active tenant. It is bounded by `CustomerHealthTenantsPerPass` (5,000) per
  account per hour, oldest score first.
- Only new tables, a new event source, a new scope and new optional fields:
  N-1 CLIs and gateways are unaffected.

## Inputs as built (slice 2)

The pass reads each signal from data the store already keeps:

- **Usage and errors:** Customer 360's account usage for the last 7 days and
  the 7 before, and its per-app verdict over the last 7 days.
- **Open issues:** Customer 360's issue counts over the last 14 days.
- **Limits hit:** the UTC days in the last 7 on which an AI customer limit
  (the tenant's own, its plan's or the integration's) refused a call
  (`outbound_ai_customer_limit_events`, event `reached`). The gateway does
  not record request-budget refusals per tenant, so they are not counted yet;
  a later change that records them adds them to the same reason.
- **Negative margin:** Customer 360's ranking for the current and last UTC
  month. When either month cannot be read in full (a cost or revenue read
  failed, or the account has more customers than one ranking lists), each
  tenant keeps the margin signal of its last score.
- **Overdue statements:** exported tenant statements still open or
  uncollectible past their due date (ADR-1324's rule without its grace
  days), as of a payment status fresher than `ConsumerOverdueStatusMaxAge`.
- **Trial ending:** a tenant trial (ADR-1322) ending within 3 days, where no
  plan was assigned to the tenant since the trial started.

A failed read of usage, issues or billing stores nothing for the account
that hour: a partial read would move scores and publish false events. One
apid replica runs the pass at a time, under a session advisory lock. The
first score a tenant ever gets publishes nothing; a tenant that was never
scored and has neither requests in 14 days nor a billing signal gets no row.

The tenant's view carries the score, band, reasons and when it was computed,
and no trend: the daily points hold the owner's score, which counts margin.

## Slices

1. Schema (`platform_tenant_health`, `platform_tenant_health_days`), the
   pure scorer in `pkg/apid/customers` with table-driven tests, store methods
   (PgStore + MemStore), limits.
2. The hourly pass and both event kinds (`gregale.customers`).
3. Owner surfaces: Customer 360 `health_score` part, ranking `sort=health`,
   `gregale api tenant overview` and `ranking --sort health`, capability.
4. Tenant scope `platform_tenant:health:read` and
   `GET /v1/platform-tenant-self/health`.
5. Docs (`platform-tenants.md`, `customer-360` page, events reference), a
   workflow starter on `customer.health_band_changed`, and a journey.
