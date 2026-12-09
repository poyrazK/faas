# Connect an app to a managed PostgreSQL database

Attach a database to an app and Gregale delivers its connection URL as an
app secret. Your code reads one environment variable, and each app gets its
own database login.

## Attach the database

```sh
gregale postgres attach orders my-api --env DATABASE_URL
gregale postgres bindings list orders
```

- `--env` names the variable your code reads; leave it out for
  `DATABASE_URL`.
- `--scope` chooses which environment of the app gets it, such as `staging`.
  Without it, Gregale uses the environment your checkout is linked to.
- `bindings list` shows the binding as `ready` once the URL is delivered.
- Two apps on one database get two different logins, so you can cut one off
  without touching the other.

To keep this in your repository instead, list the database in
`gregale.yaml`; every `gregale deploy` makes sure the binding exists before
the new version takes traffic:

```yaml
databases:
  - database: orders
    env: DATABASE_URL
    access: read_write
```

When one `gregale.yaml` deploys several apps, say which app each entry is for
with `app`.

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
| `read_write` (default) | Reads and writes rows in `public`; row-level security applies. It cannot change the schema. |
| `read_only` | Reads only. |
| `migration` | Creates and alters tables. Gregale gives it to the release task alone; running instances never see it. |
| `session` | Same rights as `read_write`, without the pooler in between. Only where `gregale postgres capabilities` lists it. |

```sh
gregale postgres attach orders my-api --access read_only --env READ_DATABASE_URL
gregale postgres attach orders my-api --access migration --env MIGRATION_DATABASE_URL
```

A `read_write` login cannot create tables. An app that runs its migrations
at startup fails with `permission denied for schema public`. Run them as a
release task instead; see [Run database migrations on deploy](postgres-migrations.md).

## Limits

- Bindings per app: up to 25 on Hobby, 50 on Pro, 100 on Scale.
- A binding's key must start with a letter. It may not be `PORT` or use a
  prefix the platform reserves, such as `GREGALE_`.
- Your app's traffic to its own database is always allowed. To reach some
  other PostgreSQL server on port 5432, the app must declare that egress
  port, which Pro and Scale allow.

## Detach

```sh
gregale postgres bindings list orders
gregale postgres bindings delete BINDING_ID
```

The app stops receiving the secret. You also have to do this before you can
delete the database.

## Check the connection

```sh
gregale postgres doctor orders --app my-api
```

Doctor checks the database, the credential delivery and the latest release,
without waking the database. See
[Diagnose a database connection](postgres-doctor.md).
