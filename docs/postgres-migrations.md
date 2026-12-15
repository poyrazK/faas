# Run database migrations on deploy

Run your schema migrations as a release task: Gregale runs it once per
deploy, before the new version takes traffic, with a credential that only the
release task receives. If it fails, the previous version keeps serving.

## Why not at app startup

An app's `DATABASE_URL` is a `read_write` login. It reads and writes rows in
`public` but cannot `CREATE`, `ALTER` or `DROP`, so a migration run at
startup fails with `permission denied for schema public`. Running
migrations at startup would also run them on every instance and every cold
start.

## Set it up

Bind the database a second time with `migration` access:

```sh
gregale postgres attach orders my-api --access migration --env MIGRATION_DATABASE_URL
```

Or create both bindings in one step:

```sh
gregale add postgres --app my-api --with-migrations
```

Then point your release command at `MIGRATION_DATABASE_URL`. In
`gregale.yaml`:

```yaml
release:
  command: python migrate.py
databases:
  - database: orders
    env: DATABASE_URL
  - database: orders
    env: MIGRATION_DATABASE_URL
    access: migration
```

Or in a Procfile:

```text
release: npm run migrate
```

A minimal migration script:

```python
import os
import psycopg

with psycopg.connect(os.environ["MIGRATION_DATABASE_URL"], autocommit=True) as conn:
    conn.execute("""
        CREATE TABLE IF NOT EXISTS items (
            id serial PRIMARY KEY,
            name text NOT NULL,
            created_at timestamptz NOT NULL DEFAULT now()
        )
    """)
```

Most tools read their URL from an environment variable: point Alembic,
Prisma, Drizzle, Knex or `golang-migrate` at `MIGRATION_DATABASE_URL`.

## How it runs

- The release task runs once per deploy, after the build and before the new
  version serves. Serving instances never receive `MIGRATION_DATABASE_URL`.
- The `migration` login connects directly, not through the pooler, so session
  settings and session advisory locks work.
- Tables it creates are readable and writable by the app's `read_write`
  login.
- A failed release command fails the deploy and leaves the previous version
  serving. `gregale postgres doctor orders --app my-api` shows the result of
  the latest release command; see
  [Fix a failed release command](release-command-failures.md).

## Write migrations that survive a rollback

A rollback deploys the earlier code. It never undoes a migration. Keep each
release compatible with the schema before and after it:

1. Add the new column or table, nullable or with a default.
2. Deploy code that writes both shapes.
3. Backfill.
4. Drop the old shape in a later release.

When a migration has gone wrong, a rollback can also restore the database to
the start of the release; see
[Undo a bad migration](rollback-with-database.md).

## Try a migration on a copy first

Branch the database, run the migration against the branch, and throw it
away:

```sh
gregale postgres branch orders orders-try --ttl 2h
```

See [Branch a database](postgres-branches.md).
