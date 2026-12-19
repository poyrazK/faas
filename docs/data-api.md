# Data API

> Beta. The Data API is available on Hobby, Pro and Scale.

A Data API serves a managed PostgreSQL database over HTTP. Your tables become
REST endpoints, PostgreSQL row-level security (RLS) decides which rows each
caller sees, and `gregale data-api types` generates a typed client from the
same schema. Code written for Supabase works with a new URL and key.

This guide covers the everyday tasks. Every command, setting, limit and error
code is in the [Data API reference](data-api-reference.md). To try it locally
first, with no account, follow the [quickstart](data-api-onboarding.md).

Task guides:

- [Query a Data API](data-api/querying.md) and
  [authorize it with row-level security](data-api/authorization.md)
- [Deploy schema changes](data-api/migrations.md)
- [Store files](data-api-file-storage.md) and
  [keep results live](data-api-live-reads.md)
- [React to row changes](data-api-change-hooks.md) and
  [run scheduled jobs](data-api-scheduled-jobs.md)
- [Vector, full-text and hybrid search](data-api-vector-search.md)
- [Row history and restore](data-api-row-history.md)
- [Operate a Data API](data-api/operations.md) and
  [recover background work](data-api/workflows.md)

The Data API is available on the Hobby, Pro and Scale plans. It runs on
[managed PostgreSQL](managed-postgres.md), so create a database first.

## Create an API

Create a database, then an API on it. With one [Gregale Auth](application-auth.md)
app in your account, `data-api create` uses it to sign users in:

```sh
gregale postgres create shop-db
gregale data-api create shop-data --database shop-db
```

To pick an Auth app, pass `--auth shop-auth`. To use another identity provider,
pass its `--issuer`, `--jwks-url` and `--audience` instead. Tokens need `sub`
and `exp` claims and RS256 or ES256 signatures.

The API is an ordinary app: it parks when idle and wakes on the next request.
`create` prints a publishable key for browsers and anonymous clients;
`gregale data-api keys shop-data` shows it again.

