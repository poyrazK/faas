# ADR 20261219084814 · Platform tenants change their own plan

- **Status:** proposed (owner decisions 2026-12-19)
- **Date:** 2026-12-19
- **Amends:** ADR-1307 (platform tenant plans), ADR-247 (platform tenant
  self-service), ADR-20261218203421 (tenant plans carry AI limits)
- **Follows:** ADR-20261124094745 (upgrade links for API consumers)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

A platform owner sells their product in tiers to their own customers
(platform tenants). A tenant plan (ADR-1307) packages a tier: price terms,
a request budget and, since ADR-20261218203421, daily AI limits. Only the
owner can assign a plan.

When a customer outgrows its tier it is refused: `429
tenant_request_budget_exceeded` at the gateway, or `429
outbound_ai_customer_limit` at the AI gateway when the limit came from
its plan. Nothing in the refusal tells it how to get more, and the owner
has to move it by hand. API consumers already have this path: a refused
consumer gets an `upgrade_url` to a hosted page where it picks another
plan (ADR-20261124094745). Platform tenants do not.

Tenants are billed differently from consumers. A tenant pays from
statements that the owner invoices (ADR-1311), with fees that can be
prorated (ADR-1325). A tenant has no Stripe Checkout of its own.

## Decision

### 1. The owner marks the plans a tenant may pick

A plan gains `self_serve_rank`: empty (the default) means tenants cannot
pick it. A number from 1 to `PlatformTenantSelfServePlanRankMax` (20) offers
it, and orders the offered plans: a higher rank is a bigger plan. Ranks are
unique within an account. Negotiated and internal plans stay unranked and
are never shown to a tenant.

A ranked plan that charges a monthly fee or minimum must prorate them
(`prorate_monthly_fees`, ADR-1325), so a tenant that moves mid-month pays
each plan for its own days only. Gregale refuses the rank otherwise.

A tenant may change plans when its current plan is ranked, or when it has
none. A tenant on an unranked plan was put there by the owner, perhaps on
negotiated terms, and only the owner moves it
(`409 platform_tenant_plan_change_unavailable`).

It is offered the ranked plans in its current plan's currency (with no
plan, in the currency of its latest rate card, or all of them).

### 2. Upgrades apply now; downgrades at the next month

A change to a higher rank is assigned at once, through the same path as
the owner's assignment: a new rate card from the next minute, the plan's
request budget, and its AI limits and markup. The fees of both plans are
prorated over the month.

A change to a lower rank is scheduled for the start of the next UTC month,
when statement periods start, so a tenant keeps what it paid for. It is
stored as the tenant's one pending change
(`platform_tenant_plan_changes`). A later change replaces it; picking the
current plan cancels it; an upgrade or an owner assignment cancels it. An
apid worker applies due changes through the owner's assignment path, once,
under a row lock, so replicas never apply one twice. If the plan is no
longer ranked when the change falls due, the change is cancelled and
the tenant stays where it is.

Assignments record their `source`: `owner`, `self_serve` (the tenant's
API token or hosted page) or `scheduled` (a due downgrade). The owner sees
every change in the tenant's assignments, the audit log and Customer 360.

At most `PlatformTenantSelfServePlanChangesPerDay` (10) changes per tenant
per UTC day.

### 3. The tenant's self-service API

Two scopes join the tenant access-token vocabulary (ADR-247):
`platform_tenant:plan:read` and `platform_tenant:plan:manage`.

- `GET /v1/platform-tenant-self/plan` returns the current plan, any
  pending change and the offered plans, each with the terms a buyer needs:
  name, rank, currency, unit, prices, included units, monthly fee and
  minimum, request budget and AI daily limits. It never shows other
  tenants, unranked plans or the AI markup.
- `POST /v1/platform-tenant-self/plan-changes` with `{"plan_id": …}`
  makes the change and answers `{"plan_id", "kind":
  "upgrade"|"downgrade"|"cancel", "effective_from"}`.

The owner's own portal uses these with the tenant's token, so the owner can
build the plan picker into their product.

### 4. The hosted page and its link

An `upgrade_url` opens a Gregale-hosted page at
`/v1/platform-tenant-upgrade?token=…` that lists the offered plans with
those terms, the current plan and any pending change, and makes the change
after the person confirms it.

The token is an HMAC-signed claim (prefix `tup1`) of the account, the
tenant and an expiry `PlatformTenantUpgradeLinkTTL` (24 hours) ahead. Its
key is derived from apid's session binding secret with its own label, so
every apid replica verifies every replica's links, and a consumer upgrade
token never verifies as a tenant one. The link opens only that page for
that tenant and grants no other access. The page's reads and changes are
rate limited per client address.

The owner can mint a link for one tenant
(`POST /v1/account/platform-tenants/{id}/upgrade-link`; `gregale api
tenant upgrade-link`), for an email or their own dashboard.

### 5. Refusals carry the link

`429 tenant_request_budget_exceeded` and `429 outbound_ai_customer_limit`
gain an optional `upgrade_url` when:

- API monetization is released for the account (ADR-20261018090210);
- the tenant can change its plan (§1), and a ranked plan above its own
  exists in its currency;
- for the AI refusal, the limit that refused it came from the tenant's
  plan. A hand-set override or an integration default is not something a
  bigger plan would lift.

Both refusals go to a caller that already acts for the tenant: the tenant
budget applies only to requests made with the tenant's own credential,
and an AI call names its customer from the owner's own app. The tenant's
end users do not see the link unless the tenant passes it on.

The gateway and outboundd get the link from apid's Auth service
(`PlatformTenantUpgradeLink`), keep it per tenant for
`PlatformTenantUpgradeLinkCacheTTL` (10 minutes, and always well inside the
link's own life), wait at most a second for it, and leave the field out
when apid cannot answer, as the consumer links do.

## Consequences

- A tenant that outgrows its tier gets a way to grow without the owner,
  and the owner earns from it at once. The hosted page needs no work from
  the owner; their own portal can do the same through the API.
- No card is collected: an upgrade raises what the tenant's statements
  charge. An owner who wants payment up front keeps plans unranked and
  moves tenants by hand.
- A leaked link lets anyone change that tenant's plan for a day, as with
  consumer links. Every change is audited with its source, and downgrades
  wait for the month's end.
- outboundd now dials apid's Auth socket.
- Only new optional fields, scopes, routes and one RPC: N-1 gateways and
  CLIs keep working; an N-1 gateway just leaves `upgrade_url` out.

## Slices

1. Schema and store: `self_serve_rank`, assignment `source`,
   `platform_tenant_plan_changes`; owner API and CLI
   (`--self-serve-rank N|none`).
2. Self-service API, scopes and the scheduled-change worker.
3. Hosted page, signed links, owner link minting.
4. `upgrade_url` on both refusals through the Auth RPC.
5. Docs.

## Rejected alternatives

- **Offer every plan.** Exposes negotiated and internal plans to every
  tenant.
- **Collect a card before a paid plan.** Tenants pay from invoiced
  statements; a card step would duplicate the owner's collection.
- **Every change at the next period.** An upgrade would not help a tenant
  that is being refused today.
- **Downgrades as future-dated rate cards.** Rate cards are price history,
  the request budget is not dated, and a later upgrade would have to undo
  a card that has not started. A pending change applied by the owner's
  path keeps one source of truth.
- **Let gateways mint links.** They would need apid's signing secret.
