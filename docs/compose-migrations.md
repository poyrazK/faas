# Run migrations and order service releases in Compose

Compose `depends_on` conditions carry over to Gregale. A `service_healthy`
condition holds a release until its dependency is live, and a
`service_completed_successfully` step, such as a migration, runs before each
release of the service that waits for it.

## Wait for a service to be live

```yaml
services:
  api:
    build: ./api
    ports: ["3000:3000"]
  web:
    build: ./web
    ports: ["8080:8080"]
    depends_on:
      api:
        condition: service_healthy
```

`web`'s new release waits until `api`'s deployment is live: the one deployed
with it, or the one already serving. If `api`'s release from the same deploy
fails, `web`'s release fails too (`dependency_failed`) and its current
release keeps serving, so the two never run mixed versions.

- An earlier failed or rolled-back release of the dependency is not waited
  for; only the release deployed alongside, or the one serving.
- The wait has a fixed 15-minute deadline. When it passes, the candidate
  fails and the previous release keeps serving.
- The wait holds traffic, not the process: the new instances can boot while
  they wait.
- `gregale release get` and the dashboard show what a release is waiting on.
- A service may declare at most 100 dependency conditions. Optional healthy
  dependencies and healthy job targets are refused.

Services without `depends_on` release independently.

## A datastore dependency

`condition: service_healthy` on a datastore, such as `db: postgres:16`, is
accepted as a plain dependency, because Gregale does not run the datastore as
a service. The plan says so. Make the service retry its connection until the
database answers, as it would when Compose restarts the database.

## Run a migration before each release

A step the others wait for with `condition: service_completed_successfully`
runs as the **release command** of the waiting service that shares its build:

```yaml
services:
  migrate:
    build: ./api
    command: npm run migrate
  api:
    build: ./api
    ports: ["3000:3000"]
    depends_on:
      migrate:
        condition: service_completed_successfully
```

`npm run migrate` runs once before each `api` release goes live, in the `api`
image with its variables and secrets, and `migrate` is not deployed as a
service.
Every deploy of `api` runs it, GitHub pushes included. Other services that
waited for `migrate` no longer wait, and the plan names them. The dry run
prints the command under its owner as `release: <command>`.

### Rules for the step

- It uses the same `build:` (context, Dockerfile and args) or `image:` as a
  waiting service.
- It has a `command:` and publishes no ports.
- Its `user:` and `working_dir:` match its owner's, because the command runs
  in the owner's runtime.
- Chained steps, and two steps for one service, fail the plan.

### Which service owns the step

- A waiting web service that shares the build owns it.
- When only workers (services without `ports:`) wait, a worker that shares
  the build owns it, and the command runs before each worker release starts
  consuming.
- A waiting web service that builds from somewhere else fails the plan, since
  it would serve before the worker ran the step.

### Variables and files

The step's `environment:` entries become defaults for its owner. With
`x-gregale-env-import: true`, eligible plain values are imported there. The
owner's own declarations and the values already set on the app win. A
managed database binding uses the variable the step declared, including a
custom one such as `DB_CONNECTION`.

An explicit `entrypoint:` on the step is kept in its release command. Its
secret-file mounts are added to the owner, so they are there during the
release command and while the service runs. A mount that conflicts with the
owner's fails the plan.

## A release command in the service's own directory

A service can declare its own release command next to its code instead:
`release.command` in its `gregale.yaml`, or `release:` in a `Procfile`, for
example `services/api/gregale.yaml`. It runs before each release of that
service and wins over a Compose step.

When another service builds from the same directory, the deploy fails with
the reason, because the command would run once per service. Declare it as a
Compose step instead.

## Rolling back across a migration

A rollback that crosses a release command needs `--acknowledge-releases`. See
[Roll back a multi-service project](compose-rollback.md).

## Related

- [Run database migrations on deploy](postgres-migrations.md)
- [Docker health checks on Gregale](container-healthchecks.md)
- [Deploy a multi-service app](multi-service-apps.md#start-order-and-migrations)
