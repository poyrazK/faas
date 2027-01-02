# ADR-20261210122852: Feature flags, experiments and product analytics join beta

- **Status:** accepted with the flip change, after the checks below passed
  (proposed with owner decisions 2026-12-10: straight from internal to
  beta, every piece together, all plans with Free limited to flags, stable SDK
  imports)
- **Date:** 2026-12-10
- **Amends:** the tier of row 154 in `docs/ga-capability-inventory.md`; the
  maturity of `feature-flags`, `product-analytics`, `saved-insights` and
  `flag-notifications` in `pkg/productcap/catalog.json`
- **Related:** ADR-20261207194149 (Issues beta), ADR-20261209125254 (Data API
  beta), whose flip process this follows

## Context

Gregale's flags line is built and merged, and runs on production for the owner
account only. All four capabilities are `internal`, below preview:

- **Flags** (ADR-377, ADR-20261114150000): customer-aware flags with rules,
  attributes, sticky percentage rollouts, a kill switch and `flag inspect`,
  read at runtime by the Node, Python and Go SDKs. Staged rollouts with a
  guard metric (`flag rollout set --stages`, ADR-20261205221000).
- **Experiments** (ADR-20261115163113, ADR-20261116190208,
  ADR-20261119102741, ADR-20261119173702): `track()` conversions, sequential
  (mSPRT) results with CUPED, guardrails that stop a breaching variant,
  holdouts, layers and bandits.
- **Edge flag routing** (ADR-20261124212701): the gateway serves a variant's
  path for apps without an SDK.
- **Product analytics** (ADR-20261117084505, ADR-20261205221000,
  ADR-20261208165344): raw events with event series, funnels, retention,
  cohorts as flag targets and breakdowns by served variant. Events come from
  `track()`, ingest keys (`POST /v1/events`) and request events, and leave
  through download, daily bucket files and a signed webhook stream. Days past
  90 are sealed in the archive bucket.
- **Saved insights** (ADR-20261122190000) and **flag notifications**
  (ADR-20261125085913): saved queries with digests and alerts, and experiment
  decisions and a weekly flag digest sent to notification channels.

Production evidence so far (`TestFlagsAndExperiments` with the analytics flags
turned on for the owner only): 16/17 on 2026-12-08, and 18/19 on
2026-12-10 (rc.401). The one failure was the bucket file losing its gzip on
download, fixed by #8679 (unreleased). Cohort targeting took about 5 minutes on
both runs before the gateway applied a new cohort.

The plan quotas already decide what each plan can do: Free has 0 events a
month and 0 days of analytics retention; Hobby 100,000 and 30 days; Pro
1,000,000 and 90; Scale 5,000,000 and 365 (ADR-20261117084505 amendment 1).

## Decision

1. **Beta, all of it, in one step.** `feature-flags`, `product-analytics`,
   `saved-insights` and `flag-notifications` move from `internal` to `beta` in
   `pkg/productcap/catalog.json`. They are on for every account on their plans
   through the tier default; there is no preview stage. The platform flags
   follow: `customer_flags`, `edge_flags` and `flag_notifications` default on;
   `product_analytics` and `saved_insights` default on too; Free is kept out
   of analytics by its plan in the handlers (amendment 4). Edge flag routing ships as part of
   `feature-flags` and gets no capability of its own.
2. **Plans.**
   - **Free:** flags, rules, rollouts, `flag inspect`, edge routing and flag
     notifications. No experiments and no analytics, because there are no
     events to measure them with. Creating an experiment, an ingest key or a
     saved insight on Free answers `402 plan_feature_gated`: the limit is
     `FlagEventsPerMonth` (or `AnalyticsRetentionDays`), 0, and the upgrade
     link. Today an experiment can be created on Free and then never gets a
     conversion; the beta refuses it up front.
   - **Hobby, Pro, Scale:** everything, bounded by the existing per-plan
     quotas. No new limit is added.
