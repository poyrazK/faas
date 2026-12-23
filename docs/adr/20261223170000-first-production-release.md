# ADR-20261223170000: Start a project's first production release

Date: 2026-12-23
Status: Proposed

## Context

A project release set (docs/service-release-graphs.md) switches all of a
project's apps together. `gregale deploy --project --atomic`, environment
promotion with verification and pending project members
(ADR-20261219113705 amendment 4) all need an active production release set.

A customer cannot create the first one in the documented way. Checked on
production (rc.420, 2026-12-23):

- A project deploy stores its deployments under scope `default`, also with
  `--env production` (`applyBuildsForAddedChangedOrdered` rewrites it unless
  the deploy is atomic).
- Publishing a production release set takes only deployments with scope
  `production` (`RetainedReleaseMemberDeploymentForUpdate`), and answers 409.
- An atomic deploy does store scope `production`, but refuses to start
  without an active release set.

Before that day production had no production release set and no deployment
with scope `production`.

One route works: deploy each app by name with `--env production`, then
publish through the API. It is not safe to document. Variables and secrets are
read by exact scope (`ListAppEnvInScope`, `ListAppSecretsInScope`), so the new
deployment does not see values the customer saved without `--env`; they are in
`default`. The same applies to the first atomic deploy after the switch.

## Options

1. **Accept `default` deployments as production release members.** Small for
   publishing, but the next atomic deploy still creates `production`
   deployments that miss the `default` values. Routing, wake, worker and
   invocation code also match a release member's scope exactly.
2. **Store `--env production` project deploys under `production`.** Same
   problem: existing apps lose their values on the next deploy.
3. **Start releases as one explicit step (recommended).** For each project
   app, copy the live `default` deployment to `production` without a build,
   copy its values and bindings, check readiness, and publish the first
   release set. This is the work a full environment clone (ADR-590) already
   does for a stage, with production as the target.

## Decision (proposed)

Option 3, as `gregale environment release-sets start <project>`:

- It prints a plan first: the apps, their live deployments, and the names (not
  the values) of the variables and secrets it copies.
- A value that already exists in `production` with a different content stops
  the plan and is listed. Nothing is overwritten.
- Customer traffic stays on the `default` deployments until every copy is
  ready. The switch is one transaction, and a failure before it changes
  nothing.
- After the switch, a value saved without `--env` for one of these apps is
  saved to `production`, so a later deploy does not miss it.
- A plain project deploy to a project with an active release keeps today's
  behavior. Changing it is out of scope.
- Until this ships, the 409 from publishing says that the deployment is not a
  production-environment deployment, instead of listing every possible cause.

## Questions to decide

1. Is an explicit command right, or should the first `--atomic` deploy run
   these steps itself after showing the plan?
2. Should `default` values be deleted after the switch, or kept for a
   rollback to the state before releases? Recommended: kept for the release's
   retention time, then removed.
3. Do databases, buckets and queues bound in `default` move to `production`
   (same resource, new binding) or stay until the customer rebinds them?
   Recommended: move the binding, never copy the data.

## Consequences

- Atomic deploys, verified promotion and pending members become reachable for
  ordinary projects.
- It touches customer secrets and live traffic, so it needs a journey and a
  metal run before release, and a runtime switch that starts off.
