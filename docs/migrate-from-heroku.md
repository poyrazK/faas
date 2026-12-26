# Migrate from Heroku

A Heroku app usually moves to Gregale without code changes: Gregale reads the
same `Procfile`, builds from source without a Dockerfile, and passes
configuration as environment variables. The database moves with a Heroku
backup that Gregale restores for you. This page maps Heroku's pieces to
Gregale's, then walks through a rehearsal, the switch and the way back.

The order that keeps downtime short:

1. Deploy the app to Gregale and restore a copy of the database, while Heroku
   keeps serving.
2. Test on the app's `gregale.app` address.
3. Stop writes on Heroku, copy the database once more, and move DNS.

## How Heroku maps to Gregale

| Heroku | Gregale |
| --- | --- |
| App | App, deployed with `gregale deploy` |
| Dyno | Instance: a Firecracker microVM per instance. Idle apps park and wake on the next request. |
| Buildpacks | Source builds detect Node, Python and Go ([Deploy a web framework](frameworks.md)), or use your `Dockerfile` |
| `Procfile` `web:` | Read as is: it is the app's start command |
| `Procfile` `release:` | Read as is: a [release command](releases.md#releases-that-change-the-database) that runs before the new version takes traffic |
| `worker` dyno | A background worker service in a [project](multi-service-apps.md): a service without `ports:` runs all the time |
| Config vars | [Secrets](secrets.md) (`gregale env set`) and [environment variables](env.md) |
| Heroku Postgres | [Managed PostgreSQL](postgres.md), bound to the app as `DATABASE_URL` |
| Heroku Key-Value Store (Redis, Valkey) | A [Redis-compatible cache](redis.md) (beta, Hobby and up, 512 MB at most), bound as `REDIS_URL`. Keep larger or persistent stores where they are. |
| Other add-ons | Keep them. HTTPS works as is; other ports need `gregale app egress-ports add my-api <port>` on Pro and Scale ([Networking](networking.md#outbound-connections)) |
| Heroku Scheduler | A [cron](crons.md) that sends a `POST` to a path on your app |
| Review apps | [Preview environments](preview-environments.md) |
| Custom domains and ACM | [Custom domains](domains.md) with automatic certificates |
| `heroku logs --tail` | `gregale logs my-api` ([Logs](logs.md)) |
| Preboot and `heroku releases:rollback` | Automatic canary [rollouts](rollouts.md) (1% → 10% → 50% → 100% with automatic 5xx rollback) and `gregale rollback my-api --to v41` |
| Public by default | Set `access: public` in `gregale.yaml`. On Hobby and above a new app asks for a Gregale API key until you do. |
| Spend limits | Hard monthly spend caps on every paid plan ([Cost controls](cost-controls.md)) |

## Take stock

List what the app uses, so nothing is left behind:

```bash
heroku ps --app my-heroku-app            # web and worker processes
heroku addons --app my-heroku-app        # databases, caches, mail, monitoring
heroku domains --app my-heroku-app
heroku pg:info --app my-heroku-app       # version, size, plan
heroku addons:open scheduler --app my-heroku-app
```

Then check four things in the code:

- **Port.** The app must listen on `0.0.0.0` and the `PORT` environment
  variable, as it already does on Heroku.
- **Server.** `web:` must start a production server (Gunicorn, Uvicorn,
  `node`), not a development one.
- **`DYNO`.** Settings that switch on Heroku's `DYNO` variable stay off on
  Gregale. Heroku's own getting-started apps open `ALLOWED_HOSTS`, the database
  and HTTPS settings only when `DYNO` is set. Key them on a variable you set
  yourself.
- **Build work.** Heroku's buildpacks do some things Gregale does not: Django's
  `collectstatic` (run it when the app starts, into a writable `STATIC_ROOT`;
  see [Deploy a Django app](deploy-django.md#static-files)), and a Go binary
  named after the app (start `./out`; see [Deploy a Go app](deploy-go.md)).

Add a `gregale.yaml` next to the `Procfile`. Without the first line, visitors
get a 401 on Hobby and above:

```yaml
access: public
hosting:
  health: /healthz   # a path that answers 200, if you have one
```

Check what Gregale detects, from the repository root:

```bash
gregale deploy --dry-run
```

## Copy the configuration

Export the config vars as JSON and write one quoted value per line. Gregale
reads the file the way dotenv does, so multi-line keys, quotes and `#` arrive
intact:

```bash
heroku config --json --app my-heroku-app \
  | jq -r 'to_entries[] | select(.key | test("^(DATABASE_URL|HEROKU_|REDIS_)") | not)
           | "\(.key)=\(.value|@json)"' > heroku.env
```

The filter drops the Heroku database and cache addresses, because Gregale sets
its own. If you keep Heroku Postgres for now, add `DATABASE_URL` back.

## Create the app and its database

```bash
gregale deploy --create-only --name my-api
gregale add postgres --app my-api --postgres-major 18 --with-migrations
```

The second command creates `my-api-postgres` and binds it twice: `DATABASE_URL`
for the running app and `MIGRATION_DATABASE_URL` for its release command. Only
the second one can change the schema, so point your `release:` migrations at it
([Run database migrations on deploy](postgres-migrations.md)).

`heroku pg:info` shows your version. Gregale offers PostgreSQL 15 to 18 and
creates 16 unless you say otherwise, and a database can't move to an older
version. Heroku's own default is 18, and it ends support for 15 on
[February 28, 2027](https://devcenter.heroku.com/articles/heroku-postgres-version-support).

## Copy the database

Heroku makes the dump and gives you a signed link, so nothing passes through
your laptop:

```bash
heroku pg:backups:capture --app my-heroku-app
heroku pg:backups:url --app my-heroku-app
```

The link is an ordinary HTTPS address that
[expires after 60 minutes](https://devcenter.heroku.com/articles/heroku-postgres-backups).
Hand it to the import app from
[Move an existing PostgreSQL database](https://gregale.dev/docs/postgres-import),
a small app whose release command runs `pg_restore`:

```bash
# in the unpacked import folder, outside your repository
gregale deploy --create-only --name my-api-import
gregale env set --app my-api-import DUMP_URL="<the signed link>"
gregale deploy --name my-api-import --wait
```

It restores in one transaction and prints each table's row count. A release
command does this because it is the only place that receives a login allowed to
create tables; `gregale postgres connect` refuses that login.

Heroku recommends its backups for databases
[up to 20 GB](https://devcenter.heroku.com/articles/heroku-postgres-backups).
The import has 10 minutes, and your plan's storage is 1 GiB on Hobby, 5 GiB on
Pro and 20 GiB on Scale. A larger database can stay on Heroku: put its
`DATABASE_URL` in `heroku.env` and open the port with
`gregale app egress-ports add my-api 5432` (Pro and Scale).

## Deploy and test

```bash
gregale deploy --name my-api --secrets-file heroku.env --wait
rm heroku.env
```

The values are sealed before the first deployment starts. Open the printed
address, sign in, create a record and read it back. If the deploy fails:

```bash
gregale app health my-api --errors
gregale logs my-api
```

## Workers and scheduled jobs

- A `worker:` process becomes a background worker service. Describe the web
  and worker processes in a Compose file and deploy it as a
  [project](multi-service-apps.md); a service without `ports:` runs all the time.
- Each Heroku Scheduler task becomes a [cron](crons.md) that sends a `POST` to a
  route of your app. Have the route check for the header
  `X-Faas-Invocation-Source: cron`, which Gregale removes from visitors'
  requests. A run has 30 seconds, so longer work belongs in a worker or a
  scheduled [job](jobs.md).

  ```bash
  gregale cron create --app my-api --schedule "0 3 * * *" --path /jobs/nightly
  ```

Create the crons last, after the switch, so no task runs on both sides.

## Switch traffic

A day before, lower your DNS record's TTL to 60 seconds. Then add the domain and
publish the `TXT` record it prints, which proves ownership and moves no traffic:

```bash
gregale domain create --app my-api --domain www.example.com
```

On the day:

1. **Stop writes on Heroku.** Maintenance mode stops web requests only:
   [workers keep running](https://devcenter.heroku.com/articles/maintenance-mode)
   and Scheduler jobs still start, so stop those too.

   ```bash
   heroku maintenance:on --app my-heroku-app
   heroku ps:scale worker=0 --app my-heroku-app
   ```

2. **Make the final copy.** Capture a new backup, get its link, and import it
   over the rehearsal copy:

   ```bash
   gregale env set --app my-api-import DUMP_URL="<the new link>" REPLACE=yes
   gregale deploy --name my-api-import --wait
   ```

3. **Move DNS.** Change the record from Heroku's DNS target to the one Gregale
   printed, then wait for the certificate:

   ```bash
   gregale domain verify www.example.com --wait --timeout 10m
   ```

4. **Check the real hostname:** a page, a sign-in, a write. Then create the
   crons and start the workers.

## The way back

Until people write to the new database, going back is quick: point DNS at Heroku
again, then `heroku maintenance:off` and `heroku ps:scale worker=1`. After that,
new rows exist only on Gregale, and returning means copying the database the
other way. Decide before you start how long you will keep that option.

Leave the Heroku app in maintenance mode for a week, then delete it. Its
Postgres add-on is billed until you remove it. Delete the import app as the
[import guide](https://gregale.dev/docs/postgres-import#7-remove-the-import-app)
shows.

_Heroku's limits, versions and commands were checked in the Heroku Dev Center on
December 25, 2026. We tested the import with synthetic databases, not with a live
Heroku database._
