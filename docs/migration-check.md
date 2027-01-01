# Check SQL migrations before a release

> Preview. Available on every plan for accounts with the preview.

Your release command runs while the old release still serves requests. A
migration that drops or renames something the old release uses breaks it for
that time, and a rollback cannot bring the data back. Others lock a table and
make requests wait.

The migration check reads the new SQL migrations of a deploy before the build
and tells you about both. It runs on every source deploy that has a
[release command](release-command-failures.md). It reads files only: it does
not connect to your database.

## What you see

`gregale deploy` prints the risks right after it sends the source:

```text
2 risk(s) in this release's SQL migrations
Can break the release that is serving:
  drizzle/0042_cleanup.sql:3 drops column users.email
    Release code that no longer reads or writes the column first, then drop it in a later release.
Can lock a table it uses:
  drizzle/0043_index.sql:1 blocks writes to orders while an index is built
    Build the index with CREATE INDEX CONCURRENTLY outside a transaction, then add a constraint USING INDEX if one is needed.
```

Read the check of any release later, also in CI:

```sh
gregale release migrations v42 --app my-api
gregale release migrations v42 --app my-api --check   # exit 1 when it found risks nobody accepted
```

The API has the same at `GET /v1/deployments/{id}/migration-check`.

## What it finds

| Code | Statement | Effect |
|---|---|---|
| `table_dropped` | `DROP TABLE`, `DROP VIEW` | breaks the serving release |
| `table_renamed` | `RENAME TO` | breaks the serving release |
| `column_dropped` | `DROP COLUMN` | breaks the serving release |
| `column_renamed` | `RENAME COLUMN` | breaks the serving release |
| `column_made_required` | `SET NOT NULL` | breaks the serving release when it leaves the column empty |
| `required_column_added` | `ADD COLUMN … NOT NULL` without a default | breaks the serving release's inserts |
| `table_rewritten` | a new column with a default computed for each row, such as `gen_random_uuid()` | locks the table |
| `column_type_change_may_rewrite` | `ALTER COLUMN … TYPE` | locks the table |
| `constraint_checks_table` | a foreign key or check without `NOT VALID` | locks the table |
| `index_build_blocks_writes` | an index without `CONCURRENTLY`, or a new unique or primary key | locks the table |

Tables and columns that the same release creates are not in use yet, so changes
to them are fine. A table created with `IF NOT EXISTS` may already be there, so
dropping or renaming it is still reported.

## Which files it reads

The `.sql` files below a `migrations`, `migration`, `migrate` or `drizzle`
directory, which covers Prisma, Drizzle, Flyway, goose, dbmate, golang-migrate
and Supabase. Down migrations are left out. When the app's root directory in a
monorepo has none, the check uses those of the whole repository.

A migration is new when the release that is serving did not have the file with
the same content. The first release checked has nothing to compare with, so
warnings start with the one after it.

The check does not see:

- migrations written in code, such as Rails, Django, Knex or TypeORM ones;
- SQL inside functions and `DO` blocks;
- what your code uses: it warns about every dropped column, also an unused one.

Files that are not PostgreSQL are listed as unread. They never block a deploy.

## Allow a statement you intend

Dropping a column is right once no serving release uses it. Say so in the
migration, above the statement or at the end of its last line:

```sql
-- gregale:allow-risk: nothing has read this since v41
ALTER TABLE users DROP COLUMN email;
```

This also works for Git pushes and projects.

## Refuse risky deploys

By default the check warns and the deploy goes on. To refuse the deploy before
its build instead:

```sh
gregale app update my-api --migration-check block
```

A refused deploy answers `422 migration_risks_found` with the statements. To
deploy it once anyway:

```sh
gregale deploy --accept-migration-risks
```

In the API this is `accept_migration_risks` on the source deploy. Retries and
rebuilds of an earlier release, and pull request previews, are never refused.
When the check itself fails, the deploy goes on and the check's status is
`unavailable`.

Agents on the [MCP server](mcp.md) read the same result with
`gregale_get_migration_check` from the `release` toolset.
