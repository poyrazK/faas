# ADR-20261207230000 · Platform events on the event bus

- **Status:** accepted (owner decisions 2026-12-07).
- **Date:** 2026-12-07
- **Extends:** ADR-614 (platform event sources, amendment 2026-11-13: unreceived
  object events are not kept), ADR-20261104120000 (event environments),
  ADR-20261025211616 (producer reach), ADR-20261107190000 (stored workflows
  accept `gregale.*` triggers).

## Context

The event bus (subscriptions, stored-workflow event triggers, replay, schemas,
dead letters) only sees a few platform sources: `gregale.storage` (object
writes), `gregale.github`, `gregale.api`, `gregale.send` and
`gregale.commit.*`. Application Auth already publishes `auth.user.*` from its
Auth app's own source.

Everything else Gregale knows about a customer's resources reaches them only
as an account outbound webhook (`deployment.*`, `issue.*`, `app.*`,
`job.finished`: an HTTP post with no subscription, filter, replay or workflow
trigger) or not at all: Product Control customer lifecycle (signup, trial
outcome, payment method, overdue holds), alert episodes, budgets, managed
Postgres state and custom domains are audit rows only.

So a customer who wants "when a deploy fails, open a ticket", "when a customer
converts from trial, provision their workspace" or "when the database restore
finishes, run the smoke test" writes glue: a webhook receiver app, signature
checks, retries. Gregale runs both ends; it should be one subscription.

## Decision

### 1. Every family is published (owner decision 1)

Gregale publishes these sources to the account's event bus. Event types reuse
the outbound-webhook names where one exists.

| Source | Types | Published from |
|---|---|---|
| `gregale.deployments` | `deployment.live`, `deployment.failed`, `rollout.completed`, `rollout.aborted` | `deployments` status / rollout_state change |
| `gregale.builds` | `build.succeeded`, `build.failed` | `builds` status change |
| `gregale.apps` | `app.parked`, `app.woken` | `app_park_transitions` / `app_wake_transitions` completing |
| `gregale.jobs` | `job.run_finished` | `job_runs` reaching a terminal `aggregate_status` |
| `gregale.issues` | `issue.created`, `issue.regressed`, `issue.resolved`, `issue.reopened`, `issue.assigned`, `issue.ignored` | `app_issues` insert, state, regression count and assignee changes |
| `gregale.product` | `product.customer.created`, `.plan_changed`, `.trial_converted`, `.trial_fell_back`, `.payment_method_saved`, `.payment_method_removed`, `.suspended`, `.unsuspended`, `.overdue_blocked`, `.overdue_unblocked` | `product_control_customers` and `product_control_overdue_holds` writes |
| `gregale.alerts` | `alert.opened`, `alert.resolved` | `alert_episodes` open / resolve |
| `gregale.budgets` | `budget.threshold_crossed`, `budget.stopped` | `financial_budget_alerts` / `financial_budget_stops` inserts |
| `gregale.postgres` | `postgres.ready`, `postgres.failed`, `postgres.deleted` | `managed_postgres_databases` state change |
| `gregale.domains` | `domain.verified`, `domain.certificate_issued`, `domain.certificate_failed` | `custom_domains` verification and certificate state |

Not published yet: `app.health_changed` (health assessments are computed,
not stored as a transition, so there is no transaction to publish from),
Issues alert-policy thresholds (alert policies already notify), and a
`postgres.restored` event (a restore is a database operation, not a state of
the database row).

Issues and managed Postgres have no MemStore implementation, so they
publish from Postgres only; every other family is mirrored in MemStore.

### 2. Receipts like `gregale.storage`, outside plan caps (owner decision 2)

A platform event is kept only when a subscription or workflow receives it at
publish time. `enqueue_event_fanout` already exempts every `gregale.*` source
from the plan's retained-event caps; it now also drops an unreceived event for
every source in §1 (the 2026-11-13 rule, widened), through one SQL function,
`platform_event_drops_unreceived(source)`, so a family is added by changing that
function. `gregale.github`, `gregale.api`, `gregale.send` and `gregale.commit.*`
keep their rows: their publish acceptance and receipts read them.

Consequence, stated in the docs: a subscription created later cannot replay or
backfill platform events nobody received.

### 3. Published in the transaction of the change

A platform event is an `events` row of kind `event.published`, inserted in the
same transaction as the state change that caused it (as object events are,
`pkg/state/object_events.go`). Producers that change state in SQL triggers
publish from those triggers through `publish_platform_event(account, source,
id, type, data, environment, producer)`; MemStore mirrors each with
`publishPlatformEventLocked`. A rolled-back change publishes nothing; a
committed one always publishes.

Rejected: projecting audit rows. Audit is best-effort and written after the
commit (`pkg/audit`), so a crash in between loses the event, and audit data
carries actor detail an event must not.

The event `id` is a fresh UUID per transition: a deployment can go live
twice (a rollback returns traffic to it), and each transition is an event. A
rolled-back transaction publishes nothing, so no deterministic ID is needed to
drop retries.

### 4. IDs and small facts only (owner decision 4)

`data` carries resource identifiers (`app_id`, `deployment_id`, `tenant_id`, a
custom domain's hostname, …), the
new state and short machine facts (error code, plan slug, threshold). Never an
email address, name, postal address, billing detail or free text written by a
person. Handlers read the rest from the API. This is the Application Auth
lifecycle rule.

### 5. Environment and company

An event of a resource that belongs to a project environment carries that
environment (`environmentid`): only that environment's subscriptions receive
it, and only production events reach workflows (ADR-20261104120000). A
resource bound to the production environment's own row (a domain, an alert
rule) is production's and carries none. A stage deployment or build whose
scope resolves no project environment publishes nothing: unstamped, it would
reach production. An app's
event carries `producer: app:<app id>` so fanout keeps it inside the app's
company (ADR-20261025211616). Account-level resources (budgets, managed
Postgres owned by the account) carry no producer.

### 6. Outbound webhooks stay (owner decision 3)

Account and app outbound webhooks are unchanged. The bus is a second path.
Rebuilding webhooks as a bus subscription kind is a separate decision.

## Slices

1. **Core + deployments.** `publish_platform_event`,
   `platform_event_drops_unreceived`, the MemStore twin, `gregale.deployments`,
   docs (events reference: platform sources).
2. `gregale.product`.
3. `gregale.issues`, `gregale.jobs`, `gregale.builds`.
4. `gregale.apps`, `gregale.alerts`, `gregale.budgets`.
5. `gregale.postgres`, `gregale.domains`.

Slice 1 is migration `20261207230000100`; slices 2–5 are
`20261208000000100`, a `NO TRANSACTION` migration because its triggers touch
twelve tables.

## Consequences

- Stored workflows and subscriptions can react to Gregale itself with no
  receiver app; Product Control owners can automate customer lifecycle.
- Unsubscribed families cost one function call and nothing stored.
- Each family adds a trigger change and a MemStore mirror; the parity tests
  between stores cover both.
- Busy families (`app.parked`, `app.woken`) can be expensive for an account
  that subscribes to them; they count toward nothing but delivery work.

## Rejected alternatives

- **Audit projection** (§3).
- **Full receipts** for platform events (replay/backfill): storage for every
  platform transition of every account, paid by Gregale.
- **Webhooks ride the bus** in this work: bigger, touches a beta feature.
- **Full resource snapshots** in `data`: personal data in stored receipts.