3. **Stable SDK imports.** The flags clients move out of the preview entry
   points:
   - Node: `@gregale/sdk-node/flags` (from `@gregale/sdk-node/preview`);
   - Python: `gregale.flags` (from `gregale.preview`);
   - Go: package `flags` (from `preview`).

   The preview paths keep re-exporting the same names, marked deprecated, for
   at least one release cycle after the beta release, so existing code keeps
   working. The examples, templates, `gregale flag init` and the docs use the
   stable paths.
4. **Docs.** `docs/flags.md` (about 1,400 lines) splits like the Data API
   pages:
   - `docs/flags.md`: the task guide (quickstart, flags and rollouts,
     experiments, analytics, export, notifications, limits by plan);
   - `docs/flags-reference.md`: every command, setting, route, error code and
     limit;
   - `docs/ops/flags-operator-notes.md`: operator-only material, unpublished.

   Both new pages pass the published-page checks. Inventory row 154 moves to
   beta and gains the analytics, saved insights and notifications rows.
5. **The flip is a separate change.** The change that implements items 1–4
   lands only after every check below has passed. This ADR is then marked
   accepted.

## Checks before the flip

- A release containing #8679 (bucket files stay gzip) is live on production.
- On that release, these production journeys are green with the platform flags
  on for the owner, with no known-failure entries left for them:
  - `TestFlagsAndExperiments`, all 19 checks, including `export_to_bucket`;
  - `TestFeatureFlagsJourney`, `TestFlagsSDKs` and `TestFlagNotifications`;
  - a Free-plan account: flags and edge routing work, and experiment, ingest
    key and saved insight creation answer `402 plan_feature_gated`.
- The cold tier is checked before the flip by `TestAnalyticsColdTier`
  (`pkg/apid/apidserver`) passing on the released code, and on production
  once a day there is older than 90 (amendment 1).
- A production load run, approved by the owner before it starts, on a
  Scale-plan account. Evidence goes in
  `docs/ops/evidence/<date>-flags-analytics-prod-load/`. It shows:
  - runtime flag reads from many instances at once with no 5xx and the SDKs
    staying fresh;
  - `POST /v1/events` and `track()` at the ingest key's rate limit with no
    5xx, then `429` with `Retry-After` above it;
  - events over the monthly quota dropped and counted, never stored or billed;
  - event counts in series and export matching the events sent;
  - the control plane's Postgres staying healthy throughout.
- The cohort delay is measured. Either a new cohort applies at the gateway
  within 60 seconds, or the guide states the delay and its bound.
- The SDK packages with the stable paths are published (npm, PyPI, Go tag).
- The split pages exist, pass the docs checks, and are served at
  `https://gregale.dev/docs/flags` and `/docs/flags-reference`.
- No stored operator value on the five platform flags overrides the tier
  default once the flip is live (amendment 1).

## Consequences

- Every account gets flags on day one, including Free, which makes flags an
  on-ramp. Measurement starts at Hobby, where the event quota pays for it.
- Raw analytics events become customer data for every paid account. Postgres
  carries 90 hot days, bounded by the quotas (about 6.5 GB for a Scale
  environment at its cap); older days live in the archive bucket. Account
  export still does not include analytics events, and the guide says so.
- The quotas remain provisional until the financial model carries an
  analytics storage row (owner action); changing them later needs an
  amendment, as with any plan limit.
- The deprecated preview SDK paths have to be removed in a later release. A
  removal date goes in the release notes when the flip ships.
- Beta keeps the right to change command and API names. The stable SDK paths
  mean the runtime client's API (`variant`, `enabled`, `track`, `used`,
  middleware) is held to backward compatibility from the flip on.

## Amendment 1 (2026-12-15): cold tier and stored operator values

**Cold tier.** Ingest refuses events more than 24 hours old
(`FlagEventMaxAge`), and production's oldest analytics events are from
2026-12-08. So no production day can pass 90 days before about 2027-03-08,
and the production cold-tier check cannot run before the flip without writing
backdated rows into the production database by hand. The check splits:

- Before the flip: `TestAnalyticsColdTier` passes on the released code. It
  archives a day older than 90, serves its event chart and download from the
  archive, and answers `analytics_range_archived` to breakdowns.
- On production, after the first day passes 90 days (about 2027-03-08): that
  day is archived, its event chart and download still work, and breakdowns
  answer `analytics_range_archived`. This is a GA item for the capability.

**Stored operator values.** All five platform flags carry an operator value
from the owner-only trials (`default: false` plus an owner account rule). A
stored value wins over the catalog default, and no command deletes one, so
the flip would leave the features off for everyone but the owner. Writing the
new defaults earlier would release the features before the flip. The values
are therefore rewritten right after the release carrying the flip converges,
as one step of the flip, and the check reads them afterwards:

- all five flags: `default: true` (amendment 4 replaced the `beta-plans`
  rule that `product_analytics` and `saved_insights` had here).

The exact commands go in `docs/ops/flags-operator-notes.md` with the flip.


## Amendment 2 (2026-12-16): flag customers

**Problem.** Flag rules, rollouts and experiments match only a verified
customer: a request carrying a consumer key, whose consumer is linked to a
platform tenant. Customers are registered through routes and app settings
owned by `platform-tenants` and `api-consumers`. Both capabilities are
`internal` and cover API monetization (tenant plans, rate cards, statements,
credits, webhooks). After the flip, only the owner account could register
a customer for a rule to match.

**Decision.** A new capability, `flag-customers`, owns the customer basics
that flags need. It is a sub-feature of `feature-flags` with `inherits_flag`,
so it is released exactly when `feature-flags` is. It has no platform flag of
its own and adds no stored operator value to the flip. It moves to `beta`
with `feature-flags` in the flip. It owns:

- exact routes: tenant list, create, get and status update
  (`/v1/account/platform-tenants`, `/v1/account/platform-tenants/{}`),
  linking a consumer to a tenant
  (`/v1/account/platform-tenants/{}/consumers`), consumer list, create,
  get and revoke (`/v1/apps/{}/consumers`, `/v1/apps/{}/consumers/{}`),
  and consumer keys (`/v1/apps/{}/consumers/{}/keys`, `.../keys/{}`);
- the app settings `app.consumer_auth_mode` and
  `app.platform_tenant_required`, which move from `api-consumers` and
  `platform-tenants`;
- the CLI verbs `api tenant list|create|get|suspend|resume|consumer link` and
  `api consumer list|create|get|revoke|key list|key create|key revoke`.
  Help shows these verbs even while the rest of `api tenant` and
  `api consumer` is hidden.

Everything else under those paths, including tenant billing, plans, holds,
credits, usage, statements, credentials, access tokens, webhooks and consumer
usage, stays with `platform-tenants` and `api-consumers` and stays
`internal`; bulk onboarding (`/v1/account/platform-tenants/apply`) is
pinned to `platform-tenants` by its own exact route. Production release
acceptance checks consumer auth when `flag-customers` is released, instead of
`api-consumers`, and skips it when an apid of the previous release still
refuses the setting with `capability_not_released`.

**Free.** Tenant and consumer key creation are bounded by
`ConsumerKeysPerAccount` and `ConsumerKeysPerApp`, which are 0 on Free. Free
therefore still cannot register a customer, and its rules match no one,
until the owner decides on a Free quota. Changing that quota is a plan limit
change in `pkg/api/limits.go` and needs its own amendment (amendment 3 sets it).

## Amendment 3 (2026-12-16): Free registers flag customers

**Decision (owner, 2026-12-16).** Free gets a small consumer key quota:
`ConsumerKeysPerApp` 10 and `ConsumerKeysPerAccount` 10 in
`pkg/api/limits.go`. Platform tenant creation is bounded by the
per-account number, so Free can also register up to 10 tenants. With this
quota, a Free account can register the customers its flag rules target.

