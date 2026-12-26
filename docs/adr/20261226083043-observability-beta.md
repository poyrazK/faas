# ADR-20261226083043: Tracing, SLOs, synthetic checks and alert rollbacks join beta

- **Status:** proposed (owner decision 2026-12-26 on the scope; accepted once
  the journeys in point 2 pass on production)
- **Date:** 2026-12-26
- **Amends:** the tier of `tracing` (ADR-958), `custom-slos` (ADR-747),
  `synthetic-checks` (ADR-748), `alert-rollbacks` (ADR-605) and
  `production-debugger` (ADR-127)
- **Related:** ADR-20261224113000 (release controls beta),
  ADR-20261023115741 (capability tiers), ADR-20261115194000 (default emails)

## Context

The five capabilities take a customer from noticing a problem to undoing it: a
check or an SLO notices, an alert rolls the release back, and a trace shows
why. They were `preview`, which keeps them off for every account an operator
has not allowed; on production that is the owner's account only.

A review on 2026-12-24 found faults that made them unfit for customers:
checks were answered by the edge instead of the app, one failed request on a
quiet app could fire a burn alert, a failed rollback told nobody, and
automatic tracing recorded nothing for functions and apps built from a
Dockerfile. #9349 and #9350 fixed them; both are in v0.1.18-rc.423.

## Decision

1. **The five move together, on Hobby and above.** The plans do not change.
   `production-debugger` is included because it is where a customer reads a
   trace: `gregale debug requests` belongs to it.
2. **The gate is a set of production journeys**, run by the owner's account
   while the flags still limit the capabilities to it: `TestAlertRollback`,
   `TestAutomaticTracing`, `TestCustomMetricsSLOsAndSynthetics` and
   `TestDebugger`. A capability whose journey fails stays limited.
3. **An operator turns them on.** Production stores a flag row for each with
   `default: false` and one allowed account, and a stored row wins over the
   tier. After the journeys pass, an operator sets `default` to true for
   `tracing`, `guest_tracing`, `custom_slos`, `synthetic_checks`,
   `alert_rollbacks` and `production_debugger`. Tracing needs both of its
   rows: `tracing` releases the capability, `guest_tracing` lets an app turn
   the setting on.
4. **SLO and synthetic release gates join beta with them**, because the
   signals they judge do.

## Known limits, documented for customers

- An SLO cannot be edited, and alert rules and release gates cannot be moved
  to another one. It is replaced, and deleting the old SLO deletes its rules.
- A check sends no credentials and uses the Gregale hostname, so it cannot
  test an app behind Gregale's own authentication or a custom domain.
- `gregale debug requests replay` needs a mirror target, and
  `traffic-mirroring` is still in preview and starts at Pro, so the catalog
  no longer advertises replay. The other debugger commands do not.
- Python apps built from a Dockerfile or deployed as an image add
  OpenTelemetry themselves.

## Not in this step

- `protection-baseline` stays in preview. It would create SLOs, checks and
  alerts on its own, and a check wakes a parked app at the customer's cost.
- `log-search`, `anomaly-alerts` and custom metric history keep their tiers.

## Consequences

- An incompatible change to these routes or commands now needs a deprecation.
- `sdk/openapi.yaml` and the generated SDKs carry their routes.
- Between the release and the flag change, the public capability list says
  beta while other accounts are still refused.
