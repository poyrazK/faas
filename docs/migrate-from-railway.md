# Migrate from Railway

A Railway service usually moves to Gregale without code changes: both build
from source or a Dockerfile, set `PORT`, and pass configuration as
environment variables. Gregale also reads a `railpack.json`:
its `deploy.startCommand` becomes the app's start command, and its
`packages` pin the Node and Python versions. Railway's service settings
(`railway.json`, `railway.toml` or `.railway/railway.ts`) do not carry over.
This page maps them to Gregale's, then walks through a rehearsal, the switch and
the way back. Railway itself has
[deprecated railway.json and railway.toml](https://gregale.dev/articles/railway-json-config-as-code-deprecated)
in favor of `.railway/railway.ts` and stops reading them on January 1, 2027.

The order that keeps downtime short: deploy to Gregale and restore a copy of the
database while Railway keeps serving, test on the app's `gregale.app` address,
then stop the Railway service, copy the database once more and move DNS.

## How Railway maps to Gregale

| Railway | Gregale |
| --- | --- |
| Service | App, deployed with `gregale deploy` |
| Replica | Instance: a Firecracker microVM per instance. Idle apps park and wake on the next request. |
| Railpack build | Source builds detect Node, Python and Go ([Deploy a web framework](frameworks.md)); a `railpack.json` start command and package versions are read |
| Dockerfile build | Your `Dockerfile`, as is ([Container compatibility](container-compatibility.md)) |
| Start command | `hosting.start` in `gregale.yaml` |
| Pre-deploy command | A [release command](releases.md#releases-that-change-the-database): `release.command` in `gregale.yaml` or `release:` in a `Procfile` |
| Healthcheck path | `hosting.health` in `gregale.yaml` |
| Public domain on a service | `access: public` in `gregale.yaml`. On Hobby and above a new app asks for a Gregale API key until you set it. |
| Serverless (app sleeping) | The default: about a second after its last request an idle instance pauses and stops being billed, and it parks after the app's idle timeout ([Scale to zero](cold-wake.md)) |
| Cron service | A [cron](crons.md) that sends a `POST` to a path on your app, or a scheduled [job](jobs.md) that runs an image to completion |
| Private networking (`api.railway.internal`) | Services in the same [project](multi-service-apps.md) call each other by name: `http://api.internal:10081` |
| Variables and shared variables | [Secrets](secrets.md) (`gregale env set`) and [environment variables](env.md) |
| Railway Postgres | [Managed PostgreSQL](postgres.md), bound to the app as `DATABASE_URL` |
| Redis | A [Redis-compatible cache](redis.md) (beta, Hobby and up, 512 MB at most), bound as `REDIS_URL` |
| MySQL, MongoDB | No managed equivalent: keep them on Railway or another provider |
| Volume | No persistent disk: keep state in [managed PostgreSQL](postgres.md) or [move existing uploads to object storage](https://gregale.dev/docs/migrate-docker-volume-uploads-to-s3) |
| WebSockets and SSE | `--websocket-enabled` on your app, or [managed realtime](realtime.md) (beta), which holds connections while the app is parked |
| PR environments | [Preview environments](preview-environments.md) |
| Custom domains | [Custom domains](domains.md) |
| `railway logs` | `gregale logs my-api` ([Logs](logs.md)) |
| Rollback in the dashboard | Automatic 1% → 10% → 50% → 100% canary [rollouts](rollouts.md) with automatic 5xx rollback, plus `gregale rollback my-api --to v41` |
| Usage limits and alerts | Hard monthly spend caps on every paid plan ([Cost controls](cost-controls.md)) |

## Translate the service settings

A Railway service whose start command is `gunicorn app:app`, whose pre-deploy
command is `python manage.py migrate` and whose healthcheck path is
`/healthz` becomes:

```yaml
# gregale.yaml
access: public
hosting:
  start: gunicorn app:app --bind 0.0.0.0:$PORT
  health: /healthz
release:
  command: python manage.py migrate
```

Gregale installs dependencies from the manifest itself (and runs a Node
`build` script when there is one), so there is no separate build command;
custom build steps belong in a `Dockerfile`. Name the bind address and port
in the start command: Gregale sets `PORT` for every app. When the repository
already has a `railpack.json` with `deploy.startCommand`, or a `Procfile`
with `web:`, you can leave `hosting.start` out.

Check what Gregale detects, from the repository root:

```bash
gregale deploy --dry-run
```

## Copy the variables

From a directory linked to the Railway service (`railway link`), export its
variables as quoted `KEY="value"` lines, without the ones Railway sets itself:

```bash
railway variable list --json \
  | jq -r 'to_entries[] | select(.key | test("^(RAILWAY_|DATABASE_|PG|POSTGRES_)") | not)
           | "\(.key)=\(.value|@json)"' > railway.env
```

Gregale reads the file the way dotenv does, so multi-line keys, quotes and `#`
arrive intact. Two kinds of variable need a second look:

- **Sealed variables are missing from the file.** Railway
  [never shows their values](https://docs.railway.com/variables#sealed-variables),
  not even to its own CLI. Get those from where they were issued, and use the
  move to replace them.
- **Reference variables arrive resolved.** One that pointed at
  `${{api.RAILWAY_PRIVATE_DOMAIN}}` now holds a `railway.internal` address.
  Change it to `http://api.internal:10081`.

## Create the app and its database

```bash
gregale deploy --create-only --name my-api
gregale add postgres --app my-api --postgres-major 18 --with-migrations
```

The second command creates `my-api-postgres` and binds it twice: `DATABASE_URL`
for the running app and `MIGRATION_DATABASE_URL` for its release command. Only
the second one can change the schema, so point your migrations at it
([Run database migrations on deploy](postgres-migrations.md)).

Gregale offers PostgreSQL 15 to 18 and creates 16 unless you say otherwise.
Choose a version at least as new as Railway's; `show server_version;` tells you.

## Copy the database

Railway databases are private by default. In the Postgres service, open Settings
→ Networking and add Public Access. That creates a TCP proxy and
[sets `DATABASE_PUBLIC_URL`](https://docs.railway.com/databases/postgresql);
Railway bills traffic through it as egress. Then dump from your laptop:

```bash
pg_dump "$DATABASE_PUBLIC_URL" -Fc --no-owner --no-acl -f app.dump
```

Restore the file with the import app from
[Move an existing PostgreSQL database](https://gregale.dev/docs/postgres-import).
Its release command runs `pg_restore`, because a release command is the only
place that receives a login allowed to create tables. The guide shows how to
upload the dump to a private bucket and hand over a signed link.

On Pro and Scale you can skip the file and copy straight from Railway. The
proxy's port is in `DATABASE_PUBLIC_URL` and is not 5432:

```bash
# in the unpacked import folder, outside your repository
gregale deploy --create-only --name my-api-import
gregale app egress-ports add my-api-import <port>
gregale env set --app my-api-import OLD_DATABASE_URL="$DATABASE_PUBLIC_URL"
gregale deploy --name my-api-import --wait
```

Either way the import runs in one transaction and prints each table's row count.
Compare it with Railway's before you go on.

**Not moving the database yet?** Add `DATABASE_URL` with `DATABASE_PUBLIC_URL`'s
value to `railway.env` and open the same port on the app itself (Pro and Scale).

## Deploy and test

```bash
gregale deploy --name my-api --secrets-file railway.env --wait
rm railway.env
```

The values are sealed before the first deployment starts. Open the printed
address, sign in, create a record and read it back. If the deploy fails:

```bash
gregale app health my-api --errors
gregale logs my-api
```

## Several services

A Railway project with several services becomes one
[project](multi-service-apps.md). Gregale finds the services in a Compose
file, in workspace members, or in folders such as `services/` and `apps/`,
and deploys them together with `gregale deploy`:

- A service that serves requests on Railway's private network is called by
  name on Gregale: `http://api.internal:10081`.
- A Compose service without `ports:` that no other service calls runs all
  the time as a background worker.
- A Railway cron service runs its start command on a schedule and exits.
  Expose the task as a route your app protects and call it with a
  [cron](crons.md), or push the task's image to a registry and run it as a
  scheduled [job](jobs.md) (`gregale job create --image ... --schedule`).

## Switch traffic

A day before, lower your DNS record's TTL to 60 seconds. Then add the domain and
publish the `TXT` record it prints, which proves ownership and moves no traffic:

```bash
gregale domain create --app my-api --domain api.example.com
```

On the day:

1. **Stop writes on Railway.** `railway down`
   [removes the latest deployment](https://docs.railway.com/cli/down) and keeps
   the service. Run it for every service that writes, workers and cron services
   included, but not for the database:

   ```bash
   railway down --service api
   railway down --service worker
   ```

2. **Make the final copy.** Take a fresh dump and import it over the rehearsal
   copy with `REPLACE=yes`
   ([final copy](https://gregale.dev/docs/postgres-import#6-make-the-final-copy)).
3. **Move DNS** to the target Gregale printed, then wait for the certificate:

   ```bash
   gregale domain verify api.example.com --wait --timeout 10m
   ```

4. **Check the real hostname:** a page, a sign-in, a write. Then create the
   crons and start the workers.

## The way back

Until people write to the new database, going back is quick: redeploy the
services from Railway's dashboard or with `railway up`, and point DNS at Railway
again. After that, new rows exist only on Gregale, and returning means copying
the database the other way.

Keep the Railway project for a week. Then remove Public Access from the database,
delete the project, and delete the import app as the
[import guide](https://gregale.dev/docs/postgres-import#7-remove-the-import-app)
shows.

_Railway's commands and rules were checked in its docs on December 25, 2026. We
tested the import with synthetic databases, not with a live Railway database._
