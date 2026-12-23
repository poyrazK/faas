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
  lifecycle events in the Auth app template (`AUTH_ORG_EVENTS=1`, which needs
  `AUTH_LIFECYCLE_EVENTS=1`). These are `auth.organization.created` and
  `auth.organization.deleted`, carrying the organization ID and slug only.
  Slugs never change, so there is no rename event. They come from a trigger
  on `gregale_auth.organizations` (template `sql/0032`), through the same
  outbox and producer path as `auth.user.*` (ADR-1190). It also stores the
  link (`PUT /v1/apps/{slug}/auth-customers`, table `auth_customer_links`)
  before the app restarts: this Auth app's organizations are customers.
- apid owns the link and is the only writer of tenants. The linker runs
  inside the app's `events:publish`, before the event is accepted, in one
  transaction under the account's tenant lock. A created organization gets a
  new tenant whose `external_ref` is the organization ID and whose name is
  the slug. A deleted one suspends its tenant (reversible, history kept),
  rather than offboarding it. An `external_ref` that already belongs to a
  tenant the link did not make is never adopted; the organization is
  reported as `conflict`. At the plan's tenant limit it is `over_limit`. A
  failure answers 503, so the outbox retries with the same key; applying
  again is idempotent. Each organization's outcome is kept in
  `auth_customer_orgs`, which outlives an unlink, so linking again resumes.
- Backfill needs no separate command: turning organization events on queues
  a created event for every existing organization once
  (`gregale_auth.set_organization_events`). Turning them off and on again
  retries organizations that waited.
- `gregale edge-rules create … --jwt-auth <auth-app> --customers auth-orgs`
  is shorthand for a JWT rule with `platform_tenant_external_ref_claim:
  org_id` and `platform_tenant_unresolved: pass`, so requests carry the
  active organization's tenant. `platform_tenant_unresolved` (`reject`, the
  default, or `pass`) is the stored mode; an N-1 gateway ignores it and
  rejects as before, which is safe.
- In `auth-orgs` mode, a verified token whose organization is not linked yet
  (the event is still in flight) passes **unattributed** instead of the
  current `403 platform_tenant_identity_rejected`. The signature was already
  checked, and a new organization's first request must not fail. It is
  counted as `gateway_edge_rule_match_total{kind="jwt",outcome="customer_link_pending"}`.
  Tokens with no `org_id` (the user acts in no organization) also pass
  unattributed. A suspended tenant is refused in both modes. Rules not in
  this mode keep today's rejection.

### 2. Users as digests

When a request passed a JWT rule, the gateway records `subject_digest`, an
HMAC of `sub` under a per-account key, on request telemetry, and Issues carries
it onto issue events alongside the tenant. Raw subjects, emails and names are
never stored. Issues impact gains `users` next to `customers`. Route customer
health and the 360 view show affected and active user counts. An owner looks a
user up by passing the raw `sub`, which apid digests to match. The digest does
not identify a person outside the account.

### 3. The Customer 360 view

`GET /v1/account/customers/{tenant}` (by UUID or `ref:<external_ref>`,
`?month=YYYY-MM`), `gregale api tenant overview --id|--external-ref`, a
ranked list (`--sort impact|cost|margin|revenue`) and a console page all
share one report for one UTC month. It is
owner-only and read-only, under the account's read and MFA policy, and
private no-store. It is assembled from existing stores, with no new copy:

| Part | Source |
| --- | --- |
| Identity | tenant (name, status, external ref), linked consumers, surfaces, Auth organization, Product Control plan and revision |
| Billing | open period usage priced by the tenant or app rate card, finalized statements and revisions |
| Health | per app, the tenant's error rate and compute time per request against the app's from every caller (hourly request analytics); `worse` at ≥ 1% and ≥ 2× the app's, `unknown` under 20 requests a side. Route customer health compares a canary deployment pair and stays on its own report |
| Issues | open issues whose verified customers include this tenant, newest first, with linked issues marked |
| Usage | requests, errors, `compute_ms`, response bytes, active users (digests) for the period |
| Cost and margin | see below |
| Flags | every enabled flag's evaluation for this tenant, as `flag inspect --customer-id` gives it |
| Experiments | the variant this tenant is assigned in each running experiment |
| Timeline | merged, newest first: issue first-seen and resolved, deployments of apps the tenant used, flag changes that change its evaluation, `product.customer.*` and `platform_tenant.*` events, statement finalization |

