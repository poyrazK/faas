# ADR-20261224113000: Release approvals, freezes, schedules and gates join beta

- **Status:** accepted (owner decision 2026-12-24: the four move to beta
  together once `TestReleaseControls` passes on production; it passed 11 of 11
  steps that day with rc.421 on every production host)
- **Date:** 2026-12-24
- **Amends:** the tier of `release-approvals` (ADR-20261020085706),
  `deploy-freezes` (ADR-20261019071733), `scheduled-releases`
  (ADR-20261021152201) and `release-gates` (ADR-20261019071734)
- **Related:** ADR-1446 (safe releases), ADR-20261205155648 (protected
  environments), ADR-20261023115741 (capability tiers)

## Context

The four controls answer one question for a team: who may ship, and when.
They are documented on two customer pages and work together: a scheduled release checks freezes and approvals when it
starts, and a gate can roll back a release that was approved. All four passed
the metal drill on 2026-10-26 (`cmd/e2e/release_guards_drill_metal_test.go`).
Their catalog tier was still `preview`, which keeps a capability off for every
account an operator has not allowed. On production only the owner's account
had them, and no customer journey covered them.

## Decision

1. **One step to beta.** Freezes and scheduled releases are on every plan.
   Approvals and gates start at Hobby: an approval policy must notify a
   channel, and Free has no channels; every gate kind judges a signal Free
   does not have. Moving them one by one would leave
   customers with a freeze they may rely on and a schedule they may not.
2. **The gate is a production journey.** `TestReleaseControls` uses only the
   CLI and public URLs: a freeze refuses a release, is overridden with a
   reason and lifted; a scheduled release waits dark and starts; a gate on
   new error groups aborts a canary that serves no 5xx; a release waits for approval and is rejected.
   A key that can only deploy can neither lift the freeze nor remove the
   approval policy.
3. **An operator turns them on.** Beta makes a capability on by default, but
   production stores a flag row for each of the four with `default: false` and
   one allowed account, and a stored row wins over the tier. After the release
   an operator sets `default` to true for `release_approvals`,
   `release_gates`, `deploy_freezes` and `scheduled_releases`. Until then
   other accounts do not see them. No limit changes.
4. **The catalog links each control to its own section** instead of the
   general deploys page.

## Not in this step

- `alert-rollbacks` and `protection-baseline` stay in preview: they depend on
  alerting, not on these controls.
- SLO and synthetic gates stay in preview, with `custom-slos` and
  `synthetic-checks`. The customer page says so.
- Protected environments keep their own per-organization release.
- Approving a release needs a signed-in person, so the journey cannot do it.
  The metal drill covers an approval with a second account's session.

## Consequences

- The beta tier promises support for production-shaped use, so an
  incompatible change to these routes or commands now needs a deprecation.
- `sdk/openapi.yaml` and the generated SDKs carry the routes, because they
  include every beta capability.
