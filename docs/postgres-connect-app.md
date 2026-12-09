# Connect an app to a managed PostgreSQL database

Attach a database to an app and Gregale delivers its connection URL as an
app secret. Your code reads one environment variable, and each app gets its
own database login.

## Attach the database

```sh
gregale postgres attach orders my-api --env DATABASE_URL
gregale postgres bindings list orders
```

- `--env` is the environment variable the app reads. It defaults to
  `DATABASE_URL`.
- `--scope` picks the environment, for example `staging`. It defaults to the
  linked project's environment.
- The app receives the secret once the binding is `ready`.
- Each binding has its own login. Detaching one app never affects another.

Or declare it in `gregale.yaml`, and `gregale deploy` binds it before the new
version starts:

```yaml
databases:
  - database: orders
    env: DATABASE_URL
    access: read_write
```

In a project with several apps, give each entry an `app`.

## Read it from your code

The URL is a standard PostgreSQL connection string with TLS. Use it as is.

Python with psycopg:

```python
import os
import psycopg

with psycopg.connect(os.environ["DATABASE_URL"]) as conn:
    row = conn.execute("select count(*) from orders").fetchone()
```

Node.js with `pg`:

```js
import pg from "pg";

const pool = new pg.Pool({ connectionString: process.env.DATABASE_URL, max: 5 });
const { rows } = await pool.query("select count(*) from orders");
```

Keep the pool small. Every instance of your app opens its own pool, and the
URL goes through a connection pooler; see
[Connection pooling](postgres-connection-pooling.md).

## Choose the access level

Attach the same database more than once to give an app different
credentials, each under its own key:

| Access | What it can do |
|---|---|
| `read_write` (default) | `SELECT`, `INSERT`, `UPDATE` and `DELETE` in the `public` schema, with row-level security enforced. No `CREATE`, `ALTER` or `DROP`. |
| `read_only` | Reads only. |
| `migration` | Schema changes. Only the release task receives it, never the serving instances. |
| `session` | The privileges of `read_write` over a direct connection, where `gregale postgres capabilities` lists it. |

```sh
gregale postgres attach orders my-api --access read_only --env READ_DATABASE_URL
gregale postgres attach orders my-api --access migration --env MIGRATION_DATABASE_URL
```

A `read_write` login cannot create tables. An app that runs its migrations
at startup fails with `permission denied for schema public`. Run them as a
release task instead; see [Run database migrations on deploy](postgres-migrations.md).

## Limits

- An app holds at most 25 managed PostgreSQL bindings on Hobby, 50 on Pro
  and 100 on Scale.
- A binding's key must start with a letter. It may not be `PORT` or use a
  prefix the platform reserves, such as `GREGALE_`.
- A bound app can always reach its database. Other destinations on port 5432
  stay closed unless the app declares that egress port (Pro and Scale).

## Detach

```sh
gregale postgres bindings list orders
gregale postgres bindings delete BINDING_ID
```

The app stops receiving the secret. A database with attached apps cannot be
deleted, so detach them first.

## Check the connection

```sh
gregale postgres doctor orders --app my-api
```

Doctor checks the database, the credential delivery and the latest release,
without waking the database. See
[Diagnose a database connection](postgres-doctor.md).