**Cost** is an estimate, labelled as one (`app_cost_by_request_time_share_v1`).
Each app's Gregale cost for the month is its net allocation in the account's
cost report (`GET /v1/account/financial/costs`, which already prices running
time at plan RAM + 8 MB, §4.7, after the plan allowance). The customer's share
is that cost times its `compute_ms` over the app's total request time from the
hourly request-analytics tier, rounded down and capped at the whole. The rest
is traffic no customer accounts for. An app with no recorded request time is
listed in `unshared_apps` and left out rather than guessed. Money is integer
millicents. **Margin** is revenue (the month's current statement revisions)
minus cost, shown only when both are in the same currency; otherwise both are
shown and no exchange rate is applied. A part that cannot be read is named in
`unavailable`, never shown as empty.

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

1. **360 read model.** 1a (built first): the endpoint and CLI with
   identity, plan, billing, usage, cost and margin, issues and a timeline of
   issues, deployments, plan changes and statements. 1b: health, flags and
   experiments, and the ranked list (`GET /v1/account/customers`,
   `gregale api tenant ranking list`; margin ranks lowest first). 1c: SLO burn,
   Product Control and `platform_tenant.*` events on the timeline (built),
   and the console page.

   As built, 1c reads the events from the audit log rather than the event
   bus, which keeps an event only while something receives it: the
   `platform_tenant.*` and `product.customer.*` records whose `tenant_id` is
   the customer (kind, time, and the app, plan or status they name; never the
   actor), up to `api.Customer360MaxActivity` (100) a month. SLO burn is the
   `alert_episodes` of `slo_burn_rate` and `slo_budget_burn` rules on the apps
   the customer used that opened or resolved in the month, up to
   `api.Customer360MaxSLOEpisodes` (50); each adds `slo.burn_started` and
   `slo.burn_ended` entries. A failed read names `activity` or `slo` in
   `unavailable`. The console page is left to the console's own change.
2. **Auth organization linking.** 2a (built): outbox events, the apid
   linker, backfill on enable, `--link-customers` and the status line on
   `gregale auth status`. 2b (built): the `--customers auth-orgs` edge rule
   mode and pass-unattributed.
3. **User digests.** 3a (built): the gateway hashes `sub` and apid keeps
   per-user minutes, user and affected-user counts per app in the 360
   view, and the user lookup. 3b (built): `identified_users` in issue
   impact. 3c (built): the same digest on exact request telemetry rows,
   so trace evidence also counts users. 3d (built): `users` and
   `affected_users` on each route customer health cohort, distinct digests
   on exact candidate rows; advisory, never part of a verdict.

   As built, 3a refines §2 in two places. The gateway does not hold the
   account key: it sends SHA-256 of `sub` (`subject_hash` on the usage
   event and outbox), and apid stores HMAC-SHA256 of that hash under the
   account's random key (`account_subject_keys`, created on first use, apid
   the only writer). The key is stored sealed to the account seal domain
   (`key_sealed`, ADR 20261022111812; owner decision 2026-12-10), so only
   apid can open it and derive a digest; without its sealer apid still bills
   usage but counts no users. The raw `sub` stays in gateway memory. The lookup
   takes `user_hash`, the SHA-256 the CLI computes from `--user SUB`, so a
   raw `sub` never travels in a URL that a proxy may log. Per-user minutes
   live in their own table, independent of opt-in request audit, and
   meterd deletes them after `api.PlatformTenantUserRetention` (90 days).

   In 3b a request audit row keeps the digest (`subject_digest`), and an
   issue event copies it (`verified_subject_digest`) only from the one audit
   row of its request that names the event's verified tenant; it is cleared
   whenever the tenant is. Issue impact counts distinct digests as
   `identified_users`.

   In 3c the gateway keeps the hash only on exact telemetry rows (a
   collapsed bucket row is not one request, so collapse clears it, as it
   clears the public request ID), and apid stores the digest
   (`request_telemetry.subject_digest`) only on single-request rows with a
   tenant, caching each account's key once the transaction that wrote it
   commits. An issue event whose request ID has no audit row takes the digest
   from its trace, when the trace has exactly one telemetry row, that row
   records one request and it names the event's tenant; an audit row without
   a user settles it, and the event counts no one. Requests that are neither audited nor
   kept as exact telemetry carry no user, so the count stays a lower bound.
