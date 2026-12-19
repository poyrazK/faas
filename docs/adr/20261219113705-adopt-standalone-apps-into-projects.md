# ADR-20261219113705: Adopt standalone apps into projects

Date: 2026-12-19
Status: Accepted (decisions taken 2026-12-19); slice 1 in progress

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
