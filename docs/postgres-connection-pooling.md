# Connection pooling with managed PostgreSQL

`read_write` URLs, and `read_only` ones unless they reach a replica, go
through a connection pooler in transaction mode. Many app instances share a
few server connections. The trade-off: a server connection belongs to your
client only for the length of one transaction.

## What does not work through the pooler

Session state does not carry from one transaction to the next, so these
break, often silently:

| Feature | Use instead |
|---|---|
| `SET` outside a transaction | `SET LOCAL` inside a transaction |
| `LISTEN` and `NOTIFY` | A queue, or a `session` binding |
| Session-level advisory locks (`pg_advisory_lock`) | Transaction-level locks (`pg_advisory_xact_lock`, `pg_try_advisory_xact_lock`) |
| SQL-level `PREPARE` and `EXECUTE` | Your driver's prepared statements, which work |
| Cursors kept across transactions (`DECLARE ... WITH HOLD`, Django's `.iterator()`) | A cursor inside one transaction; in Django, `DISABLE_SERVER_SIDE_CURSORS = True` |
| Temporary tables kept across transactions | A real table, or a `session` binding |

A quick test with one client can make these look fine: with no other
traffic, your next statement often lands on the same server connection.
Under load it lands on another one, where the `SET` never happened, the
`LISTEN` is not registered and the lock is not held. Test with the
replacements above, not with a single request.

A `read_write` login cannot create temporary tables at all; the attempt
fails with `permission denied to create temporary tables`.

## Set a timeout per transaction

```python
with conn.transaction():
    conn.execute("SET LOCAL statement_timeout = '2s'")
    conn.execute("select * from orders where customer_id = %s", (customer_id,))
```

`SET LOCAL` lasts until the transaction ends, so it stays on the server
connection that runs your query.

## Size your pool

Every instance of your app has its own client pool. Keep it small, a few
connections per instance: the pooler multiplexes them, and a large client
pool only adds idle connections. As a guide, set the pool's maximum to your
instance's concurrency.

## When the app needs session state

A `migration` binding connects directly and supports everything above, but
only the release task receives it. When serving code needs session state,
for example `LISTEN`, bind a `session` credential where
`gregale postgres capabilities` lists it:

```sh
gregale postgres capabilities
gregale postgres attach orders my-api --access session --env SESSION_DATABASE_URL
```

Each instance then holds its own server connections. A `session` login
allows at most 42 connections across every instance of the app, and further
connections are refused with `too many connections for role`. Keep it for
the code that needs it, and send ordinary queries through the pooled
`read_write` binding.

## Next

- [Connect an app](postgres-connect-app.md)
- [Fix "prepared statement does not exist" behind PgBouncer](pgbouncer-prepared-statements.md),
  if you also run your own pooler
- [Run database migrations on deploy](postgres-migrations.md)
- [Troubleshoot managed PostgreSQL](postgres-troubleshooting.md)
