# ADR 20261218100941 · Cohort membership changes on the event bus

- **Status:** proposed (owner decisions 2026-12-18)
- **Date:** 2026-12-18
- **Amends:** ADR 20261119102741 (cohorts), ADR-20261207230000 (platform
  events on the bus)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

Analytics cohorts (ADR 20261119102741 §3) are saved queries over product
events whose members are verified customers (platform tenants). Gregale
recomputes them hourly and on request, and flag rules target them. A cohort
is often a lifecycle state: "signed up but never activated", "power users",
"was active, quiet for 14 days". Owners want to act when a customer enters or
leaves one: email a nudge, open a support task, start a workflow. Today they
must poll the members list and diff it themselves.

Platform events (ADR-20261207230000) already put Gregale's own state changes
on the account's event bus, where subscriptions, workflows and the customer
mail product receive them. Cohorts are not one of those families.

## Decision

### 1. Source and types

Cohort membership changes publish to the bus as source `gregale.analytics`:

| Type | When | `data` |
|---|---|---|
| `cohort.entered` | a customer is a member after a refresh and was not before | `cohort_id`, `cohort` (key), `tenant_id` |
| `cohort.left` | a customer was a member before a refresh and is not after | `cohort_id`, `cohort`, `tenant_id` |
| `cohort.changed` | a refresh changed more members than the per-refresh cap | `cohort_id`, `cohort`, `entered`, `left` (counts), `published` (per-customer events sent), `truncated: true` |

Payloads follow ADR-20261207230000 §4: IDs and small facts, never a name or
email. Handlers read the customer from the platform tenant API.

Events of a cohort in a named environment carry that environment
(`environmentid`), so only its subscriptions receive them; a production
cohort's events carry none, like production's other platform events, and
only those reach workflows (§5 of the same ADR). A cohort belongs to an environment, not an
app, so events carry no producer.

`gregale.analytics` joins `platform_event_drops_unreceived`: an event nobody
receives is not kept, and cohort events do not count against plan event caps
(ADR-20261207230000 §2). A subscription created later cannot backfill them.

### 2. Opt-in per cohort (owner decision 1)

A cohort publishes only when its `events` setting is on: `gregale insight
cohort create … --events`, or `gregale insight cohort update KEY
--events=true|false` (`PATCH …/cohorts/{key}`). Existing cohorts stay
silent; turning events on publishes nothing by itself.

### 3. Silent baseline (owner decision 2)

A cohort's first computation publishes nothing: there is no earlier
membership to differ from. Turning events on publishes nothing either; the
next refresh is compared with the members the cohort already has. So only
changes after the baseline publish.

### 4. Published in the refresh transaction

The refresh replaces the member set in one transaction
(`ReplaceAnalyticsCohortMembers`). When events are on and the cohort has been
computed before, the same transaction first diffs the stored members against
the new set and publishes through `publish_platform_event`. A failed or
rolled-back refresh publishes nothing; a committed one always publishes.
MemStore mirrors this with `publishPlatformEventLocked`.

A truncated cohort keeps its lowest customer IDs (ADR 20261119102741 §3), so
a customer at the truncation boundary can enter and leave as others join.
That is what membership did; the events report it.

### 5. Cap and summary (owner decision 3)

At most `api.AnalyticsCohortEventsPerRefresh` (1,000) per-customer events
publish per refresh: entries first, then exits, each in customer ID order.
A refresh that changes more members also publishes one `cohort.changed` with
the full counts and `truncated: true`; handlers that need every customer read
the members list. A refresh within the cap publishes no summary.

## Consequences

- Lifecycle automation needs no polling: a workflow or subscription on
  `gregale.analytics` / `cohort.entered` reacts within one refresh (hourly,
  or about 15 seconds after `gregale insight cohort refresh`).
- A refresh with events on reads the old member set (at most the plan's
  member cap, 100,000 on Scale) and inserts at most 1,001 event rows, in the
  transaction it already runs.
- Events report membership as computed, including truncation-boundary churn.

## Slices

1. Migration (`analytics_cohorts.events`, `gregale.analytics` in
   `platform_event_drops_unreceived`), the diff and publish in Pg and
   MemStore, the API (`events` on create, `PATCH`), CLI, docs.

All behind the existing product analytics gate; nothing new to enable.

## Rejected alternatives

- Every cohort publishes: existing large cohorts would start emitting on
  release (owner decision 1).
- Initial members get `cohort.entered`: a burst for customers who were always
  members (owner decision 2).
- Per-customer events without a cap: one refresh of a 100,000-member cohort
  could publish 100,000 events (owner decision 3).
- Row triggers on `analytics_cohort_members`: the refresh deletes and
  reinserts every member, so every member would look like an exit and an
  entry.
