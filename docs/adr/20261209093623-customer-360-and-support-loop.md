# ADR-20261209093623 · Customer 360 and the support loop

- **Status:** proposed (owner decisions 2026-12-09).
- **Date:** 2026-12-09
- **Extends:** platform tenants (ADR-293, ADR-334, ADR-1310 tenant resource
  pricing), JWT tenant attribution (migration 20260925164940631), ADR-1190
  (Application Auth: organizations, lifecycle events), ADR-1712 (Product
  Control customer overview), Issues customer impact, route customer health,
  flags customer rules, ADR-20261207230000 (platform events on the bus) and
  its workflow starters.

## Context

An owner's customer already exists in many places, but no one place shows it:

- **Platform tenants** are the account-level customer. Consumer keys,
  surfaces and JWT rules with `platform_tenant_external_ref_claim` attribute
  requests to them, and they carry usage minutes (`request_count`,
  `compute_ms`, `response_bytes`), rate cards and statements.
- **Issues** count *verified customers* per issue from
  `request_telemetry.platform_tenant_id`, request audit rows and invocations.
  A JWT-rule tenant reaches `Authenticated.PlatformTenantID`
  (`pkg/gateway/platform_tenant_jwt.go`), so it already counts. Apps that
  verify their own users show impact as `unavailable`.
- **Route customer health** groups regressions by tenant or consumer.
- **Flags** target tenants (`customers`, groups) and, inside one, subjects.
  `flag inspect --customer-id` evaluates one tenant.
- **Product Control** customers are tenants (plan, revision, activation,
  ADR-1712 overview, `product.customer.*` events).
- **Gregale Auth** organizations are the natural customer of a B2B app on
  Gregale, but they live in the owner's database and never become tenants,
  so none of the above sees them unless the owner creates a tenant per
  organization by hand and keeps it in step.
- Tenant pricing records what the owner charges. Nothing estimates what a
  customer costs the owner on Gregale, so there is no margin.
- Customer support for the owner's customers has no link from an issue to
  the customers it hurt, and no way to tell them it is fixed.

## Decision

Owner decisions (2026-12-09):

1. **The platform tenant is the customer key.** API consumers, surfaces,
   Product Control customers and Gregale Auth organizations link to it.
   There is no second customer table.
2. **Auth organizations and users count.** Edge-verified Gregale Auth tokens
   attribute requests to the organization's tenant. The user is recorded only
   as a keyed digest. Both count as verified for Issues impact, route customer
   health and flags.
3. **The view holds four parts:** identity, plan and billing; health and
   issues; usage, cost and margin; flags, experiments and timeline.
4. **Support is link and notify.** Owners link an issue to the customers it
   affects. When the issue resolves, Gregale notifies those customers through
   their Auth app's messaging. There is no inbox or ticket desk.

### 1. Auth organizations become tenants

- `gregale auth config <auth-app> --link-customers on` turns on organization
  lifecycle events in the Auth app template. These are `auth.organization.created`,
  `auth.organization.renamed` and `auth.organization.deleted`, carrying the
  organization ID and slug only. They come from `record_org_event`, through
  the same outbox and producer path as `auth.user.*` (ADR-1190). It also stores
  the link on the account: this Auth app's organizations are customers.
- apid owns the link and is the only writer of tenants. A linker consumes those
  events and creates, renames or offboards a tenant whose `external_ref` is
  the organization ID and whose name is the slug. An `external_ref` that
  already belongs to another tenant is never adopted. The link is reported
  as `conflict`.
- `gregale customers link-auth <auth-app>` backfills existing organizations
  through the Auth app's admin API, and is idempotent.
- `gregale edge-rules create … --jwt-auth <auth-app> --customers auth-orgs`
  is shorthand for a JWT rule with `platform_tenant_external_ref_claim:
  org_id`, so requests carry the active organization's tenant.
- In `auth-orgs` mode, a verified token whose organization is not linked yet
  (the event is still in flight) passes **unattributed** instead of the
  current `403 platform_tenant_identity_rejected`. The signature was already
  checked, and a new organization's first request must not fail. It is
  counted as `customer_link_pending`. Tokens with no `org_id` (the user acts
  in no organization) also pass unattributed. Rules not in this mode keep
  today's rejection.

### 2. Users as digests

