# Migrate from Fly.io

A Fly.io app usually moves to Gregale without code changes: Gregale runs your
`Dockerfile` as is, sets `PORT`, and passes configuration as environment
variables. `fly.toml` settings do not carry over. This page maps them to
`gregale.yaml`, then walks through a rehearsal, the switch and the way back.

The order that keeps downtime short: deploy to Gregale and restore a copy of the
database while Fly.io keeps serving, test on the app's `gregale.app` address,
then stop the Machines that write, copy the database once more and move DNS.

**If a region closure brought you here:** Fly.io is going from 17 regions to 6 and
keeps `sjc`, `iad`, `lhr`, `fra`, `sin` and `nrt`. Managed Postgres clusters start
moving on January 15, 2027, other workloads on February 1, and it expects to
finish by the end of March
([announcement](https://community.fly.io/t/2027-region-consolidation/29308)).

## How Fly.io maps to Gregale

| Fly.io | Gregale |
| --- | --- |
| App | App, deployed with `gregale deploy` |
| Machine | Instance: a Firecracker microVM per instance. Idle apps park and wake on the next request. |
| `Dockerfile` | Your `Dockerfile`, as is ([Container compatibility](container-compatibility.md)), or a source build without one ([Deploy a web framework](frameworks.md)) |
| `[http_service]` `internal_port` | `PORT`, which Gregale sets for every app; pin a fixed port with `hosting.port` in `gregale.yaml` |
| `[[http_service.checks]]` `path` | `hosting.health` in `gregale.yaml` |
| `[deploy]` `release_command` | A [release command](releases.md#releases-that-change-the-database): `release.command` in `gregale.yaml` |
| Public `fly.dev` address | `access: public` in `gregale.yaml`. On Hobby and above a new app asks for a Gregale API key until you set it. |
| `auto_stop_machines` and `auto_start_machines` | The default: about a second after its last request an idle instance pauses and stops being billed, and it parks after the app's idle timeout ([Scale to zero](cold-wake.md)) |
| `min_machines_running` | `gregale app scale my-api --min 1` (Pro and Scale), billed like any running instance |
| `[[vm]]` `memory` | `gregale app scale my-api --ram 512`, within your plan's limit ([Plans](plans.md)) |
| `[processes]` | Services in a [project](multi-service-apps.md): a Compose service without `ports:` that no other service calls runs all the time as a worker |
| `[env]` | [Environment variables](env.md) |
| Secrets (`fly secrets set`) | [Secrets](secrets.md) (`gregale env set`) |
| `[mounts]` and volumes | No persistent disk: keep state in [managed PostgreSQL](postgres.md) or [object storage](object-storage.md) |
| `<app>.internal` and `<app>.flycast` | Services in the same [project](multi-service-apps.md) call each other by name: `http://api.internal:10081` |
| Several regions | Apps run in one region today, in Canada. If you run Machines close to users on several continents, that part doesn't move. |
| Managed Postgres | [Managed PostgreSQL](postgres.md), bound to the app as `DATABASE_URL` |
| Upstash Redis | A [Redis-compatible cache](redis.md) (beta, Hobby and up, 512 MB at most), bound as `REDIS_URL` |
| Tigris object storage | [Object storage](object-storage.md), S3-compatible, or keep Tigris over HTTPS |
| WebSockets | `--websocket-enabled` on your app, or [managed realtime](realtime.md) (beta), which holds connections while the app is parked |
| Scheduled Machines, supercronic, Cron Manager | A [cron](crons.md) that sends a `POST` to a path on your app, or a scheduled [job](jobs.md) that runs an image to completion |
| `fly logs` | `gregale logs my-api` ([Logs](logs.md)) |
| Rolling deploys and earlier image rollbacks | Automatic 1% → 10% → 50% → 100% canary [rollouts](rollouts.md) with automatic 5xx rollback, plus `gregale rollback my-api --to v41` |
| Usage caps | Hard monthly spend caps on every paid plan ([Cost controls](cost-controls.md)) |

## Translate fly.toml

An app configured like this:

```toml
# fly.toml
app = "my-api"

[deploy]
  release_command = "python manage.py migrate"

[http_service]
  internal_port = 8000
  auto_stop_machines = "stop"
  auto_start_machines = true
  min_machines_running = 0

  [[http_service.checks]]
    method = "GET"
    path = "/healthz"
    interval = "15s"
    timeout = "5s"
```

becomes:

```yaml
# gregale.yaml
access: public
hosting:
  health: /healthz
release:
  command: python manage.py migrate
```

Stopping idle instances and starting them on the next request is what
Gregale does by default, so those settings need no translation. If the app
reads `PORT`, the `internal_port` needs none either. If it always listens on
the same port, set that port as `hosting.port` (8000 here); see
[Deployment overrides](deploy-overrides.md). The app must listen on
`0.0.0.0`.

Check what Gregale detects, from the repository root:

```bash
gregale deploy --dry-run
```

## Copy the configuration

Fly.io does not show secret values: `fly secrets list` prints only names and
digests. If you keep them nowhere else, a running Machine has them in its
environment. Print it, keep the lines that are yours and write them to `fly.env`:

```bash
fly secrets list --app my-fly-app          # the names you need
fly ssh console --app my-fly-app -C printenv
```

Leave out what Fly.io sets itself (`FLY_*`, `PRIMARY_REGION`) and `DATABASE_URL`,
and add the `[env]` values from `fly.toml`. Put a value that contains `#`, quotes
or line breaks in double quotes, as in any `.env` file.

## Create the app and its database

```bash
gregale deploy --create-only --name my-api
gregale add postgres --app my-api --postgres-major 18 --with-migrations
```

The second command creates `my-api-postgres` and binds it twice: `DATABASE_URL`
for the running app and `MIGRATION_DATABASE_URL` for its release command. Only
the second one can change the schema, so point your migrations at it
([Run database migrations on deploy](postgres-migrations.md)). Fly.io runs
PostgreSQL 16, 17 or 18. Gregale creates 16 unless you say otherwise, and a
database can't move to an older version.

## Copy the database

A Managed Postgres cluster
[isn't reachable from the internet](https://docs.fly.io/postgres/import), so open a
tunnel and dump through it. Take the user, password and database name from the
cluster's connection string in the dashboard:

```bash
fly mpg proxy <CLUSTER_ID> --local-port 15432

# in a second terminal
pg_dump "postgres://USER:PASSWORD@localhost:15432/DBNAME" \
  -Fc --no-owner --no-acl \
  --exclude-extension=pgaudit --exclude-extension=pg_stat_monitor -f app.dump
```

`--exclude-extension` needs `pg_dump` 17 or later. It leaves out two extensions
that Fly.io preinstalls on its clusters. For the older, self-managed Fly
Postgres, `fly proxy 15432:5432 --app my-fly-db` opens the same kind of tunnel.

Restore the file with the import app from
[Move an existing PostgreSQL database](https://gregale.dev/docs/postgres-import).
Its release command runs `pg_restore`, because a release command is the only
place that receives a login allowed to create tables. The guide shows how to
upload the dump to a private bucket and hand over a signed link. The import runs
in one transaction and prints each table's row count to compare.

An app that keeps SQLite on a Fly volume needs a new home for that data:
Gregale gives instances no persistent disk, so move it to managed
PostgreSQL or [object storage](object-storage.md). For Django, [move SQLite rows to PostgreSQL while preserving IDs](https://gregale.dev/docs/migrate-django-sqlite-to-postgres).

## Deploy and test

```bash
gregale deploy --name my-api --secrets-file fly.env --wait
rm fly.env
```

The values are sealed before the first deployment starts. Open the printed
address, sign in, create a record and read it back. If the deploy fails:

```bash
gregale app health my-api --errors
gregale logs my-api
```

## Process groups and scheduled tasks

- **Process groups.** Each group in `[processes]` becomes a service in a
  [project](multi-service-apps.md). Describe them in a Compose file that
  builds the same `Dockerfile` with a different `command:` per service, and
  deploy it with `gregale deploy`. The group that serves HTTP publishes
  `ports:`; a worker does not. Services that build from the same directory
  cannot share a `release.command`, so write the `release_command` as a
  Compose step the web service waits for
  ([Start order and migrations](multi-service-apps.md#start-order-and-migrations)).
- **Scheduled tasks.** Fly schedules Machines hourly, daily, weekly or
  monthly; Gregale takes a five-field cron expression. Expose the task as a
  route your app protects and call it with a [cron](crons.md), or push the
  task's image to a registry and run it as a scheduled [job](jobs.md)
  (`gregale job create --image ... --schedule "0 3 * * *"`). A supercronic
  process group becomes one of these too.
- **Calls between apps.** An app that reaches another over `.internal` or
  `.flycast` calls it by name inside the project:
  `http://api.internal:10081`.

## Switch traffic

A day before, lower your DNS record's TTL to 60 seconds. Then add the domain and
publish the `TXT` record it prints, which proves ownership and moves no traffic:

```bash
gregale domain create --app my-api --domain api.example.com
```

On the day:

1. **Stop writes on Fly.io.** Stopping Machines by hand is not enough while
   `auto_start_machines` is on, because the next request starts them again.
   Deploy your app's read-only or maintenance mode if it has one. Otherwise
   remove the Machines; the app, its secrets and its volumes stay:

   ```bash
   fly scale count 0 --app my-fly-app
   ```

2. **Make the final copy.** Take a fresh dump and import it over the rehearsal
   copy with `REPLACE=yes`
   ([final copy](https://gregale.dev/docs/postgres-import#6-make-the-final-copy)).
3. **Move DNS.** Replace the `A` and `AAAA` records that point at Fly.io with the
   records Gregale printed, then wait for the certificate:

   ```bash
   gregale domain verify api.example.com --wait --timeout 10m
   ```

4. **Check the real hostname:** a page, a sign-in, a write. Then create the
   crons and start the workers.

## The way back

Until people write to the new database, going back is quick: run `fly deploy` to
create the Machines again and point DNS at Fly.io. After that, new rows exist
only on Gregale, and returning means copying the database the other way.

Keep the Fly.io app and its cluster for a week, then destroy both; volumes and
Managed Postgres are billed even with no Machines running. Delete the import app
as the
[import guide](https://gregale.dev/docs/postgres-import#7-remove-the-import-app)
shows.

_Fly.io's commands, versions and dates were checked in its docs and forum on
December 25, 2026. We tested the import with synthetic databases, not with a live
Fly.io cluster._
