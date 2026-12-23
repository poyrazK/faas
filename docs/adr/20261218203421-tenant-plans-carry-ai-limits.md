# ADR 20261218203421 · Tenant plans carry per-customer AI limits and AI markup

- **Status:** proposed (owner decisions 2026-12-18)
- **Date:** 2026-12-18
- **Amends:** ADR-1307 (platform tenant plans), ADR-20261212122309 (AI spend
  per customer, §4 limits and §6 billing)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

A platform owner sells their product in tiers to their own customers
(platform tenants). Tenant plans (ADR-1307) package those tiers: a price,
included units, route weights and a request budget, assigned to a customer
in one call.

AI spend per customer (ADR-20261212122309) caps each customer's UTC-day AI
tokens and cost. The cap comes from the AI integration's per-customer
defaults (`ai_customer_daily_token_limit`,
`ai_customer_daily_cost_limit_millicents`) or from a hand-set override for
one customer on one integration (`outbound_ai_customer_limits`, at most
1,000 per integration). The AI markup that statements bill
(`ai_markup_basis_points`) is set on each customer's rate card.

So "Pro customers get ten times the AI budget of Free customers" today
means one override per Pro customer per integration, kept in step by hand
as customers change plans. Plans already know which tier a customer is on;
the AI gateway does not use it.

## Decision

### 1. Plan fields

A tenant plan gains three optional fields:

- `ai_customer_daily_token_limit`: 1 to `api.MaxOutboundAITokensPerDay`.
- `ai_customer_daily_cost_limit_millicents`: 1 to
  `api.MaxOutboundAICostMillicents`.
- `ai_markup_basis_points`: 0 to `api.PlatformTenantAIMarkupMaxBasisPoints`,
  allowed on USD request plans only, like the rate card field.

Each is null by default; a null field leaves that term to the layers below.

### 2. Every AI integration of the account

A plan's AI limits apply to its customers in every AI integration of the
plan's account. Each integration enforces them separately against that
integration's UTC-day use, with the same per-customer admission check,
refusal (`outbound_ai_customer_limit`) and 80% threshold event as today.
There is no new cross-integration total. *(Owner decision.)*

### 3. Live link

AI limits follow the customer's plan in effect: the plan of its latest
assignment whose `effective_from` has passed, as flag targeting by plan
reads it (ADR-20261217171317 §1). Editing a plan's AI limits changes them
for every customer on the plan at the next admission; no re-assignment is
needed. *(Owner decision.)*

This differs from ADR-1307's price terms, which copy into an immutable
rate card at assignment because statements must re-price history exactly.
A limit is not price history: it only gates calls from now on.

### 4. Precedence

For each kind (tokens, cost) separately, the effective per-customer limit
on an integration is the first set of:

1. the customer's own override on the integration
   (`outbound_ai_customer_limits`);
2. the customer's plan in effect;
3. the integration's per-customer default.

A hand-set override stays the escape hatch for one customer, so a large
customer on Pro can get more than Pro gives. *(Owner decision.)*

### 5. AI markup copies at assignment

Assigning a plan that sets `ai_markup_basis_points` puts it on the rate card
the assignment creates, like every other price term. A plan edit reaches a
customer's markup only when the plan is assigned again. *(Owner decision.)*

### 6. Surfaces

- API: the three fields on `POST`/`PUT /v1/account/platform-tenant-plans`
  and their responses. `PUT` replaces a plan, but a body that leaves one of
  the three keys out keeps its stored value and only an explicit `null`
  clears it. A client from before this ADR rebuilds the body without them
  on a read-modify-write, and releases N and N-1 run side by side
  (docs/release-compatibility.md), so an old CLI must not clear a plan's AI
  terms.
- CLI: `--ai-daily-tokens`, `--ai-daily-cost-millicents` and
  `--ai-markup-basis-points` (each a number or `none`) on the tenant plan
  create and update commands; plan get shows them.
- Docs: the platform tenants guide (plans) and the AI gateway's spend per
  customer section name the precedence.

## Consequences

- One plan edit raises or lowers every customer's AI budget on that tier,
  in every integration.
- Admission's customer read and the usage writer's threshold check add one
  indexed lookup (`platform_tenant_plan_assignments_tenant_idx`) per
  attributed call. Both already run in their existing batch and statement,
  so there is no extra round trip.
- An integration's limit list still shows hand-set overrides only. A
  customer's effective limit is the override, else its plan's, else the
  integration default.
- A plan change for a customer takes effect at the assignment's
  `effective_from` (the next minute), as its price does.

## Slices

1. Schema, store and validation for the three plan fields; assignment copies
   the markup into the card.
2. Admission and threshold events read the plan tier; memory backend
   parity.
3. API, OpenAPI, CLI, docs and tests.

## Rejected alternatives

- **One total per customer across integrations.** Closer to "this
  customer's AI budget", but it needs a new cross-integration counter and
  reservation in the admission hot path. Each integration enforcing the
  plan's limit reuses today's check.
- **Copy limits at assignment, like prices.** Raising a tier's AI budget
  would mean re-assigning every customer on it.
- **The stricter of override and plan.** Safer against runaway spend, but
  an override could no longer raise one customer above its plan.
- **Per-integration limits on the plan.** More precise, much more
  configuration; overrides already cover one customer on one integration.
