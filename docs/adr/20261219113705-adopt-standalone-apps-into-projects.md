# ADR-20261219113705: Adopt standalone apps into projects

Date: 2026-12-19
Status: Accepted (decisions taken 2026-12-19); slices 1–3 done; amendment 4 corrects the routing of pending members

## Context

A full environment clone (ADR-590) copies a project's apps. An app outside a
project has no environments and is never copied. On production on 2026-12-19,
134 of 179 live apps were standalone and 45 were in projects, so most
customers cannot make a fully copied stage at all.

An app joins a project in two ways today:

- `gregale deploy --project` creates the apps its compose file names. A name
  already held by one of the caller's standalone apps is not reused: the
  deploy takes a suffixed name or fails.
- `POST /v1/apps` with `project_id` creates a new, empty app in a project
  (`AddToProject`). `gregale auth create --project` and
  `gregale data-api create --project` use this path.

Neither moves an existing app. The direct path also refuses any project that is
linked to a repository or has an active release set
(`ErrProjectAppManaged`). A release set records the project's complete
serving membership (`project_release_members`), and publication checks that
every app in the project is in it (ADR-20261019120043: "unrelated,
unregistered apps still participate in the full-membership check"). An app
that appeared in the project outside a release would make every later
publication fail.

## Decisions (owner, 2026-12-19)

1. **Both ways in.** `gregale project add-app PROJECT APP` moves one
   standalone app into a project in place. In addition, `deploy --project`
   can adopt a standalone app whose name matches a compose service.
2. **Managed projects accept added apps.** In a project with a repository link
   or an active release set, an added app joins the project's **next**
   release set. It keeps serving its current deployment until then. This also
   lifts the refusal for `auth create --project` and `data-api create
   --project`.
3. **Production only.** An app with live deployments in any scope other than
   production (`--env staging` and similar) is refused. The error names those
   scopes, and the owner removes them first.
4. **No removal yet.** `project remove-app` is a later change.

## Design

### What a move keeps

The app keeps its ID, slug, default URL, custom domains, secrets, variables,
bindings, crons, event subscriptions, deployment history and plan accounting.
Its production deployment becomes the project's production lane for that
workload: `ResolveProductionDeployment` already treats a project app's
production-scope deployment as production. Workload identity is set as for a
direct addition: `workload_name` is the slug, and `workload_class` follows the
manifest's execution mode. Project-level shared secrets do not apply to the app
until it references them.

### Admission

The move runs in one transaction under the account lock and the project row
lock that release publication and project changes take. It refuses with a
stable code when:

- the app and the project belong to different owners (account and org)
- the app is already in a project
- the app is deleted, a preview copy (`preview_of_slug`), a sandbox or a
  function
- the app has a live deployment in any non-production scope (decision 3)
- the project's workload name would collide with an existing workload

The transaction sets `apps.project_id` and records the membership change
(`projects.updated_at`), as `validateProjectAppCreateTx` does today. It emits
an audit entry and an activity event.

### Managed projects: pending members (decision 2)

The move records the app in a new `project_pending_members` table (app, project,
added_at, source: `add_app` or `create`). Publication's full-membership check
skips pending members, so the active release stays complete without the new
app. The next release set the project publishes includes the app's current
production deployment as an ordinary member and clears its pending row in the
same transaction. Such a release comes from `deploy --project`, a promotion or
a clone publication. Until then:

- the app serves from its own production deployment, exactly as before the
  move
- a rollback to an older release set leaves pending members alone, because
  they were never in a release
- a full clone captures the pending app from its production deployment, like
  any project app whose deployment is not pinned

Direct creation with `--project` uses the same path, so a new Auth app or Data
API can join a managed project.

### Compose adoption (decision 1)

`deploy --project --adopt` lets the plan map a compose service to a standalone
app of the same name that belongs to the deploying owner. Adoption is off by
default, because a name collision alone must not silently pull an app into a
project. The scan shows each adoption in the plan, and the apply moves the apps
under the same admission rules as `add-app` before it builds. Without
`--adopt`, a service whose name the caller's standalone app holds gets a clear
error naming `--adopt` and `project add-app`. Today it gets a suffixed name.

## Release compatibility

- Expand: the `project_pending_members` migration. Release N skips pending
  members in the publication check, and fills and clears them.
- An apid of release N-1 does not know pending members. In a managed project
  its full-membership check would see the new app and refuse to publish
  (fail closed). A move into a **managed** project is therefore gated by a
  runtime key (`project_add_app_managed_enabled`), turned on only after every
  apid runs N. Moves into unmanaged projects need no gate: release N-1 already
  accepts direct additions there.
- The CLI's `project add-app` and `deploy --project --adopt` are new commands
  and flags, so an older apid answers them 404, or ignores the flag and
  refuses the collision as before.

## Slices

1. **`project add-app` for unmanaged projects:** API
   (`POST /v1/projects/{project}/apps` with `{"app": SLUG}`), store, CLI, SDK,
   docs and a journey that moves an app and full-clones the project.
2. **Pending members:** migration, publication check, next-release inclusion
   and the runtime key. Lifts the managed-project refusal for `add-app`,
   `auth create --project` and `data-api create --project`.
3. **Compose adoption:** `deploy --project --adopt` and the named error for an
   unadopted collision.

## Consequences

- Most production apps can become cloneable without a redeploy.
- A move cannot be undone until `remove-app` exists (decision 4). The CLI
  says so before it asks for confirmation.
- Apps with staging scopes must drop them first. A later change could map
  scopes onto project stages.

## Amendment 1 (2026-12-20): stop a scope

Decision 3 refuses an app with deployments outside production, but nothing
could end a scope's live deployment: `release cancel` and `release hide`
refuse a live deployment and point at rollback, which keeps the scope
serving. So an app with a staging scope could never move. The owner decided
(2026-12-20):

- **Keep the scope's settings.** Stopping a scope only ends its deployments.
  Its variables, secrets, crons and policies stay, so a later deploy to the
  scope serves again.
- **Both entry points.** `gregale release stop APP --env SCOPE [--yes]`
  (`POST /v1/apps/{slug}/environments/{environment}/stop`), and
  `gregale project add-app PROJECT APP --stop-scopes` (`stop_scopes` in the
  request), which stops the scopes and moves the app in one transaction. The
  scoped refusal lists both as `fix_commands`.

A stop ends the scope's deployments the way a project environment delete
does (`retireProjectEnvironmentDeploymentsTx`, ADR-20261031193635): in the
same traffic-mutation transaction, in-flight rows are cancelled and live rows
superseded, and each one notifies `deployment_changed` on commit, so schedd
drains its instances and the gateways drop the route. Each cancelled row also
gets the cascade a single cancel runs (ADR-124): its release tasks are fenced,
its builds cancelled with a durable builder VM cleanup row and a
`build_changed` notification, and its MCP task hold released. The scope's
build-only deployments (`built`) are hidden as `release hide` does, so a
project environment later created with the scope's name cannot read their
images as `service:<name>`. Production (`""`,
`default`, `production`) is refused (`app_scope_production`): it is replaced
by a deploy or the app is deleted. An app already in a project is refused
(`app_scope_in_project`): its scopes are the project's environments, which
`environment delete` ends. The GitOps workload retirement
(`environment_workload_retirements`) is not used: it is keyed to a project
environment and a reviewed plan, which a standalone app does not have.

A build-only Compose service ends `built` and never serves, but other builds
of its scope read it, so slice 1's check still counts it until the scope is
stopped.

No migration or runtime key: the route is new, and an older apid answers
404 for it, which the CLI shows.

## Amendment 2 (2026-12-20): compose adoption as built (slice 3)

`gregale deploy --project --adopt` sends `adopt` with the scan; the plan
token carries it to apply, and a token and request that disagree are stale.
The scan maps a selected service onto one of the caller's standalone apps
when the service has no app name yet (no existing member, explicit slug or
prefix), is not a function, and its name is the app's slug. Such a service
shows in the plan as action `adopt` with the app's ID, and does not count as
a new app against the app quota. A client that sends `adopt=false` (the CLI
always sends the field) gets `project_app_adoption_required` (409,
`fix_commands`: `gregale deploy --project --adopt`) instead of a suffixed
name. A client that sends no field (the dashboard, older CLIs, a
connected-repository scan without `--adopt`) and the GitHub push reconcile
keep the suffixed name: they cannot ask to adopt, and must not start failing
on a name they already resolved.

The scan also refuses what the apply's move would: it requires the caller's
verified email and, in a company project, the role that configures the
project (as `project add-app` does), and it runs the move as a dry run
(`AddAppsToProject` with `dryRun`, rolled back) against the existing project,
or against the apps alone for a new one.

The apply moves every adopted app in one transaction (`AddAppsToProject`),
all or none, after the project row exists and before reconcile, so reconcile
treats them as existing members. The deploy builds each one from its row as
reconcile left it, even when its settings did not change. The same refusals
apply: a scoped app names its scopes with `gregale release stop`, and a
managed project refuses until slice 2. A reconcile failure after the move
leaves the apps in the project, serving their old deployments, and the next
deploy builds them.

Three deploy modes refuse adoption (`project_app_adoption_unsupported`)
until slice 2: a repository-linked deploy, an atomic release (`--atomic`),
whose release set must hold the project's whole membership, and a
non-production environment (`--env`), because an app joins a project through
its production deploy.

## Amendment 3 (2026-12-21): pending members as built (slice 2)

`project_pending_members` (app, account, project, source `add_app` or
`create`, added_at) records an app that joined a managed project, meaning a
repository-linked project or one with an active release set. `project
add-app`, `deploy --project --adopt` and app creation with `--project`
(`auth create`, `data-api create`) write the row in the same transaction as
the move or the insert.

Production publication (`deploy --project`, a promotion, a clone
publication, a staged activation) drops a pending app from its
full-membership check when the release leaves it out. The first production
release that includes the app makes it a full member (it joins). Its row
stays, so a rollback still works: a release may leave a joined app out only
when its members are exactly those of a production release created before
the join, which is a rollback to that release. Any other release must
include it. Non-production environments need no change, because their app
set already holds only apps deployed there.

The store does not add a pending app to a release by itself, which differs
from the Design section. Callers compare member lists: a staged activation
checks that the members it publishes are the ones it staged, and a rollback
or fallback restores a list it read earlier. A member the store added would
break both. A pending app therefore joins through the member list its caller
builds. A caller that lists every project app in the environment includes it;
`POST /v1/projects/{slug}/environments/{environment}/release-sets` already
requires a deployment for each. A fallback or rollback leaves
pending rows alone, and its full-membership check skips pending apps that
are not in the fallback. Every fallback check, including a first release's
and a promotion's, does the same. A GitOps workload-graph activation and a
staged release (`release stage`) leave out a pending app that the graph or
the stage manifest does not name. An adopted app that the compose file does not name
stays pending and keeps serving its own deployment.

`project_add_app_managed_enabled` (hot runtime key, Feature flags, default
off) gates every managed addition. While it is off the store refuses one with
`project_app_managed`, as before, so an apid of release N-1, which would
refuse to publish around a member it does not know, never meets one. apid
passes the key to the store through the request context
(`state.WithManagedProjectAdditions`). Amendment 4 says when to turn it on.

In this slice `deploy --project --adopt` still refused a repository-linked
deploy and an atomic release (`project_app_adoption_unsupported`). Both publish the
project's whole membership from a source that does not know the moved app:
the repository's workflow and the atomic plan. Amendment 4
lifts both. Into an existing managed project, `deploy --project --adopt` without
`--atomic` moves the apps as pending members.

## Amendment 4 (2026-12-22): routing of pending members, and `--adopt` in atomic and linked deploys (slice 3)

**A pending member is routed on its own.** Amendment 3 said a pending app
keeps serving its own deployment. As merged it did not: release resolution
answers a conflict for any project app missing from the active release, so
adding an app to a released project would have stopped its traffic and its
wakes. The key was off, so no app was affected. Now an app with a
`project_pending_members` row that the active production release does not
include resolves to no release, and its weighted deployment serves. Public
routing, the per-request and batched routing views, the public host policy,
canaries, service calls, worker placement and admission, single-app
rollback, and clone and branch capture all follow this rule. An app with no
pending row that is missing from the active release is still a conflict. A
request that names a release the app is not in gets "not found".

The first version of this amendment missed one reader: a full clone, a branch
and a database backup took each app's settings scope from the active release's
members, so in a released project a clone with a pending app failed with a
conflict. A pending app's scope now comes from its serving deployment. The key
was still off.

The backup checks of a protected production had the same gap: with an active
release they looked only at the `production` scope, so the database of a
pending app that still serves from `default` was not checked, and its backup
schedule could change without the review. They now cover both scopes for such
an app.

**Pending means outside the active release.** An app is pending while the
active production release does not include it, not only until its first
release. After a rollback to a release from before it joined, it is pending
again: it serves its own deployment, later releases may leave it out, and
the next one that names it takes it in.

**A deploy keeps added apps.** `project add-app` and app creation with
`--project` mark the app (`added_to_project` in its manifest). A deploy whose
source does not name a marked app leaves it alone. The first source that
names it takes it over and clears the mark; dropping it from the source after
that removes it, like any other service. An atomic release keeps the mark
until a later deploy names the app again, so reverting the source after a
failed first release does not remove the app. Apps added before this amendment
carry no mark.

**`--adopt` with `--atomic`.** An atomic deploy now takes in adopted apps and
pending members its source names, and leaves out the pending ones it does not
name. A joining service must be an HTTP service built from source, without a
schedule, a release command or a new access declaration, because an atomic
release changes only sources. Its settings come from the source, and its
revision retention is raised to the release's. `--add-services`, paired
configuration, `--migrate`, `--workers` and progressive releases still refuse
a joining app. If the release fails or rolls back, the app stays in the
project as a pending member and serves its old deployment, with the source's
settings; a retry picks it up.

**`--adopt` on a repository-linked project.** A reviewed deploy
(`gregale deploy --project --adopt`) moves the apps. A GitHub push never
adopts, because nobody reviews its plan.

Both need `project_add_app_managed_enabled`. Turn it on only once apid,
gatewayd-internal and schedd all run a release with this amendment, including
the settings-scope fix above: an older gateway or scheduler still answers a
conflict for a pending app, and an older apid cannot clone the project.

A contract migration (`--migrate`) waits while a pending app serves traffic,
because the app may use the same database and the release does not replace its
code. Name the app in the Compose file and deploy it first.

## Amendment 5 (2026-12-31): adoption in a personal account

`--adopt` compared an app's organization with the caller's company, which is
empty in a personal account. Since every app carries its organization, the
personal one included, no app matched there: the deploy created a second app
with a suffixed name instead of moving the first, and a deploy without
`--adopt` was not refused. All 221 standalone apps on production were
affected. The scan now compares with the account's personal organization.

`deploy --project` in the directory of a standalone app of the same name
therefore answers `project_app_adoption_required` in a personal account too,
where it used to create the second app.

Three rules make that move safe for an app without a Compose file:

- **The owner's start command stays.** Joining a project records the app's
  start command in its manifest (`owner_start_command`). Project deploys use it
  while the source declares none; a command Gregale only inferred from the
  framework does not replace it.
- **A plain Go app starts its compiled binary.** The scan inferred `go run .`,
  which is for local runs, and the project deploy stored it as the start
  command. It now stores none. An atomic release keeps a stored `go run .`;
  the next plain deploy clears it.
- **`--adopt` never leaves the named app behind.** When a new project has the
  name of a standalone app and no service takes that app over, the deploy
  stops with `project_app_adoption_unsupported`.
