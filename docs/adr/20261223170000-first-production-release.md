# ADR-20261223170000: Start a project's first production release

Date: 2026-12-23
Status: Accepted (2026-12-23); slice 1 and the
Postgres, bucket, secret group and secret sync parts of slice 2 built, dark behind `project_release_start_enabled`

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

Checked and rejected while building it:

- Relabeling the running deployments from `default` to `production`. Accepted
  invocations and receipts record the scope and cannot change.
- Reading `default` values underneath `production`. Dozens of readers, and the
  database proofs that a running app has the latest value, match one scope.

## Decision

Option 3, as `gregale environment release-sets start <project>`:

- An explicit command. The first `--atomic` deploy does not run it by itself.
- It prints a plan first: the apps, their live deployments, and the names (not
  the values) of the variables and secrets it copies. `--plan` stops there. The
  request to start carries the plan's hash, and any change to an app, a
  deployment or a value of either scope makes that hash stale.
- A value that already exists in `production` with a different content stops
  the plan and is listed. No deployment reads such a value before the first
  release, and `gregale env` cannot reach it, so
  `--replace-production-values` replaces the listed ones. That deletes values,
  so an API key also needs `secrets:write` and `env:write`.
- A caller who may not release to a protected production environment is
  refused before anything is copied. An app whose releases need approval stops
  the plan: a start cannot wait for approvers.
- Customer traffic stays on the `default` deployments until every copy is
  ready: each public web app must answer its health path without a server
  error. Workers, jobs and internal services cannot be probed; the plan names
  them. The whole start runs inside one request of at most two minutes and
  finishes, or cleans up, when the client disconnects.
- The switch is one transaction that checks the plan again, with value writes
  to these apps held off. It retires the `default` deployments it replaces, as
  other production cutovers do, so their workers stop; each stays reachable by
  revision for the app's pin window. A failure before
  it retires the copies and removes the copied values. Values removed by
  `--replace-production-values` do not come back.
- After the switch, a value saved without `--env` for one of these apps is
  saved to `production`, so a later deploy does not miss it. Variables,
  secrets, batches, config history and rollback, secret sync and database
  bindings share this rule. A write overtaken by the switch answers 409.
- Old `default` values stay for the release's retention time and are then
  removed. Until then they count toward the plan's limits, so the plan checks
  that the copies fit.
- A database or bucket bound in `default` gets a new binding to
  the same resource in `production`. Data is never copied. For Postgres that
  is a new login with the same access, made before the copies start and
  deleted if the start fails, unless another start published meanwhile. If
  making the logins runs out of time, the ones made stay and the next start
  continues with them. A `production` binding that already matches is
  used and kept; one that points elsewhere stops the plan. The old login stays
  with the old deployment and counts toward the plan's binding limit until
  slice 3 removes it.
- A bucket binding, stored-key or keyless, gets a new key with the same
  permission, variables and key prefix on the same bucket. A failed start
  revokes it in the transaction that removes the copied values. Both keys count
  toward the bucket's limit of 10 until slice 3.
- The switch also moves the apps' `default` buckets to `production`, in the
  same transaction. Deploys that declare buckets, stage clones and new bindings
  look for a bucket in the scope they work in; left in `default`, the next
  atomic deploy would create an empty bucket of the same name. Only the scope
  column changes: the objects, the provider's bucket and every key stay. A
  `production` bucket of the same name stops the plan, and so does a clone of
  production that has not finished: it recorded the buckets with their scope,
  and would keep its write fence on one that moved. After the switch, a
  bucket created or declared without an environment belongs to `production`,
  and a binding request that read the bucket before the switch answers 409.
  The bucket list names that environment in `default_scope`, for clients that
  look a bucket up by name. A keyless binding then answers only deployments of
  its own scope, so revoking the production one ends production's access.
- A secret group linked to an app already reaches both production scopes, so
  its link stays as it is.
- A secret sync's values are copied like other secrets. The switch then moves
  the sync itself, with the keys it owns, to `production`; the old `default`
  values stay as ordinary secrets until slice 3. A run in progress could still
  write `default`, so a start answers 409 before it changes anything when one
  holds the sync, and the switch waits a few seconds for one that began since.
  A run ends before its lease does, and new syncs and runs wait until the
  switch commits. A sync saved for `default` just after
  the switch is removed again with 409. A sync that already writes
  `production` stops the plan.
- The copy and the switch write several apps in one transaction while those
  apps serve requests. They, and every traffic or app settings change, lock the
  account and app rows `FOR NO KEY UPDATE`: the gateway's request journal checks
  its foreign keys on the same rows, and with `FOR UPDATE` each waited for the
  other until the change gave up. Writers still exclude one another. Deleting
  one app keeps the full lock on it.
- It cannot be undone. Deactivating a release set needs an older weighted
  `production` deployment, which the first release does not have. The command
  says so before it starts.
- A plain project deploy to a project with an active release keeps today's
  behavior. Changing it is out of scope.
- The 409 from publishing a `default` deployment names this command.

## Slices

1. Variables and customer secrets (built, switch off).
2. Bindings. Managed Postgres, buckets, secret groups and secret syncs are
   built. A Data API or Auth login, a binding with its own timeouts,
   operations, an MCP readiness policy and an enforced binding policy still
   stop the plan.
3. Remove the old `default` values and bindings after the retention time.

## Consequences

- Atomic deploys, verified promotion and pending members become reachable for
  ordinary projects.
- It touches customer secrets and live traffic, so the switch stays off until
  `TestProjectAddApp` passes with it on production and a metal run is green.

## Customer guide

Add this section to docs/service-release-graphs.md when the switch goes on:

A project deploy does not create a release set. Start the first one from the
deployments that serve production now:

```sh
gregale environment release-sets start shop --plan
gregale environment release-sets start shop --yes
```

The plan lists each app's running deployment and the names of its variables
and secrets. Starting copies them to a production release without a build,
waits until the copy of every public web app answers its health path (or `/`)
without a server error, and then moves production to all copies at once.
Workers and internal services are not checked. If a step fails before the
switch, production keeps serving as before and the copies are removed.

Every app needs a [revision pin window](../service-release-graphs.md#keep-client-and-service-revisions-consistent), for example
`gregale app shop-api --revision-pin-ttl 1h`. An app bound to a managed
Postgres database gets a new login on the same database, and an app bound to a
bucket gets a new key on the same bucket; no data is copied. The buckets then
belong to `production` instead of `default`. Linked secret groups keep working,
and a secret sync writes the production secrets from then on. An app that uses
the Data API, a database binding with its own timeouts or operations cannot
start releases yet; the plan names it.

After the start, a variable or secret saved without `--env` goes to
production. The old copies in `default` stay and count toward the plan's
limits. A project cannot go back to separate production deployments.
