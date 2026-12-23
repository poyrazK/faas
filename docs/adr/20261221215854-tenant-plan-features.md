# ADR 20261221215854 · Tenant plans include named features

- **Status:** accepted 2026-12-22 (owner decisions)
- **Date:** 2026-12-22
- **Amends:** ADR-1307 (platform tenant plans), ADR-247 (platform tenant
  self-service), ADR-20261219084814 (tenants change their own plan)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

A platform owner sells their product in tiers. A tenant plan (ADR-1307)
says what a tier costs, how many requests it allows and how much AI it may
use. It cannot say what the tier includes. "Exports are Pro only" is a check
the owner writes in every handler, against plan names they keep in step by
hand, and its refusal does not lead to the upgrade page that
ADR-20261219084814 added.

Two neighbours do not fill this gap:

- **Product Control** plans grant features, but a feature there is an
  Operation, checked when a customer starts it. An ordinary route or a
  button has nothing.
- **Flags** can target `gregale.tenant_plan`, but they are documented as
  behaviour, not paid access: the app must check them, and an SDK that
  cannot read one falls back to a default.

## Decision

### 1. Features are named; plans include them (owner decision 1)

An account has a catalog of features: a `key` (lowercase letters, digits,
`-` and `_`, up to 40 characters, fixed once created) and a display `name`.
At most `PlatformTenantFeaturesMax` (50) per account.

A tenant plan gains `features`:

| Value | Meaning |
|---|---|
| null (the default, and every existing plan) | The plan does not restrict features: all are allowed |
| `[]` | Includes none |
| `["exports", "sso"]` | Includes these |

On update, null clears the list and a missing key keeps it, as with the AI
terms, so an older client cannot open up a restricted plan by editing its
price. A feature that a plan or route uses cannot be deleted
(`409 platform_tenant_feature_in_use`).

### 2. Routes require features

A feature route says that an app's requests on a path need a feature:
`{app, method (optional), path, feature}`. Paths use the edge rules' glob
syntax and matcher. At most `PlatformTenantFeatureRoutesPerAppMax` (100)
per app.

- Every feature route that matches must be satisfied, so `/api/**` → `api`
  with `/api/exports/**` → `exports` needs both. Order never matters.
- Matching uses the path the client sent and, after a rewrite, the rewritten
  path too, as access gates do (`matchEdgeGates`). A rewrite cannot step
  around a feature.
- A route for `GET` covers `HEAD`. When a rule overrides the method, both
  methods are matched.

### 3. What a customer has

A customer's features are those of its plan in effect, plus its grants (§4).
The plan in effect is the latest assignment whose `effective_from` has
passed, as flag targeting and AI limits read it.

- **No plan: everything is allowed** (owner decision 2). Adding a feature
  route cannot break customers who have no plan, or whose plan has no
  `features`.
- **Features follow the plan in force** (owner decision 3). An upgrade adds
  them when it takes effect. A self-serve downgrade is already scheduled for
  the next UTC month, so features stay until then; an owner's own move takes
  effect from the next minute. There is no further grace period.
- Editing a plan's features changes them for every customer on it, with no
  re-assignment, like AI limits.

### 4. Grants (owner decision 4)

An owner can grant one customer a feature its plan does not include, with an
optional `expires_at`. The grant records who made it and when, and creating
and removing it are audited. A grant outlives plan changes. It only adds:
there is no way to take one feature from one customer. After `expires_at`
the grant stops counting at once, without a worker; its row stays as history.

### 5. The gateway enforces it

The check runs in `enforceTrafficRates`, after the customer is
authenticated and before the consumer plan and tenant budget count the
request. A refused request is therefore not billed, uses no budget, does not
wake the app and is never answered from the edge cache.

The refusal is `403 tenant_feature_not_included` with `feature`, and
`upgrade_url` when the customer may change its own plan and a higher ranked
plan in its currency includes the missing features. Otherwise the field is
left out: a link that would not unlock the feature is worse than none.
`TenantUpgradeLink` gains an optional `features` field for this; an apid
that does not know it is not trusted to answer for a feature, so its reply
must echo the features it checked.

