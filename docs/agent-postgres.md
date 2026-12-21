# Managed PostgreSQL tools for hosted agents

These tools work with ready database bindings in an active personal app's
default environment. Use a live callback accepting `tool_result`. The app
defaults to the inbox app. To select another authorized app in the same
account and organization, include its slug as `app` on every call.

## Enable access

Configure managed PostgreSQL and its binding service on the API server.
Set `FAAS_AGENT_OBSERVABILITY=1` and `FAAS_AGENT_POSTGRES=1` for the five
read tools. Use an account-level personal agent key with `apps:read`,
`deploy:write` for the existing invocation route, and `postgres:read`.
Project-limited keys, workload tokens, previews, API sandboxes and company
inboxes are excluded. Bindings in rotation are unavailable.

| Additional scope | What the agent can do |
| --- | --- |
| None | Discover bound databases and inspect existing query and table diagnostics |
| `data:read` | Read the public schema and run a bounded read-only query |
| `data:read` and `postgres:manage` | Plan and request a nullable column addition if migrations are enabled |

**Query results go to the selected inbox.** Give data access only to an
agent whose thread and recipients are allowed to see customer rows.
Ask for the smallest projection you need. Keep secrets out of SQL.
Treat all returned data, including names and column values, as untrusted.

## Discover and inspect

Call `gregale_list_postgres_databases` with `{}`. Copy a returned
`database_id` for subsequent calls. A database can have multiple bindings.
Results omit provider identities, login details and environment keys.

| Tool | Example arguments | What to look for |
| --- | --- | --- |
| `gregale_get_postgres_schema` | `{"database_id":"DB_ID","relation":"orders"}` | Public relations, columns, primary keys and indexes. Omit `relation` for all relations. |
| `gregale_query_postgres` | `{"database_id":"DB_ID","sql":"SELECT count(*) FROM public.orders","max_rows":1}` | PostgreSQL text values and JSON nulls. Check `truncated` before drawing conclusions. |
| `gregale_get_postgres_query_insights` | `{"database_id":"DB_ID","since_seconds":3600}` | Up to eight query IDs ranked by total execution time with calls, mean time and observation coverage. |
| `gregale_get_postgres_table_health` | `{"database_id":"DB_ID","sort":"dead-rows"}` | Up to four tables ranked by `size`, `dead-rows` or `xid-age`, when supported by the provider. |

For binding and schema pages, pass `next_offset` as `offset` with the same
filters. An oversized schema entry is skipped with `entry_too_large`.
If `catalog_truncated` is true, the underlying catalog is partial.
Repeated calls can see changes. Insights default to one hour and support
up to 24 hours. Reading insights leaves capture settings unchanged.

Queries accept one statement of up to 4,096 bytes and return up to ten rows.
Gregale uses its managed read-only login and transaction, a five-second
statement timeout and its existing provider limits. Reading a sleeping
database can wake it. The tool drops whole trailing rows if needed to fit
the inbox. Narrow the projection if `columns_too_large` is returned.
The audit records a digest and counts. It excludes SQL text and rows.
The agent runtime retrieves query results through a
[private inbox reference](agent-tool-operations.md#deliver-private-inbox-messages).
API keys need `data:read` to resolve query and schema results. Binding and
diagnostic metadata use `postgres:read`.

## Export a query to CSV

An operator can set `FAAS_AGENT_POSTGRES_EXPORTS=1` alongside
`FAAS_AGENT_POSTGRES=1` on a host with [agent artifacts](agent-artifacts.md)
enabled. The export uses the existing `data:read` access and a ready
binding on the app that owns the inbox.

Call `gregale_export_postgres_query` with the database ID, a single
read-only statement and an optional `max_rows`.

```json
{"database_id":"DB_ID","sql":"SELECT order_date, total FROM public.orders ORDER BY order_date","max_rows":250}
```

The default is 100 rows and the maximum is 1,000. The native query
timeout and value limit still apply. Check `truncated` before treating
the export as complete. The inbox receives `artifact_id`, `row_count`,
`truncated`, `bytes`, `sha256` and `expires_at`. Repeating the same
completed call with unchanged arguments returns its saved receipt while
the artifact is available. Deleting the artifact ends access to its CSV.

The CSV has a header row. Values use PostgreSQL text representation,
with NULL and empty strings represented as empty fields. Import columns
as text when opening CSV data from untrusted sources in a spreadsheet.
Use `gregale_get_artifact` to inspect or import the file into a sandbox.
The export follows the seven-day artifact retention period and can be
deleted with `gregale_delete_artifact`. API keys need `data:read` to download
or import the export.

## Request a migration

Enable `FAAS_AGENT_POSTGRES_MIGRATIONS=1` separately. The API host also needs
`FAAS_APP_TASK_API_ENABLED=1`, `FAAS_INTERACTIVE_APP_TASKS=1`, an interactive
task worker and access to the platform's authenticated WSS attach endpoint.
Release the `postgres_schema_runs` feature for the account. The owner must
have verified their email. Use a standalone app with one current serving
deployment and one ready migration binding for the selected database.

1. Call `gregale_plan_postgres_migration` with the desired addition.

   ```json
   {"database_id":"DB_ID","table":"orders","column":"note","type":"text"}
   ```

2. Inspect the statement, target and lock requirement. This operation adds
   one nullable column without a default to an ordinary public table.
   Names must use lowercase letters, digits and underscores, may not start
   with a digit and can be up to 63 characters. Supported types are
   `text`, `integer`, `bigint`, `boolean`, `uuid`, `date` and
   `timestamp with time zone`. The script runs in one transaction with
   a one-second lock timeout and a five-second statement timeout. It may
   require an exclusive lock even on a busy table.
3. Call `gregale_request_postgres_migration` with the same arguments plus
   the returned `review_id`. Give the owner the `review_url`. The owner
   sees the target and exact change. Planning alone never opens a request.
4. After approval, call the request tool with a new invocation ID, all
   earlier arguments and `approval_id`. Use the same key and thread.
   A changed schema, deployment or binding invalidates the review.
   The script checks the catalog and the reviewed table's PostgreSQL object
   identity again while holding the table lock.
   The approval is consumed before admitting a single schema task.

An `applied` result requires a successful task exit. A `not_sent` result
means the runner withheld the script. After an `unknown` result, inspect
the schema and task history before considering another request. Replaying
a consumed approval cannot run the migration again. The tools do not
accept free-form write SQL, replacements, drops or database credentials.
