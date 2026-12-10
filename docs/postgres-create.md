# Create a managed PostgreSQL database

You get a PostgreSQL database in a minute or two. Your app receives its
connection string as a secret, you can restore any moment from the last
seven days, and you pay for compute only while it is awake. Hobby, Pro and
Scale include it; Free does not.

## The quickest way: with your app

```sh
gregale add postgres --app my-api
```

This one command makes `my-api-postgres` (the app's name plus `-postgres`),
waits for it, and hands `my-api` its URL in `DATABASE_URL`. Run it again and
it finds that database instead of making a second one. To attach a database
you already have, name it with `--database orders`.

Add `--with-migrations` to also give the app's release task a
`MIGRATION_DATABASE_URL` for schema changes, and `--dry-run --json` to see
what would be created first:

```sh
gregale add postgres --app my-api --with-migrations --dry-run --json
gregale add postgres --app my-api --with-migrations
```

## Create it on its own

```sh
gregale postgres create orders --postgres-major 17
gregale postgres get orders
```

The database starts in `provisioning` and is `ready` within a minute or two.
Options:

| Option | Values |
|---|---|
| `--postgres-major` | 15, 16, 17 or 18. Pin it, so you know which version you get. |
| `--class` | `development` (default), `burstable` or `production`, as your plan allows |
| `--region` | Defaults to the platform's default region |
| `--storage-bytes`, `--restore-window-seconds` | Default to your plan's allowance |

See what your plan and region support:

```sh
gregale postgres capabilities
```

It lists the PostgreSQL versions, compute classes, credential types, the
storage limit and the restore window.

## Create it from gregale.yaml

Declare the database next to your code, and the deploy creates it when it
is missing and binds it before the new version starts:

```yaml
databases:
  - database: orders
    create:
      postgres_major: 17
      class: development
  - database: orders
    env: MIGRATION_DATABASE_URL
    access: migration
```

- The settings under `create` are used once, the first time the name is
  missing. Later deploys leave the database alone: changing `postgres_major`
  there does not upgrade it, and removing the entry does not delete it.
- Put `create` on only one of the entries that name a database; the rest
  just add bindings.
- The deploy has to run with `postgres:manage` to make a database. A deploy
  token or a `deploy:write` key can attach a database that already exists,
  so create it once with your own login, then let CI deploy.

## How many you can create

Hobby allows one database, Pro three and Scale ten, and all of them share
one storage pool (1, 5 or 20 GiB). Every plan keeps seven days of restore
history. The full table, with compute hours, is in the
[overview](postgres.md#plans). Compute is billed only while a database is
awake; see [Scale-to-zero settings](postgres-scale-to-zero.md) and
[Usage, limits and overage](postgres-usage-limits.md). On Free the request
fails with `403 managed_postgres_not_in_plan`.

Each database lives in one zone, and Gregale does not promise high
availability for it. If something goes wrong, you recover with a
[point-in-time restore](postgres-point-in-time-restore.md) or, after a
delete, with [`recover`](postgres-delete-recover.md) within 7 days.

## Next

- [Connect an app to a managed PostgreSQL database](postgres-connect-app.md)
- [Run database migrations on deploy](postgres-migrations.md)
- [Managed PostgreSQL reference](postgres.md)
