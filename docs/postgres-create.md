# Create a managed PostgreSQL database

Gregale creates a PostgreSQL database for your app, hands it the connection
URL as a secret, keeps seven days of point-in-time restore, and stops the
compute while the database is idle. Managed PostgreSQL is included on the
Hobby, Pro and Scale plans.

## The quickest way: with your app

```sh
gregale add postgres --app my-api
```

`add postgres` creates a database named `<app>-postgres`, waits until it is
ready, and binds it to the app as `DATABASE_URL`. If a matching database
already exists, it reuses it. To attach an existing database instead, name
it with `--database orders`.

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

- `create` applies only when no database has that name. An existing
  database keeps its settings; a deploy never changes or deletes one.
- Declare `create` on one entry per database. Other entries for the same
  name only bind it.
- Creating a database needs a credential with `postgres:manage`. Deploy
  tokens and `deploy:write` keys can bind existing databases but not create
  them.

## Plans

| Plan | Databases | Pooled storage | Compute per month | Restore window | Classes |
|---|---:|---:|---:|---:|---|
| Free | — | — | — | — | — |
| Hobby | 1 | 1 GiB | 25 CU-hours | 7 days | development |
| Pro | 3 | 5 GiB | 75 CU-hours | 7 days | development, burstable |
| Scale | 10 | 20 GiB | 200 CU-hours | 7 days | development, burstable, production |

Storage is pooled across your databases. Compute is billed only while a
database is awake; see
[Scale-to-zero settings](postgres-scale-to-zero.md) and
[Usage, limits and overage](postgres-usage-limits.md). On Free, creating a
database answers `403 managed_postgres_not_in_plan`.

A database runs in a single zone, without a high-availability promise.
Point-in-time restore and the 7-day undo of a delete are the recovery paths.

## Next

- [Connect an app to a managed PostgreSQL database](postgres-connect-app.md)
- [Run database migrations on deploy](postgres-migrations.md)
- [Managed PostgreSQL reference](postgres.md)
