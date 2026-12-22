# ADR 20261217171317 · Flags target customers by tenant plan and reference

- **Status:** proposed (owner decisions 2026-12-17)
- **Date:** 2026-12-17
- **Amends:** ADR 20261114150000 (attribute targeting),
  ADR 20261119102741 (cohort targeting), ADR 20261119173702 (segments)
- **Builds on:** ADR-1307 (platform tenant plans), ADR-20261209093623
  (Customer 360)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

A flag's customer is the platform tenant the gateway verified for the
request (`X-Faas-Platform-Tenant-Id`). Rules already list customers by
UUID, name customer groups, bucket rollouts per customer (or per user with
`rollout_unit: subject`) and match gateway attributes (`gregale.country`,
`gregale.ua_family`, `gregale.cohort`) and application ones (`app.*`).

What a B2B owner cannot do without application code:

- roll a feature out to one tier of customers. The tenant's plan
  (ADR-1307) is known to Gregale but not to the flag rule; the app has to
  look it up and pass `app.plan` itself;
- name a customer the way the rest of Gregale does. Rules and groups take
  UUIDs only, while Customer 360, usage and the CLI accept
  `ref:EXTERNAL_REF`;
- see, on a customer's page, which flags it gets;
- ask whether an experiment's effect differs between plan tiers.

The owner chose before this record (2026-12-17): a gateway-stamped
`gregale.tenant_plan` attribute, `ref:` customer references in rules, a
Customer 360 flags block and experiment results split by plan. An
Application Auth organization attribute (`gregale.auth_org`) is deferred:
apps that link Auth organizations to tenants are covered by tenant
targeting, and others can pass `app.*`.

## Decision

### 1. `gregale.tenant_plan`

A new gateway attribute: the name of the tenant plan in effect for the
request's verified customer, the plan of its latest assignment whose
`effective_from` is not in the future, or `-` when it has none. It is
stamped as `X-Faas-Flag-Tenant-Plan`, cleared on ingress like the other
`X-Faas-Flag-*` headers, and read by the SDKs as `gregale.tenant_plan`.

- Rules use `in` and `not_in`; values are plan names (the
  `^[a-z0-9][a-z0-9-]{0,62}$` plan slug) or `-`. Saving a rule that names
  a plan the account does not have is refused with the missing name, so a
  typo does not silently match nobody.
- The gateway caches the value per customer for 60 s, like cohorts; a
  lookup that fails or exceeds 100 ms stamps nothing, so the attribute is
  missing and no `tenant_plan` condition matches. A plan assignment takes
  effect from the next minute (ADR-1307), so a minute of staleness is the
  same order as the assignment itself.
- SDKs advertise `tenant-plan-targeting-v1`. An older SDK refuses a
  whole bundle whose rule names an attribute it does not know, which would
  send every flag of the environment to its fallback. So, as for attribute
  targeting, the runtime endpoint answers `426
  flags_sdk_capability_required` to an SDK without the capability while an
  enabled flag uses `gregale.tenant_plan`, and the owner sees which update
  is needed.
- Renaming a plan changes what rules match. The plan API refuses a rename
  while a flag rule of the account names the plan, enabled or not (saving
  an environment checks every rule, and enabling a flag does not
  re-check), and says which flag. Restoring an older version is refused
  while it names a plan that no longer exists.
- Edge-routed flags (ADR-20261124212701) see the attribute too: the gateway
  adds it for a verified customer when it evaluates the route.
- The CLI's bare attribute name `tenant_plan` means `gregale.tenant_plan`,
  like `country`, `ua_family` and `cohort`.

### 2. `ref:EXTERNAL_REF` in rules

Rule `customers`, group members, the inspect endpoint's `customer_id` and
the CLI's `--customer` accept `ref:EXTERNAL_REF` next to UUIDs. apid
resolves each reference to the tenant's UUID when the configuration is
saved, so bundles, SDKs and evaluation are unchanged, and refuses a
reference that names no active tenant of the account. The stored
configuration and its history keep the UUID: a later change of the
tenant's reference does not move the rule.

### 3. Customer 360 flags block

The customer page already lists every enabled flag's decision for the
customer (ADR-20261209093623), evaluated with the customer alone. It now
evaluates with the customer's tenant plan as well, and marks a decision
`conditional` when a rule up to the deciding one depends on something the
page cannot know ahead of a request: a subject, or an attribute other than
the tenant plan (`gregale.country`, `gregale.ua_family`, `gregale.cohort`,
`app.*`). The shown value is then what a request matching none of those
rules gets.

### 4. Experiment results by plan

`GET …/experiments/{key}/results?segment=plan:NAME` splits a binary
customer experiment's results into the customers whose plan in effect now
is `NAME` and everyone else, with the same Benjamini–Hochberg adjustment
cohort segments use. `?segment=COHORT` is unchanged. The plan is read now,
not at exposure: a customer that changed plan mid-experiment counts under
its current plan, which the response states (`segment_basis:
"current_plan"`).

## Consequences

- Plan-tier rollouts need no application code, and owners name customers
  by reference everywhere.
- A request costs one more cached lookup in gatewayd-internal for verified
  customers; cache size is bounded like the cohort cache.
- Rule evaluation and bundle format are unchanged apart from a new
  attribute name; an environment that uses it needs current runtime SDKs,
  and older ones get a 426 that names the capability.
- Plan segments read the current plan, so a migration between tiers
  during an experiment blurs the split; the response says so.

## Slices

1. `gregale.tenant_plan`: flags attribute, gateway stamping, SDKs (Go,
   Node, Python), plan-name checks on save and rename, CLI, docs.
2. `ref:` customer references in rules, groups, inspect and CLI.
3. Customer 360 flags evaluated with the tenant plan, conditional marker.
4. Experiment results by plan.

All four land behind the existing flags feature gates; no new flag.

## Amendment 1 (2026-12-22): inspect knows the customer's plan and cohorts

On production the inspector explained `default` for a customer whose
requests were served by a `gregale.tenant_plan` rule: it only knew attributes
the caller typed. Cohort rules had the same gap. `inspect` now reads a
customer's plan in effect and cohorts, as the gateway stamps them, when a rule
of the configuration uses them; an attribute the caller supplies still wins.
Both are read now, also when an older configuration version is inspected.
