# Migrate from Render

A Render web service usually moves to Gregale without code changes: both
build from source or a Dockerfile, set `PORT`, and pass configuration as
environment variables. Gregale does not read `render.yaml`. This page maps its
pieces to Gregale's, then walks through a rehearsal, the switch and the way back.

The order that keeps downtime short: deploy to Gregale and restore a copy of the
database while Render keeps serving, test on the app's `gregale.app` address,
then turn on Render's maintenance mode, copy the database once more and move DNS.

## How Render maps to Gregale

| Render | Gregale |
| --- | --- |
| Web service | App, deployed with `gregale deploy` |
| Instance | Instance: a Firecracker microVM per instance. Idle apps park and wake on the next request. |
| Native runtime build and start commands | Source builds detect Node, Python and Go and infer the start command ([Deploy a web framework](frameworks.md)); pin it with `hosting.start` in `gregale.yaml` |
| Docker runtime | Your `Dockerfile`, as is ([Container compatibility](container-compatibility.md)) |
| Pre-deploy command | A [release command](releases.md#releases-that-change-the-database): `release.command` in `gregale.yaml` or `release:` in a `Procfile` |
| Health check path | `hosting.health` in `gregale.yaml` |
| Public `onrender.com` address | `access: public` in `gregale.yaml`. On Hobby and above a new app asks for a Gregale API key until you set it. |
| Private service | A service in the same [project](multi-service-apps.md), called by name |
| Background worker | A background worker service in a [project](multi-service-apps.md): a service without `ports:` runs all the time |
| Cron job | A [cron](crons.md) that sends a `POST` to a path on your app, or a scheduled [job](jobs.md) (`gregale job create --image ... --schedule`) |
| Environment variables and environment groups | [Secrets](secrets.md) (`gregale env set`) and [environment variables](env.md) |
| Secret files (`/etc/secrets/...`) | Put the content in a secret and read the variable; a value may span several lines |
| Render Postgres | [Managed PostgreSQL](postgres.md), bound to the app as `DATABASE_URL` |
| Render Key Value | A [Redis-compatible cache](redis.md) (beta, Hobby and up, 512 MB at most), bound as `REDIS_URL` |
| Persistent disks (`disk:` in `render.yaml`) | No persistent disk: keep state in [managed PostgreSQL](postgres.md) or [object storage](object-storage.md) |
| WebSockets and SSE | `--websocket-enabled` on your app, or [managed realtime](realtime.md) (beta), which holds connections while the app is parked |
| Preview environments | [Preview environments](preview-environments.md) |
| Custom domains | [Custom domains](domains.md) |
| Logs | `gregale logs my-api` ([Logs](logs.md)) |
| Rollback | Automatic canary [rollouts](rollouts.md) (1% → 10% → 50% → 100% with automatic 5xx rollback) and `gregale rollback my-api --to v41` |
| Spend limits | Hard monthly spend caps on every paid plan ([Cost controls](cost-controls.md)) |
| Blueprint (`render.yaml`) | `gregale.yaml`, or a Compose file for several services |

## Translate render.yaml

A Render web service like this:

```yaml
# render.yaml
services:
  - type: web
    name: my-api
    runtime: python
    buildCommand: pip install -r requirements.txt
    startCommand: gunicorn app:app
    preDeployCommand: python manage.py migrate
    healthCheckPath: /healthz
```

becomes:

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
in the start command: Gregale sets `PORT` for every app. Render sets
`RENDER=true` in every service, so look for code that checks it, such as Django
settings that turn on production mode.

Check what Gregale detects, from the repository root:

```bash
gregale deploy --dry-run
```

## Copy the configuration

[Render's API lists a service's variables](https://api-docs.render.com/reference/get-env-vars-for-service)
with their values. Create an API key in your account settings, take the service ID from its
dashboard address (`srv-...`), and write one quoted value per line:

```bash
curl -s -H "Authorization: Bearer $RENDER_API_KEY" \
  "https://api.render.com/v1/services/$SERVICE_ID/env-vars?limit=100" \
  | jq -r '.[].envVar | select(.key != "DATABASE_URL")
           | "\(.key)=\(.value|@json)"' > render.env
```

Gregale reads the file the way dotenv does, so multi-line keys, quotes and `#`
arrive intact. The list leaves out variables that come from an **environment
group** and all **secret files**, so copy those from the dashboard.

## Create the app and its database

```bash
gregale deploy --create-only --name my-api
gregale add postgres --app my-api --postgres-major 18 --with-migrations
```

The second command creates `my-api-postgres` and binds it twice: `DATABASE_URL`
for the running app and `MIGRATION_DATABASE_URL` for its release command. Only
the second one can change the schema, so point your migrations at it
([Run database migrations on deploy](postgres-migrations.md)).

Check your Render version first. Render creates PostgreSQL
[18 by default and offers up to 19](https://render.com/docs/postgresql-creating-connecting);
Gregale offers 15 to 18 and creates 16 unless you say otherwise. A database can't
move to an older version, so one that already runs 19 has to wait or stay.

## Copy the database

Take the dump yourself, with the database's **external** URL from its Info page:

```bash
pg_dump "$RENDER_EXTERNAL_DATABASE_URL" -Fc --no-owner --no-acl -f app.dump
```

Don't use the export that the Recovery page creates for this. It is a
[directory-format archive](https://render.com/docs/postgresql-backups)
(`.dir.tar.gz`), and the import below reads a single custom-format file.

Restore it with the import app from
[Move an existing PostgreSQL database](https://gregale.dev/docs/postgres-import).
Its release command runs `pg_restore`, because a release command is the only
place that receives a login allowed to create tables. The guide shows how to
upload the dump to a private bucket and hand over a signed link.

Render's external URL accepts connections from any address unless you restricted
it. On Pro and Scale you can therefore skip the file and copy straight across:

```bash
# in the unpacked import folder, outside your repository
gregale deploy --create-only --name my-api-import
gregale app egress-ports add my-api-import 5432
gregale env set --app my-api-import OLD_DATABASE_URL="$RENDER_EXTERNAL_DATABASE_URL"
gregale deploy --name my-api-import --wait
```

Either way the import runs in one transaction and prints each table's row count.
Compare it with Render's before you go on.

**Not moving the database yet?** Put the external URL in `render.env` as
`DATABASE_URL` and open the port on the app itself with
`gregale app egress-ports add my-api 5432` (Pro and Scale). Every query then
crosses the internet, so treat it as a stopover.

## Deploy and test

```bash
gregale deploy --name my-api --secrets-file render.env --wait
rm render.env
```

The values are sealed before the first deployment starts. Open the printed
address, sign in, create a record and read it back. If the deploy fails:

```bash
gregale app health my-api --errors
gregale logs my-api
```

## Several services

A Blueprint with a web service, private services and background workers
becomes one [project](multi-service-apps.md): describe the services in a Compose
file and deploy it with `gregale deploy`.

- Services call each other by name: `http://api.internal:10081` instead of
  Render's internal hostname and port.
- A service without `ports:` runs all the time as a worker.
- A cron job that ran a command becomes a route your app protects, called by a
  [cron](crons.md). A run has 30 seconds; longer work belongs in a worker or a
  scheduled [job](jobs.md).
- Shared `envVarGroups` become variables on each service that needs them.
- A `disk:` mount has no equivalent. Move its files to
  [object storage](object-storage.md) before the switch.

## Switch traffic

A day before, lower your DNS record's TTL to 60 seconds. Then add the domain and
publish the `TXT` record it prints, which proves ownership and moves no traffic:

```bash
gregale domain create --app my-api --domain api.example.com
```

On the day:

1. **Stop writes on Render.** Turn on
   [maintenance mode](https://render.com/docs/maintenance-mode) in the web
   service's settings (paid services only): visitors get a 503 while the service
   keeps running. It covers public web traffic only, so also suspend background
   workers and cron jobs.
2. **Make the final copy.** Take a fresh dump and import it over the rehearsal
   copy with `REPLACE=yes`
   ([final copy](https://gregale.dev/docs/postgres-import#6-make-the-final-copy)).
3. **Move DNS** from the `onrender.com` target to the one Gregale printed, then
   wait for the certificate:

   ```bash
   gregale domain verify api.example.com --wait --timeout 10m
   ```

4. **Check the real hostname:** a page, a sign-in, a write. Then create the
   crons and start the workers.

## The way back

Until people write to the new database, going back is quick: turn maintenance
mode off, resume the workers and point DNS at Render again. After that, new rows
exist only on Gregale, and returning means copying the database the other way.

Suspend the Render services for a week before you delete them. Render Postgres is
a separate resource with its own bill, so remove it on its own. Delete the import
app as the
[import guide](https://gregale.dev/docs/postgres-import#7-remove-the-import-app)
shows, and revoke the API key you created.

_Render's versions, limits and API were checked in its docs on December 25, 2026.
We tested the import with synthetic databases, not with a live Render database._