**Plan predicate split.** Until now, `ConsumerKeysPerApp() > 0` meant "the
plan includes everything built on consumers". A new plan limit,
`APIProductsAllowed` (false on Free, true on Hobby, Pro and Scale), now
gates the API products:

- monetization: plans, rate cards, usage, statements, billing runs and
  consumer trials;
- API sandboxes and partners;
- tenant credentials, policies, usage and the other tenant extras;
- consumer signup and controls;
- Gregale Auth organization sync and durable entities scoped to a tenant;
- product onboarding.

The flag-customer basics stay on the consumer key quota, so Free has them:

- consumer and key CRUD;
- tenant create, list, get and status update;
- linking a consumer to a tenant;
- the `consumer_auth_mode` and `platform_tenant_required` app settings,
  including `platform_tenant_required` in a repo-scan plan.

These are the routes and settings `flag-customers` owns (amendment 2).

**Lifetime caps (owner, 2026-12-17).** Tenants and consumers are never
hard-deleted. Suspending a tenant or revoking a consumer keeps its row, and
Free cannot reach tenant offboarding, which is an API product. Free's caps
therefore count every row, so they last the life of the account:

- 10 tenants, as tenant creation already counts;
- 50 API consumers, with revoked ones included, under a new limit
  `APIConsumersPerAccount`. Plans with API products have no consumer cap.
  Creating past the cap answers `403 plan_api_consumer_quota_reached` with
  the limit and observed count.

Upgrading lifts both caps. Hard delete of tenants and consumers is a
separate follow-up.

Tenant-scoped durable entity calls stay an API product: on Free, a call
naming a tenant is refused even though the tenant exists.

Refusals of API products on Free keep the stable code
`consumer_keys_not_allowed` (402), so existing clients don't break. The
title and detail now say the plan lacks API products rather than consumer
keys. Exceeding the 10-key quota answers
`403 plan_consumer_key_quota_reached`, as on the other plans.

## Amendment 4 (2026-12-20): analytics flags on for every plan

Review of the flip found that a plan rule on `product_analytics` and
`saved_insights` breaks two things:

- apid's route gate answers a capability whose flag is off with a missing
  route (404). A plan rule that leaves the flags off for Free therefore hides
  the saved insight routes from Free, and creating one answers 404, not the
  `402 plan_feature_gated` decision 2 requires.
- The published API reference (`/docs`, the anonymous spec) leaves out every
  capability that is not on for an account no rule names, so both
  capabilities would vanish from it while the SDKs and guide document them.

So both flags default on for every plan, like the other three, and act only
as kill switches. Free is kept out by its plan in the handlers, as decision 2
already specifies: creating an ingest key or a saved insight answers `402
plan_feature_gated`, and every query answers `422` because Free keeps no
events. The capability catalog still lists the two capabilities on Hobby, Pro
and Scale only.

## Amendment 5 (2027-01-01): a small event allowance for Free

**Decision (owner, 2027-01-01).** Free gets 10,000 events a month, kept for 7
days. An event takes 432 to 768 bytes with its indexes, so all 465 active Free
accounts at their full quota hold under 1 GB, and 5,000 such accounts 5 to 9
GB, before backups.

- **Free gets:** events, trends, funnels, retention, dashboards, ingest keys,
  saved insights and deploy comparisons.
- **Paid plans only** (`AdvancedAnalyticsAllowed`, `402 plan_feature_gated`):
  experiments, cohorts, user profiles, exports, and release reviews, monitors
  and recovery. Experiments and release reviews count who saw a flag from
  request telemetry, which Free does not have, so an experiment there would
  never get a participant.
- **Switch.** The numbers are in `pkg/api/limits.go`, but Free gets them only
  while the platform flag `free_product_analytics` is on (default off). Off,
  decision 2 and amendment 4 apply unchanged, except that events an account
  stored on a paid plan stay 7 days after a downgrade instead of going at once.
