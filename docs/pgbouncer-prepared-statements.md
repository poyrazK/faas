# Fix "prepared statement does not exist" behind PgBouncer

Your app works against PostgreSQL directly. Behind PgBouncer in transaction
mode it fails under load with errors like these:

```text
prepared statement "S_1" already exists
prepared statement "_pg3_0" already exists
prepared statement "__asyncpg_stmt_2__" does not exist
prepared statement "stmtcache_aa5a550ff142..." does not exist
prepared statement "a1" does not exist
prepared statement "s2" does not exist
```

There are two fixes: let PgBouncer track prepared statements, or tell your
driver not to name them. You need one of them, not both. If your database is
[managed PostgreSQL on Gregale](#on-gregale), you need neither.

Every fix on this page is tested against a real PgBouncer in
[gregale-dev/pgbouncer-prepared-statements](https://github.com/gregale-dev/pgbouncer-prepared-statements),
which also reproduces each error.

## Why it happens

A prepared statement belongs to one PostgreSQL connection. In transaction
mode, PgBouncer can give your client a different PostgreSQL connection for
each transaction:

1. Your driver prepares `S_1` on server connection A.
2. Its next transaction runs on server connection B, which has no `S_1`:
   `does not exist`.
3. Another client gets connection A and prepares its own `S_1`:
   `already exists`.

One client on its own often lands on the same connection every time, so the
error can stay hidden until you have real traffic.

## Fix it in PgBouncer

PgBouncer 1.21 and later can prepare each client's statements on whichever
server connection runs them. Set `max_prepared_statements` above 0:

```ini
[pgbouncer]
pool_mode = transaction
max_prepared_statements = 200
```

Since PgBouncer 1.24, 200 is the default. Check the value you are running
in the PgBouncer admin console:

```sql
SHOW CONFIG;
```

This covers the prepared statements drivers send through the PostgreSQL
protocol. It does not cover SQL-level `PREPARE` and `EXECUTE`, or cursors.

Run PgBouncer 1.26.2 or later, whichever fix you choose. In every earlier
version, a client with one valid login can run SQL as another user when
PgBouncer is in transaction mode
([CVE-2026-145683](https://www.pgbouncer.org/changelog.html)). The same
release fixes CVE-2026-145681, a memory bug in prepared statement support.
Check your version in the admin console:

```sql
SHOW VERSION;
```

## Fix it in your driver

Use this when you run an older PgBouncer, or a hosted pooler whose settings
you can't change.

| Driver or ORM | Fails by default? | Fix |
|---|---|---|
| [node-postgres](#node-postgres-and-postgresjs) | Only with `name:` | Leave out `name` |
| [postgres.js](#node-postgres-and-postgresjs) | Only inside `sql.begin()` | `prepare: false` |
| [Prisma 7](#prisma) | No | None |
| [Prisma 6](#prisma) | Yes | `?pgbouncer=true` |
| [Drizzle](#drizzle) | Only with `.prepare("name")` | Leave it out, or `prepare: false` on postgres.js |
| [psycopg 3](#psycopg-and-asyncpg) | Yes, after 5 runs of a query | `prepare_threshold=None` |
| [asyncpg](#psycopg-and-asyncpg) | Yes | `statement_cache_size=0` |
| [SQLAlchemy](#sqlalchemy) | Yes | The setting of the driver under it |
| [Django](#django) | Only `.iterator()` | `DISABLE_SERVER_SIDE_CURSORS` |
| [pgx](#pgx) | Yes | `default_query_exec_mode=exec` |
| [JDBC](#jdbc-spring-boot-and-hibernate) | Yes, after 5 runs of a query | `prepareThreshold=0` |
| [Npgsql](#npgsql) | Only when you turn preparing on | Leave `Max Auto Prepare` at 0 |
| [Rails](#rails) | Yes | `prepared_statements: false` |

### node-postgres and postgres.js

`pool.query(text, values)` in node-postgres is safe. Passing a `name`
creates a named statement, so leave it out:

```js
await pool.query('select name from items where id = $1', [id]);
```

postgres.js names every statement. Outside a transaction it notices a missing
statement and tries again, so the problem only shows inside `sql.begin()`:

```js
const sql = postgres(process.env.DATABASE_URL, { prepare: false });
```

### Prisma

Prisma 7 with `@prisma/adapter-pg` works as it is. For Prisma 6, add
`pgbouncer=true` to the connection URL:

```text
DATABASE_URL="postgres://user:password@host:6432/app?pgbouncer=true"
```

### Drizzle

Queries are safe on both node-postgres and postgres.js until you call
`.prepare("name")`. On node-postgres, leave that call out. On postgres.js you
can keep it if you create the client with `prepare: false`.

### psycopg and asyncpg

```python
# psycopg 3
conn = psycopg.connect(url, prepare_threshold=None)

# asyncpg
pool = await asyncpg.create_pool(url, statement_cache_size=0)
```

### SQLAlchemy

Pass the driver's setting through `connect_args`:

```python
# postgresql+psycopg://
engine = create_engine(url, connect_args={"prepare_threshold": None})

# postgresql+asyncpg://
engine = create_async_engine(url, connect_args={"statement_cache_size": 0})
```

With SQLAlchemy 2.1 and asyncpg 0.32 that one setting is enough; you don't
need a `prepared_statement_name_func` as well.

With psycopg, code that never commits can hide the problem, because psycopg
forgets its prepared statements after a rollback. Test a path that writes.

### Django

Ordinary queries are safe: Django turns psycopg's prepared statements off.
`QuerySet.iterator()` is not. It opens a server-side cursor, which also
belongs to one PostgreSQL connection, and fails with
`cursor "_django_curs_..." does not exist`. `max_prepared_statements` does not
help with cursors, so set this behind any transaction pooler:

```python
DATABASES["default"]["DISABLE_SERVER_SIDE_CURSORS"] = True
```

### pgx

Add the mode to the connection string:

```text
postgres://user:password@host:6432/app?default_query_exec_mode=exec
```

### JDBC, Spring Boot and Hibernate

The setting belongs to the PostgreSQL JDBC driver, so it is the same in every
framework on top of it:

```text
jdbc:postgresql://host:6432/app?prepareThreshold=0
```

### Npgsql

Npgsql prepares nothing unless you ask. Leave `Max Auto Prepare` at 0, its
default, and don't call `Prepare()`.

### Rails

```yaml
# config/database.yml
production:
  url: <%= ENV["DATABASE_URL"] %>
  prepared_statements: false
```

## On Gregale

The `DATABASE_URL` of a [managed PostgreSQL](postgres.md) database goes
through a pooler in transaction mode that prepares your driver's statements
on whichever server connection runs them. Keep your driver's defaults. The
settings above also work, so you don't have to remove them when you move an
app here.

Cursors kept across transactions still break, as behind any transaction
pooler. In Django, set `DISABLE_SERVER_SIDE_CURSORS`. See
[Connection pooling](postgres-connection-pooling.md) for the other limits.

To get a database and an app that uses it:

```sh
gregale add postgres --app my-api
```

## Next

- [Connection pooling with managed PostgreSQL](postgres-connection-pooling.md)
- [Connect an app to a managed PostgreSQL database](postgres-connect-app.md)
- [Test your own driver](https://github.com/gregale-dev/pgbouncer-prepared-statements#run-it-yourself) against PgBouncer
