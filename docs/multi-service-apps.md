# Deploy a multi-service app

A repository with several services (a Docker Compose file, a workspace, or folders
such as `services/api` and `services/web`) deploys as one **project**: one
plan, one review, and services that can call each other by name.

Each service counts toward your plan's app limit. Free supports a project
with one service. A project with two or more services requires Hobby or higher
and enough remaining app capacity; projects do not add a separate allowance.

## Guides

- [Deploy a Docker Compose project or monorepo](compose-deploy.md)
- [How Gregale turns a repository into services](compose-services.md)
- [Public and internal services in a project](compose-public-internal.md)
- [Call one Compose service from another](compose-service-calls.md)
- [Environment variables and secrets in a Compose project](compose-environment-variables.md)
- [Databases, caches and buckets in a Compose project](compose-databases.md)
- [Run migrations and order service releases in Compose](compose-migrations.md)
- [Rename, remove or detach a project service](compose-rename-remove.md)
- [Roll back a multi-service project](compose-rollback.md)

Compose build options, runtime settings and the full key reference are
listed under [container compatibility](container-compatibility.md#guides).

## Deploy the repository

From the repository root:

```sh
gregale deploy
```

When the root is not itself one app, `gregale deploy` plans the whole
repository as a project, shows every service it will create or update, and
asks before creating anything. Pass `--yes` in CI, `--project` to ask for a
project deploy explicitly, `--repo octo/shop --ref main --project` for a
connected GitHub repository, and `--only`, `--exclude` or `--diff` to deploy
part of it. [Deploy a Docker Compose project or monorepo](compose-deploy.md)
covers the hourly deploy limit, saved exclusions and `gregale project get`.

A protected environment approval covers the exact
reviewed selection; changing filters requires a fresh scan and approval. Plans
created before selection binding was added must also be scanned again before
approval in a protected environment.

## Deploy to a named environment

For an existing [project environment](project-environments.md), called a stage
below:

```sh
gregale deploy --project --env staging
```

Deploying a project to a named stage updates the selected services in that
stage's workload settings. It does not change existing production app settings,
source checkpoints, routes or triggers, and omitting a service leaves its app
and deployments intact. New services reserve app capacity and deploy only in
the selected stage. Shared service renames go through a production project plan.
Each stage deploy creates a deployment for every selected service and pins its stage settings;
deploying that source to production still creates its own deployments.

A service configured only in a named stage is preserved when a production
deploy omits it, and still counts toward the app limit. Selecting it in a
production deploy establishes production membership. Later production plans
can remove that shared app, affecting all its environments; review those
removals before applying. Delete an unused stage-only app explicitly to free
its capacity.

Safe releases and release graphs include the selected environment's services.
A service confined to another stage does not block the release. Promotion
checks both the source and destination membership: a destination service missing
from the source still blocks promotion so it cannot disappear silently.

Production deploys advance existing saved production workload settings in the
same transaction as the app update. New deployments pin those updated settings;
older deployments keep their original settings for recovery.

Which file changes redeploy a service, and how `gregale deploy --app --path`
picks a workspace member's build context, are in
[How Gregale turns a repository into services](compose-services.md#which-files-a-change-redeploys).

## What becomes a service

Gregale reads Compose first, then workspaces, then folders such as
`services/` and `apps/`, then Go `cmd/<name>` commands. Datastore images such
as `postgres` and `redis` are not run as apps: a `postgres` service becomes a
managed database where managed PostgreSQL is available, and the plan lists
the variables the others need. See
[How Gregale turns a repository into services](compose-services.md) and
[Databases, caches and buckets in a Compose project](compose-databases.md).

Plain TCP between services (Redis, PostgreSQL and other non-HTTP protocols)
is off unless your operator has enabled it; see
[private TCP](networking.md#private-tcp-between-services).

Each named environment gets a separate default database. Its name includes the
project, environment and service with a short hash, and the plan shows the exact
name. These databases count toward the database limit; an exhausted limit leaves
the stage database unprovisioned. Existing scoped variables and bindings retain
their configured database, including bindings created before this isolation rule.
Review and change any older stage binding that intentionally or accidentally
points at production before running migrations there.

### Start order and migrations

`depends_on` with `condition: service_healthy` holds a service's release
until its dependency is live, and a step the others wait for with
`condition: service_completed_successfully`, such as a migration, runs as the
release command of the waiting service that shares its build. Services
without `depends_on` release independently; use environment release sets
([preview](env.md)) to switch them together. See
[Run migrations and order service releases in Compose](compose-migrations.md).

## Public and internal services

A Compose service that publishes `ports:` gets a public URL. One without
`ports:` is internal: other services in the project can call it, and it has
no public URL. A production deploy makes a service internal once Compose
stops publishing its ports, but never publishes one on its own, and a deploy
to a named environment changes no visibility, which is app-wide. See
[Public and internal services in a project](compose-public-internal.md) for
which port a service listens on and how internal web services differ from
workers, and [networking](networking.md) for changing visibility by hand.

## Call another service

Services in the same project and environment reach each other by name, at
`http://billing.internal:10081` or `http://billing.svc.gregale:10081`, inside
Gregale's own network. Docker addresses such as `http://billing:8080` do not
resolve; Compose values that use them are rewritten on reviewed deploys. The
[service calls guide](compose-service-calls.md) covers DNS names, injected
URLs and the service policy.

A call stays in its caller's environment: production reaches the production
deployment of `billing`, and a `staging` workload reaches the `staging`
deployment. When `billing` has no deployment in that environment, the call is
refused with 403 rather than sent to production; deploy `billing` to the
environment first. A deploy to the environment that leaves out a dependency it
does not have there says so in its plan.

### gRPC services

A service that serves gRPC declares `x-gregale-app-protocol: grpc` in Compose.
A deploy to a named environment sets the protocol only on the services it
creates, since the protocol is app-wide. See
[gRPC services](compose-service-calls.md#grpc-services).

### Streaming and wake-ahead

`x-gregale-streaming` and `x-gregale-wake-ahead` set response streaming and
wake-ahead from Compose. A named environment applies them only to services it
creates. See [streaming and wake-ahead](compose-service-calls.md#streaming-and-wake-ahead).

### Public or key-protected URLs

`x-gregale-access: public` or `key` sets whether a service's public URL needs
a Gregale API key, on every production deploy; a named environment applies it
only to services it creates. The `project:` block below takes the same values
as `access:`. See
[who may open a public URL](compose-public-internal.md#who-may-open-a-public-url).

## Without a Compose file

A repository without Compose declares the same things in the `project:` block
of the `gregale.yaml` at its root:

```yaml
project:
  service_policy: project        # project, declared or account, for every service
  services:
    billing:
      visibility: internal       # no public URL; set when the app is created
      depends_on: [ledger]       # billing gets GREGALE_SERVICE_LEDGER_URL
    web:
      access: public             # no Gregale API key; applied on every deploy
    admin:
      service_policy: declared   # admin may call only what it declares
```

Service names are the ones the plan shows. The block also applies to Compose
services, but Compose stays the more specific source: a Compose
`x-gregale-service-policy` wins, and `depends_on` lists from both are merged.
A project created before the `project` policy became the default switches by
setting `service_policy: project` here. An unknown name, key or value fails
the plan and names the file. A root `gregale.yaml` that holds only the
`project:` block is not deployed as a service.

To see which file sets a value, run `gregale config explain` with the key,
for example `gregale config explain services.billing.visibility`. It prints
the effective value and every layer that can set it, and marks the one that
wins.

The same settings used to live in `.gregale/project.yaml`. That file still
works but is deprecated: deploys warn about it, and declaring settings in
both places fails the plan. Move it with `gregale project import`, which
appends the block to your `gregale.yaml` without changing the rest of the
file and deletes the old one (`--dry-run` prints the result first).

## Configuration

Compose `environment:` and `env_file` entries name the variables a service
needs, and the plan lists every one without a value under **Needs a value**.
Set them with `gregale env set --app <app>`, with `--secrets-file` on the
deploy, or once for the whole project with `gregale environment secrets set`.
With `x-gregale-env-import: true`, reviewed deploys also import plain values
from `environment:`. See
[Environment variables and secrets in a Compose project](compose-environment-variables.md),
[project environment secrets](secrets.md#project-environment-secrets) and
[shared project configuration](env.md#shared-project-configuration).

## Rename, remove or detach a service

Removing a service from Compose removes its app when a reviewed deploy is
applied; a GitHub push never removes one. `x-gregale-renamed-from` keeps a
renamed service's app, values and domains, and `gregale project delete`
leaves each service running as a standalone app. See
[Rename, remove or detach a project service](compose-rename-remove.md).

## Roll back

`gregale rollback <app>` rolls one service back to its previous live
deployment. `gregale project rollback
<project>` rolls back every service the latest deploy changed, one at a time,
callers first, and a rerun finishes a rollback that stopped. It is not one
atomic switch; environment release sets ([preview](env.md)) switch every
service's route together. See [Roll back a multi-service project](compose-rollback.md).

## Pull request previews

A pull request preview of a service under the `project` policy runs every
service of the project that serves calls, built from the pull request's
branch, so its calls reach the same pull request's siblings.
Workers, jobs and scheduled services join only when a service lists them in
`depends_on`, so a preview never consumes production work. Each preview
service counts against the plan's pull request preview allowance.

Under the `declared` policy a preview runs the changed service and the services
it lists in `depends_on`. A call outside that set would reach production, so it
is refused by default (`403 preview_production_dependency_denied`). See
[preview environments](preview-environments.md) and [networking](networking.md)
for letting chosen production services accept preview traffic.

A preview never receives production environment values, because they can hold
credentials. It gets:

- the service URLs Gregale injects;
- the plain values its pull request's Compose file declares, under the same
  `x-gregale-env-import: true` opt-in and rules as a deploy; and
- the values and secrets you set for previews on the production app:

  ```sh
  gregale env set --app shop-web --env pr-preview STRIPE_KEY=sk_test_…
  ```

  To set one for every service of the project at once:

  ```sh
  gregale project preview secret set shop STRIPE_KEY=sk_test_…
  printf 'STRIPE_KEY=%s\n' "$KEY" | gregale project preview secret set shop --from-stdin
  gregale project preview secret unset shop STRIPE_KEY
  ```

  It writes the value to each service's `pr-preview` scope; a service added
  later needs the command again.

`pr-preview` values override the PR's Compose values. See
[preview environments](preview-environments.md#configuration).

## Service settings in gregale.yaml

A service may keep a `gregale.yaml` in its directory. Its settings apply on
every deploy of the service, including project deploys and GitHub pushes:
the `lifecycle` block (`after_restore` and `before_checkpoint` hooks, restart
policy, timeouts, replicas), `scaling` and `retry_policy`. For example, a
service that holds a database pool reconnects after a snapshot restore with:

```yaml
lifecycle:
  after_restore:
    path: /internal/after-restore
    timeout_ms: 500
```

See [cold wake](cold-wake.md#refresh-application-state-after-restore).

## Databases and buckets in gregale.yaml

To create or bind databases and buckets by name, list them under
`databases:` and `buckets:` in the root `gregale.yaml`, each with the service
it binds to. Deploys never delete them. See
[declare databases and buckets by name](compose-databases.md#declare-databases-and-buckets-by-name).

## Debugging a project

- `gregale logs --project shop --follow` streams every service's logs, each
  line prefixed with its service.
- `gregale debug trace <trace-id>` joins one request's hops across services,
  with how each was woken. See [tracing](tracing.md).
- `gregale postgres connect <database>` opens `psql` on your machine through
  a bound service. See [managed PostgreSQL](postgres.md#connect-from-your-laptop).
- `gregale app port-forward <service> 5433:<host>:<port>` reaches anything else
  on a service's network.
- `gregale dev bridge` runs one service on your machine against the rest of
  the project in a remote development environment.
- `gregale dev --all` runs every service in its own developer environment,
  and service names reach those environments instead of production
  ([gregale dev](gregale-dev.md#call-the-other-apps)).

## Cold starts and tracing

Parked services wake on their first request, so a chain of cold services wakes
one after another. Wake-ahead lets an app start restoring the services it
usually calls while it is still waking itself. It is on by default for services
under the `project` policy: the first wake restores the services an app lists in
`depends_on`, and the gateways then learn which siblings it calls after waking.
`gregale app wake-ahead <app> off` turns it off. See
[wake-ahead](service-wake-ahead.md). Traces follow a request across services;
see [tracing](tracing.md), a preview on Hobby and above, and the
[service map](service-map.md), an internal preview available only where your
operator has enabled it.