When a request passed a JWT rule, the gateway records `subject_digest`, an
HMAC of `sub` under a per-account key, on request telemetry, and Issues carries
it onto issue events alongside the tenant. Raw subjects, emails and names are
never stored. Issues impact gains `users` next to `customers`. Route customer
health and the 360 view show affected and active user counts. An owner looks a
user up by passing the raw `sub`, which apid digests to match. The digest does
not identify a person outside the account.

### 3. The Customer 360 view

`GET /v1/account/customers/{tenant}` (by UUID or `ref:<external_ref>`),
`gregale customers show <id|ref>`, `gregale customers list --sort
impact|cost|margin|revenue`, and a console page all share one report. It is
owner-only and read-only, under the account's read and MFA policy, and
private no-store. It is assembled from existing stores, with no new copy:

| Part | Source |
| --- | --- |
| Identity | tenant (name, status, external ref), linked consumers, surfaces, Auth organization, Product Control plan and revision |
| Billing | open period usage priced by the tenant or app rate card, finalized statements and revisions |
| Health | per-app route customer health for this tenant, SLO burn on its routes |
| Issues | open issues whose verified customers include this tenant, newest first, with linked issues marked |
| Usage | requests, errors, `compute_ms`, response bytes, active users (digests) for the period |
| Cost and margin | see below |
| Flags | every enabled flag's evaluation for this tenant, as `flag inspect --customer-id` gives it |
| Experiments | the variant this tenant is assigned in each running experiment |
| Timeline | merged, newest first: issue first-seen and resolved, deployments of apps the tenant used, flag changes that change its evaluation, `product.customer.*` and `platform_tenant.*` events, statement finalization |

**Cost** is an estimate, labelled as one. For each app and UTC hour, the
app's billed GB-hours (plan RAM + 8 MB per running second, §4.7) are shared
across tenants in proportion to their `compute_ms`, and priced at the account
plan's overage rate. Money is integer millicents. The share no tenant
accounts for is shown as `unattributed`. **Margin** is revenue minus cost, shown
only when both are in the same currency; otherwise both are shown and no
exchange rate is applied.

### 4. Issue links and the resolved notice

- `gregale issue link <issue> --customer <id|ref>…` and `--affected` (link
  every verified customer the issue has hurt so far) write
  `issue_customer_links`, owned by apid. `issue unlink` removes one. Linking
  needs an issue write permission; each issue has a cap in
  `pkg/api/limits.go`.
- The `issue.resolved` platform event gains `linked_customers`: tenant IDs and
  external refs, which are IDs only.
- The Auth app template gains `POST /admin/v1/organizations/{org}/notify`
  (`members:notify` admin key scope) and an email type `customer_update`
  (`{{app}}` `{{org}}` `{{title}}` `{{body}}`), sent to the organization's
  owners and admins, or to roles the owner names, through the owner's own
  email provider. Gregale stores no recipient addresses.
- A new workflow starter, `issue-resolved-notify-customers`, triggers on
  `gregale.issues/issue.resolved`. For each linked customer with an Auth
  organization, it calls that endpoint. Owners edit the wording in the
  starter, and the workflow's attempts are the delivery record.

## Consequences

- One customer key keeps Issues, health, flags, pricing and Product Control
  consistent without new identity plumbing; Auth-based B2B apps get customer
  impact instead of `unavailable`.
- Passing unattributed in `auth-orgs` mode trades a short attribution gap for
  never failing a new organization's requests; tenant prices and caps do not
  apply until the link lands.
- The cost estimate is an allocation, not a bill. It is good enough to rank
  customers by margin, and its label must say so.
- The notice rides the owner's Auth app and email provider, so Gregale sends
  no mail and keeps no addresses.

## Slices

1. **360 read model:** the endpoint, CLI and console over existing data
   (identity, billing, health, issues, usage, flags, experiments, timeline),
   with cost and margin.
2. **Auth organization linking:** outbox events, the apid linker,
   `link-auth` backfill, the `--customers auth-orgs` edge rule mode and
   pass-unattributed.
3. **User digests:** gateway telemetry column (expand), Issues `users`
   impact, user counts in health and 360.
4. **Issue links and notice:** `issue_customer_links`, `issue link|unlink`,
   `linked_customers` on `issue.resolved`, the Auth notify endpoint and
   email type, and the starter.

Each slice ships behind the `customer_360` flag (default off) and adds a
journey in `tests/journeys` before beta.