The check applies to requests with a verified customer. **It is not
authentication:** an anonymous request on a feature route is not refused.
Owners who need a customer on every request set `platform_tenant_required`,
and setting a feature route on an app without it returns a
warning.

Feature routes are cached per app for up to 30 seconds. Each customer's
features are cached for up to 30 seconds. Before refusing, the gateway
re-reads an entry older than 5 seconds, so an upgrade works within seconds
of taking effect. When the store cannot be read, an entry is used for up to
10 minutes; without one, a feature route answers
`503 tenant_features_unavailable`, as the tenant budget does. Other routes
are not affected while the gateway has the app's route list. A gateway that
never read it cannot tell which routes need a feature, so it answers `503` to
the app's verified customers on every route, and asks again within a second.

A pull request preview accepts its production app's customers, so that app's
feature routes apply to it too. A CORS preflight is checked like any request:
browsers send it without a key, so it has a customer only on a customer's own
hostname, and a client could otherwise shape any request like one.

Upgraded connections and streams are checked when they open. Asynchronous
requests are checked when they are accepted, not when they run. App-to-app
calls inside the account are not checked.

### 6. The app can ask

Requests with a verified customer carry `X-Faas-Platform-Tenant-Features`:
a comma-separated list, `*` when nothing is restricted, or `-` when the
customer has none. Asynchronous runs carry it too; app-to-app calls do not.
The gateway removes any value the client sent. If the features cannot be read,
the header is absent. The SDKs add `tenantHasFeature(request, "exports")`, which is
true for `*`, and false when the header is absent.

Outside a request, the owner reads
`GET /v1/account/platform-tenants/{id}/features`: each feature with whether
it is allowed and why (`plan`, `grant` or `unrestricted`). A customer reads
its own with `GET /v1/platform-tenant-self/features`. That uses the existing
`platform_tenant:plan:read` scope, because a customer's features are part of
its plan, and never shows who made a grant. It lists the features the customer
has and those that a plan it can pick would add; the owner's other feature
names stay private. The offered plans in
`GET /v1/platform-tenant-self/plan` and the hosted upgrade page list their
features by name.

### 7. Availability

All of this is part of API monetization (ADR-20261018090210). While that is
off for an account, the gateway does not enforce feature routes and does not
send the header.

## Consequences

- A tier can say what it includes, and hitting a locked feature leads to the
  plan that unlocks it, with no code in the app.
- Nothing changes for existing accounts until an owner both adds a feature
  route and gives a plan a feature list.
- A plan without `features` allows everything, so an owner who gates a route
  but forgets to list features on the Free plan gives the feature away.
  Creating a feature route therefore returns the plans that do not restrict
  features, and the CLI prints them.
- During a rolling release an N-1 gateway ignores feature routes, so
  enforcement starts only once every gateway runs the new version. The docs
  tell owners to keep their own checks until they have seen a refusal.
- Product Control keeps its own grants for Operations. A route used to start
  one can also need a feature; both checks apply.

## Slices

1. Schema and store: catalog, plan `features`, feature routes, grants and the
   effective-features read; limits.
2. Owner API and CLI (`gregale api tenant feature`, `… plan update
   --features`, `… feature grant`), audit.
3. Gateway enforcement, the refusal with `upgrade_url`, and the header.
4. Tenant self-service reads, the upgrade page, SDK helpers.
5. Docs and a journey: a locked route refuses, an upgrade unlocks it.

## Rejected alternatives

- **Routes listed on plans.** A button is not a route, and every route change
  would mean editing every plan.
- **Refuse customers without a plan.** Adding the first feature route would
  lock out every customer an owner has not yet put on a plan.
- **Build on flags.** A flag is allowed to fall back to a default when it
  cannot be read; paid access is not. Flag edits would become billing edits.
- **Merge with Product Control features.** Those are bound to an Operation,
  its prices and its monthly starts, and Product Control is internal.
- **402 instead of 403.** `402` already means money is owed (overdue
  invoices and spend caps). Here the customer owes nothing.
- **Fail open when features cannot be read.** Anyone able to slow the store
  would unlock paid features, and the tenant budget on the same path already
  fails closed.