4. **Issue links and notice:** 4a (built): `issue_customer_links`,
   `gregale debug issue customers link|unlink|list` and its endpoints,
   `linked_customers` on `issue.resolved`, and linked issues marked (and
   listed when the customer has no events of its own) in the 360 view. 4b
   (built): each `linked_customers` entry also names the customer's linked
   Auth app and organization (`auth_app_id`, `auth_org_id`) when it has one;
   the Auth app template serves `POST /admin/v1/orgs/{id}/notify` under a new
   admin key scope `members:notify`, mailing the organization's owners and
   admins (or the roles the request names) the `customer_update` email
   (`{{app}}` `{{email}}` `{{org}}` `{{title}}` `{{body}}`) through the
   owner's provider; and the `issue-resolved-notify-customers` starter calls
   it once per linked organization through a managed integration.

   As built, 4a refines §4 in two places. The command sits with the other
   issue commands as `gregale debug issue customers` rather than
   `gregale issue link`. The cap is `api.IssueCustomerLinksMax` (100): a
   `--customer` link that would pass it links nothing (`409` with the
   limit), and `--affected` links the customers with the most events first,
   as many as fit, and reports the rest as `skipped`.
   4b follows the template's existing route names: the endpoint is
   `/admin/v1/orgs/{id}/notify`, not `/admin/v1/organizations/{org}/notify`.
   A request's `idempotency_key` derives each recipient's provider key, so a
   retried workflow step sends nothing twice where the provider honours keys.

Each slice ships behind the `customer-360` capability (internal, under
`platform-tenants`; its platform flag is off by default) and adds a journey
in `tests/journeys` before beta. The endpoint stays out of the public OpenAPI
and SDK contracts until then, like the ADR-1712 overview.

## Amendments

### Amendment 1 (2026-12-17): plan fee in cost, unbilled request time, margin alert

Owner decisions 2026-12-17: a customer's cost is priced at the account's
effective rate, the split uses every request's execution time, margin stays
USD-to-USD, and an owner can be alerted when a customer loses money.

1. **Plan fee in cost (`app_cost_by_execution_share_plus_plan_fee_plus_ai_gateway_v3`).**
   v2 shared each app's net cost after the plan allowance, so while the
   account stayed within its allowance every customer cost $0 and the plan
   fee was nobody's. v3 adds the plan fee to the apps by their share of the
   month's compute: an app's cost is its net allocation plus
   `fee × app compute quantity ÷ account compute quantity`, rounded down,
   where `fee` is the account plan's monthly price
   (`api.MustLimitsFor(plan).PriceMillicents`), prorated to the elapsed part
   of the current month (`as_of − start` over the month's length) and whole
   for a closed month. Net compute is already allocated by compute quantity,
   so an app's compute cost is its GB-hours at the effective rate (plan fee
   plus overage, per GB-hour used). It is the list price: credits, discounts,
   add-ons and tax stay out, as in the cost report. An account with no
   compute in the month leaves the fee unallocated. The customer's share
   of an app is unchanged; `cost.plan_fee_millicents` reports the part of the
   cost that came from the fee.
2. **Execution time of unbilled requests.** The gateway measured execution
   time only for requests with billable units, so a customer's unbilled
   requests (refused or error responses that are not billed) did not count
   in its share. The usage event gains `unbilled_compute_ms` (proto field,
   optional), set from the same measurement when a tenant-attributed request
   carries no billable units; apid adds it to a new
   `platform_tenant_usage_minutes.unbilled_compute_ms` column (expand
   migration, default 0, `CHECK >= 0`). Billing never reads it: `compute_ms`
   and every rate card are unchanged. Customer 360 shares by
   `compute_ms + unbilled_compute_ms`. An older apid drops the field, so its
   minutes share by billed time only, as before.
3. **Negative margin alert.** A new alert metric,
   `negative_margin_customers`, counts the customers whose month-to-date
   margin (USD revenue minus USD cost, as the ranking computes it) is below
   zero; the preset "Customer margin negative" fires on `gt 0`. Customers
   billed in another currency have no margin and never count. Customers
   belong to the account, so a rule on any app counts them all, like
   `job_failures`; the rule is webhook-action only with windows `1h`, `6h`
   and `24h`. apid computes
   it, since it owns Customer 360: every `CustomerMarginCheckInterval` (1 h)
   it ranks the current month for each account whose plan has platform
   tenants and that has an enabled rule on the metric, records the pass in
   `customer_margin_checks` (account, month, `checked_at`, count) and
   replaces that account's rows in `customer_margin_negatives` (tenant,
   margin, cost, revenue). A ranking with a part unavailable or more
   customers than it lists records nothing, so it neither hides nor invents
   a loss. meterd's alert evaluator reads the
   count, and the notice lists up to `CustomerMarginAlertMaxListed` (5)
   customers, most negative first. A check older than two intervals reads as
   no data, so a stalled pass does not hold the alert open. Accounts without
   such a rule are never ranked.

Slices: (1) cost v3; (2) unbilled request time (proto, gateway, migration,
apid); (3) margin table, apid pass, meterd metric, preset, docs. All stay
behind the `customer-360` capability.