See [Create an API](data-api-reference.md#create-an-api) and
[Delete an API](data-api-reference.md#delete-an-api).

## Define tables and who can read them

Put your schema in numbered SQL migrations under `migrations/sql/`. Each
`data-api deploy` applies new migrations before the new version starts:

```sh
gregale data-api deploy shop-data --migrations migrations
```

Tables in the `api` schema are served. Every served table needs RLS, so
PostgreSQL decides each row. `data-api policy add` writes a migration with a
common policy for you to review:

```sh
gregale data-api policy add api.notes --owner-column subject      # each user's own rows
gregale data-api policy add api.orders --tenant-column org_id     # one organization's rows
gregale data-api policy add api.products --public-read            # anyone may read
```

A relation readable without signing in must also be listed:

```sh
gregale data-api configure shop-data --public-read api.products
```

See [Authorizing a Data API](data-api/authorization.md),
[Define your application schema and authorization](data-api-reference.md#define-your-application-schema-and-authorization),
[Single-app projects](data-api-reference.md#single-app-projects) and
[Public reads](data-api-reference.md#public-reads).

## Query from your app

Generate types and use the `@gregale/data` client:

```sh
gregale data-api types shop-data --output src/database.types.ts
```

```ts
import { createDataClient } from '@gregale/data'
import type { Database } from './database.types.js'

const db = createDataClient<Database>({
  url: 'https://shop-data.gregale.app',
  accessToken: () => session.accessToken,
}).schema('api')
const { data, error } = await db.from('notes').select('id,body').limit(20)
```

`supabase-js` and `postgrest-js` work too: pass the API URL and the publishable
key. Python and Go clients come from `data-api types --language python|go`.

See [Querying a Data API](data-api/querying.md),
[Generate types and use the client](data-api-reference.md#generate-types-and-use-the-client),
[Python and Go clients](data-api-reference.md#python-and-go-clients) and
[Supabase client compatibility](data-api-compatibility.md).

## Call it from your backend

Trusted server code uses a server key instead of a user token. Server keys do
not bypass row-level security: a request with one matches the policies you
write for `gregale_access = 'server'`, or acts as one user with
`X-Gregale-Subject`. Limit a key to the tables and functions its backend
needs:

```sh
gregale data-api server-key create shop-data --read-only --relations api.orders
```

The key is printed once; keep it in your backend's secrets. Two slots let you
rotate without downtime: create a second key, move your backends, then
`server-key revoke` the first.

See [Server keys for trusted backends](data-api-reference.md#server-keys-for-trusted-backends).

## Store files

Add file storage with one migration, then upload and download under the same
tokens and RLS as your rows:

```sh
gregale data-api storage export > migrations/sql/0005_storage.sql
```

See [Store files with a Data API](data-api-file-storage.md).

## Keep results live

Live reads push changes to subscribed clients under the same RLS:

```sh
gregale data-api live enable shop-data
```

See [Keep Data API results live](data-api-live-reads.md).

## Move your data in

Load a CSV, JSON or NDJSON file into a table. Preview with `--dry-run`:

```sh
gregale data-api import shop-data orders orders.csv --dry-run
gregale data-api import shop-data orders orders.csv
```

Coming from Supabase or another Postgres host? `data-api move` copies the
schema, policies and rows from your machine; the source credentials never
leave it. Put the source's `postgres://` URL in `GREGALE_MOVE_SOURCE_URL`,
then copy, verify, and merge what changed before you switch:

```sh
gregale data-api move supabase shop-data
gregale data-api move supabase shop-data --verify
gregale data-api move supabase shop-data --since gregale-move-shop-data-default.json
```

Use `postgres` instead of `supabase` for any other host. Auth users move with
`gregale auth import --from supabase`, and Storage files with `--storage`.

See [Import data](data-api-reference.md#import-data) and
[Move from Supabase or another Postgres](data-api-reference.md#move-from-supabase-or-another-postgres).

## React to changes

Change hooks publish row changes as events, or call a webhook when a table
changes, with no extra app:

```sh
gregale data-api hooks export > migrations/sql/0006_change_hooks.sql
gregale data-api hooks enable shop-data
```

Scheduled jobs call one of your functions on a schedule:

```sh
gregale data-api cron add shop-data cleanup --call api.delete_expired_sessions \
  --schedule "0 3 * * *" --args '{"days":30}'
gregale data-api cron run shop-data cleanup
gregale data-api cron runs shop-data cleanup
```

See [React to row changes with change hooks](data-api-change-hooks.md) and
[Schedule database functions on a Data API](data-api-scheduled-jobs.md).

## Search

Add vector search to a table. Bring your own embeddings, or let the API embed a
text column through your AI integration:

```sh
gregale data-api search add api.docs --embed-with text-embedding-3-small --source title,body
```

See [Vector, full-text and hybrid search with a Data API](data-api-vector-search.md).

## Let agents use your data

Turn on the MCP data tools so agents connected to [Gregale's MCP server](mcp.md)
can read and change your rows under the same row-level security as your users.
Give one agent less, such as read-only access to some tables:

```sh
gregale data-api configure shop-data --mcp on
gregale mcp connection list
gregale data-api agents add shop-data support-bot --connection CONNECTION_ID \
  --tables orders,customers --read-only
gregale data-api agents activity shop-data --agent support-bot
```

To have a person approve agent writes, set approvals with
`gregale mcp approval set`.

See [Agent access through MCP](data-api-reference.md#agent-access-through-mcp).

## Watch usage and health

```sh
gregale data-api health shop-data
gregale data-api usage shop-data
gregale data-api configure shop-data --monthly-caps requests=5000000
```

A monthly cap stops serving the counted requests until the next month, so a
runaway client cannot surprise you on the bill.

See [Usage and monthly caps](data-api-reference.md#usage-and-monthly-caps) and
[Check liveness, readiness and recent failures](data-api-reference.md#check-liveness-readiness-and-recent-failures).

## Limits

Requests are bounded per request (time, rows, response bytes) and per caller
(rate and concurrency), so one client cannot crowd out the others. A request
over a limit gets a clear error with the limit and a `Retry-After` where
waiting helps. The values are in the reference:
[Runtime admission and overload](data-api-reference.md#runtime-admission-and-overload),
[Per-user request rate limits](data-api-reference.md#per-user-request-rate-limits),
[Total request deadline](data-api-reference.md#total-request-deadline) and
[Response byte limit](data-api-reference.md#response-byte-limit).
