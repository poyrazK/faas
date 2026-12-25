# Managed PostgreSQL

Hobby, Pro and Scale include managed PostgreSQL. The Free plan has no
managed PostgreSQL database. Hobby costs $10 a month and includes one
database with 1 GiB of storage. [Compare plan limits](#plans).

Gregale delivers the database URL to your app as a secret, keeps a
point-in-time restore window and stops compute while the database is idle.

To check availability for your plan and region, run:

```sh
gregale postgres capabilities --region eu-central-1
```

Operators: see the [operator guide](managed-postgres.md).

## Guides

- [Create a managed PostgreSQL database](postgres-create.md)
- [Connect an app to a managed PostgreSQL database](postgres-connect-app.md)
- [Connection pooling with managed PostgreSQL](postgres-connection-pooling.md)
- [Fix "prepared statement does not exist" behind PgBouncer](pgbouncer-prepared-statements.md)
- [Run database migrations on deploy](postgres-migrations.md)
- [Move an existing PostgreSQL database to Gregale](https://gregale.dev/docs/postgres-import)
- [Rotate managed PostgreSQL credentials](postgres-rotate-credentials.md)
- [Diagnose a PostgreSQL connection with doctor](postgres-doctor.md)
- [Scale-to-zero settings for managed PostgreSQL](postgres-scale-to-zero.md)
- [Why is my PostgreSQL database awake?](postgres-why-awake.md)
- [Managed PostgreSQL usage, limits and overage](postgres-usage-limits.md)
- [Restore a PostgreSQL database to a point in time](postgres-point-in-time-restore.md)
- [Undo bad data: restore and switch an app](postgres-restore-and-switch.md)
- [Run PostgreSQL restore drills](postgres-restore-drills.md)
- [Monitor PostgreSQL recovery](postgres-recovery-monitoring.md)
- [Schedule PostgreSQL restore drills with row checks and release policies](postgres-restore-drill-schedules.md)
- [Rehearse app recovery from a PostgreSQL restore](postgres-recovery-rehearsals.md)
- [Branch a managed PostgreSQL database](postgres-branches.md)
- [Change a PostgreSQL database's compute class](postgres-resize.md)
- [Delete, recover and purge a PostgreSQL database](postgres-delete-recover.md)
- [Troubleshoot managed PostgreSQL](postgres-troubleshooting.md)
- [Triage a PostgreSQL incident](postgres-incident-triage.md)
- [Catch PostgreSQL query regressions around a release](postgres-query-regressions.md)

## Plans

| Plan | Databases | Pooled storage | Compute per month | Included restore history | Restore window | Classes |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| Free | — | — | — | — | — | — |
| Hobby | 1 | 1 GiB | 25 CU-hours | 1 GiB | 7 days | development |
| Pro | 3 | 5 GiB | 75 CU-hours | 5 GiB | 7 days | development, burstable |
| Scale | 10 | 20 GiB | 200 CU-hours | 20 GiB | 7 days | development, burstable, production |

- The Free plan includes no managed PostgreSQL: create, `gregale dev
  --postgres`, a Compose `postgres` service and restores answer
  `403 managed_postgres_not_in_plan` there. Upgrade to Hobby or above for a
  database.
- Storage is pooled across your databases: one database may use the whole
  pool.
- Compute suspends when a database is idle, by default after 2 minutes
  without activity, and every wake bills at least that long. Choose the time
  per database, from 1 minute to 1 hour, with
  `gregale postgres suspend-timeout set`, and let a waking app start its
  database early with `gregale postgres app-wake set`. See
  [Scale-to-zero settings](postgres-scale-to-zero.md).
  Always-on compute is not part of these plans.
- Restore history (what point-in-time restore keeps) and snapshots are
  included up to the size of the storage pool, averaged over the month.
- Without overage, storage is a limit and nothing past the plan is billed.
  Compute, storage, restore history and egress past the plan are billed only
  when you turn on overage; see [Usage and limits](#usage-and-limits).
- A database runs in a single zone. Gregale makes no high-availability
  promise for it; point-in-time restore and the 7-day undo of a delete are the
  recovery paths.
- A plan downgrade waits until your databases fit the new plan: the refusal
  lists the databases to delete and the ones to move to a class the plan
  includes. A database whose delete is scheduled no longer counts.
- A plan can also drop without that check, for example when a subscription
  ends. Databases the new plan no longer includes are then suspended:
  - your oldest databases are kept, up to the plan's database limit;
  - a newer one shows `plan_excess: database_limit`;
  - one in a class the plan does not include shows
    `plan_excess: service_class`.

  `get`, `list` and the dashboard show it, and you get an email. Its data,
  credentials and app bindings are kept, but it does not start until you
  upgrade, delete a database, or resize it to an included class. The next
  usage sweep, within minutes, resumes it.
  - A database still suspended 30 days later is deleted. The email names the
    date, and a reminder follows a week before it. Its app bindings are
    removed, and `gregale postgres recover` brings it back for 7 days after
    that.
- A subscription that ends drops the account to Free, which includes no
  databases, so every database it holds is suspended this way.

## Create a database

```sh
gregale postgres create orders
gregale postgres get orders
```

The database starts in `provisioning` and moves to `ready`. Options:

- `--region REGION`: optional. New databases go to the platform default
  region; `gregale postgres capabilities` shows it.
- `--class development|burstable|production`: the compute class your plan
  allows. The default is `development`.
- `--postgres-major N`: the PostgreSQL major version, 15 to 18. The default is
  16. PostgreSQL 14 reached its end of life in November 2026 and is not
  supported.
- `--storage-bytes N` and `--restore-window-seconds N`: default to your plan's
  allowance.

To create a database and attach it to an app in one step:

```sh
gregale add postgres --app my-api
gregale add postgres --database orders --app my-api --env production
```

`add postgres` reuses a matching database when there is one. Otherwise it
creates one named `<app>-postgres`, waits until it is ready, and binds it to
the app as `DATABASE_URL`. `--database` attaches an existing database by name
or ID. New databases are placed in the platform default region.

Add `--with-migrations` to prepare both `DATABASE_URL` for the app and
`MIGRATION_DATABASE_URL` for its release task. Preview the setup first with
`--dry-run`:

```sh
gregale add postgres --app checkout --scope staging --region eu-central-1 --with-migrations --dry-run --json
gregale add postgres --app checkout --scope staging --region eu-central-1 --with-migrations --json
```

The preview shows which resources Gregale would create or reuse and the
conflicts it found in that scope. The server checks availability and quota
again when applying the setup. If setup is interrupted, rerun the same
command. An incomplete JSON result includes any known database and binding
IDs and their last observed states. After setup, run the app's checked-in
release command through a deployment. The result includes a scoped doctor
command. When the release is serving, doctor can suggest a connection
probe for that release.

Agents can preview and apply the same setup through [MCP provisioning](mcp.md#provision-a-domain-data-and-crons).
Pass `project` and `environment` to select a registered environment, `database`
to reuse an existing database, and `with_migrations: true` to plan both bindings.
The preview's `provision.postgres_setup` reports the proposed actions and
conflicts. Apply with the returned `plan_id` and reuse that ID after a timeout.

## Connect an app

To connect an app to Postgres, attach the database to it. Gregale delivers
the connection URL as an app secret:

```sh
gregale postgres attach orders my-api --env DATABASE_URL
```

- `--scope` picks the environment. It defaults to the linked project's
  environment.
- The app receives the secret once the binding is `ready`. Each binding has
  its own login, so detaching one app never affects another.
- A bound app can reach its database on every plan. Other destinations on port
  5432 stay closed unless the app declares that egress port (Pro and Scale).

> **Schema changes need a second binding.** The default `read_write` access
> can read and write rows in `public` but cannot `CREATE`, `ALTER` or `DROP`
> anything, so a migration run at app startup fails with `permission denied`.
> Attach the database again with `--access migration --env MIGRATION_DATABASE_URL`
> and run your migration tool as a release task pointed at that URL. Serving
> instances never receive it. The access levels are listed under
> [Connect from your laptop](#connect-from-your-laptop).

[Try the migration and runtime roles on a disposable app](https://gregale.dev/docs/postgres-migration-role-vs-app-role).

### Declare the database in gregale.yaml

Instead of `gregale postgres attach`, you can declare the database in
`gregale.yaml`, and `gregale deploy` binds it before it starts the new
compute:

```yaml
databases:
  - database: orders       # name or ID
    scope: production      # defaults to default
    env: DATABASE_URL      # defaults to DATABASE_URL
    access: read_write
```

- A binding that is still provisioning blocks the deploy with an error you can
  retry.
- In a project with several apps, give each entry an `app`.
- All of one deployment's database entries use the same scope.

Add `create` to have the deploy create the database when none with that name
exists, so a new project needs no `gregale postgres create` first:

```yaml
databases:
  - database: chronolake-db
    app: gateway
    create:                # or `create: true` for the defaults
      postgres_major: 17
      class: development   # development (default), burstable or production
      scale_to_zero: true  # default
      region: us-east-1    # defaults to your default region
  - database: chronolake-db
    app: gateway
    env: MIGRATION_DATABASE_URL
    access: migration
```

- `create` applies only when the database is missing: an existing database
  keeps its settings, and the deploy never changes or deletes one.
- Declare `create` once per database; other entries for the same name bind it.
- A project deploy lists the database under **Managed PostgreSQL (provided by
  this deploy)** before you apply. The database counts against your plan's
  limit, and the plan stops before creating anything when it would not fit.
- `gregale deploy` of a single app waits up to three minutes for the new
  database. A project deploy reserves the bindings right away and delivers each
  key once the database is ready, usually before the first build ends.
- Creating a database needs a credential with `postgres:manage`. Deploy
  tokens and `deploy:write` keys can bind existing databases but not create
  them.

## Diagnose an app's database

```sh
gregale postgres doctor orders --app checkout --scope staging
gregale postgres doctor orders --app checkout --scope staging --env ORDERS_DATABASE_URL --json
```

Doctor checks database state and connection holds, credential delivery and
rotation, and the latest attempted deployment's release command. It lists
the deployments currently serving in the selected scope, so you can see when
a failed release leaves an earlier version serving.

When a deploy can identify the affected database and binding, its failure
output includes a doctor command for that target and any releases still
serving in the same scope. Agents can use
[`gregale_diagnose_postgres`](mcp.md#query-postgresql) to diagnose a binding
by key.

The app and scope default to the linked context. Outside a linked checkout
pass `--app`, and the scope defaults to `default`. Use `--env` for an app
that uses a key other than `DATABASE_URL`. For an organization database use
`gregale --org ORGANIZATION postgres doctor`.

Doctor reads metadata and leaves sleeping databases idle. When the database
and runtime binding are ready, it prints a separate
[`app binding verify` command](service-bindings.md#verify-a-binding-with-a-canary) for each
serving deployment and the selected key. Running the probe can wake the
database. It checks a connection from the deployment and runs `SELECT 1`.
Verify the resulting schema separately.

JSON includes the exact target, the latest attempt's `deployment_id`, and
`serving_deployment_ids`. An empty serving list means no release is serving
in that scope. A null list means the serving set is unavailable. When a
connection probe is available, `connectivity_probes` contains its deployment
ID and command arguments. Each entry in `checks` has a stable
`name`, `status` and `code`. A `next_action` identifies the follow-up when
one is needed. Exit status is 0 when every check is `ok` or `na` and 1 for
`fail`, `pending` or `unknown`. Errors resolving the app or database use the
usual CLI error format and exit codes.

For an incident report with live pressure, blocker sessions and lock waits,
see [Triage a PostgreSQL incident](postgres-incident-triage.md). To compare
query performance around a release and preview connection capacity for a
rollout, see
[Catch PostgreSQL query regressions around a release](postgres-query-regressions.md).

## Connect from your laptop

> `postgres connect` and `postgres query` run through an interactive session
> in a task VM of the bound app. Where the installation has interactive
> sessions off, they answer "Interactive sessions unavailable". Two paths
> always work there: put schema changes in `release.command` with a
> `--access migration` binding (`MIGRATION_DATABASE_URL`), and run one-off
> SQL with `gregale app exec <app> -- psql "$DATABASE_URL" -c '<sql>'` when
> the app's image has `psql`.

`gregale postgres connect` opens `psql` on your machine against a managed
database, through an app that is bound to it:

```sh
gregale postgres connect orders
gregale postgres connect orders --access read_only -- -c 'select count(*) from segments'
gregale postgres connect orders --proxy --port 5433   # for a GUI client
```

It starts a task VM of a bound app to read that binding and relays a local
port to the database through
[`gregale app port-forward`](apps.md). TLS still verifies the database's own
host name, and the password reaches `psql` in its environment, so it is never
printed or put on the command line. With `--proxy` the tunnel stays open for
another client; take the password from the app's binding.

- It picks a `ready` binding, preferring `read_write`, then `migration`, then
  `read_only`. Choose one with `--app`, `--env` or `--access`.
- It needs [app tasks](apps.md) on your plan and `psql` on your machine (or
  `--proxy`). The app's image needs `printenv`, which Debian, Ubuntu and
  Alpine images include.

Choose the credential with `--access`:

| Access | Use it for |
| --- | --- |
| `read_write` (default) | The app's queries: SELECT, INSERT, UPDATE and DELETE in the `public` schema, with row-level security enforced. |
| `read_only` | Read-only queries, for example `--env READ_DATABASE_URL`. |
| `migration` | Schema changes. Only the release task receives it, never the serving instances. |
| `data_api` | The [Data API](data-api.md). |
| `session` | The same privileges as `read_write` over a direct connection, for serving code that needs session state. |

`read_write` and `data_api` URLs, and `read_only` ones unless they reach a
replica, go through a connection pooler in transaction mode. Session state does not carry from one transaction to the
next, so these don't work through it:
- `SET` outside a transaction (use `SET LOCAL` inside one);
- `LISTEN` and `NOTIFY`;
- session-level advisory locks (use transaction-level ones);
- SQL-level `PREPARE` (driver prepared statements work);
- temporary tables kept across transactions.

A `migration` binding connects directly and supports all of them, but only the
release task receives it. When the serving app itself needs one of them, bind
a `session` credential instead:

```sh
gregale postgres attach orders my-api --access session --env SESSION_DATABASE_URL
```

Each serving instance then holds its own server connections, so keep its pool
small: a `session` login allows at most 42 connections across every instance
of the app (2 per instance at Scale concurrency), and further connections are
refused with "too many connections for role". Keep ordinary query traffic on a
pooled `read_write` binding. `session` is offered only where the database
backend has qualified it (`gregale postgres capabilities` lists it).

An app holds at most 8 managed PostgreSQL bindings on Free, 25 on Hobby, 50 on
Pro and 100 on Scale. A binding's environment key must start with a letter and
may not be `PORT` or start with `GREGALE_` or `FAAS_`, which the platform sets.

Run migrations as a release task, with a Procfile `release: npm run migrate` or
`release.command` in `gregale.yaml`, and point the migration tool at a
`migration` binding (its key defaults to `MIGRATION_DATABASE_URL`, so it never
takes the running app's `DATABASE_URL`):

```sh
gregale postgres attach orders my-api --access migration --env MIGRATION_DATABASE_URL
```

A failed release command leaves the previous deployment serving. A rollback
never undoes a migration; see
[Releases that change the database](releases.md#releases-that-change-the-database).

To rotate a credential, run `gregale postgres bindings list orders`, then
`gregale postgres bindings rotate BINDING_ID --wait`. Rotation returns once
the new credential is active. `--wait` polls until `rotation_pending` clears,
for up to five minutes (`--wait-timeout`).

Rotation recovery queues the runtime refresh even if the original request
fails or the worker restarts. The previous serving credential stays valid
until that refresh is confirmed; retrying rotation reuses its generation.

The `rest-api-postgres` and `rest-api-postgres-python` starters
(`gregale init --template rest-api-postgres`) already use this layout. They
adopt rotated credentials and reconnect after a restore. See the
[pool runtime guide](postgres-pool-runtime.md).

## Run SQL from the CLI

`gregale postgres query` (alias `postgres sql`) runs a query against a managed
database, through the same bound-app tunnel as above, and prints the rows. It needs no `psql`, so scripts and coding agents
can use it:

```sh
gregale postgres sql orders "select status, count(*) from orders group by 1"
gregale postgres sql orders --file audit.sql --json
gregale postgres sql orders --write "update orders set status = 'void' where id = 42"
```

- It is read-only unless you pass `--write`. A read runs as the only statement
  of a `READ ONLY` transaction that is always rolled back, on a `read_only`
  binding when the database has one. A second statement, or one that writes,
  fails with a hint. Without a `read_only` binding it uses the app's
  credential, so functions with side effects that a read-only transaction
  still allows (`pg_terminate_backend`, advisory locks) run with that role's
  rights; attach a `read_only` binding for a hard boundary.
- `--write` runs the text as a script on a `read_write`, `migration` or
  `session` binding and commits it. To try a destructive change first, run it
  on a [branch](#branches): `gregale postgres branch orders pr-42 --ttl 2h`,
  attach the branch to an app, then `gregale postgres sql pr-42 --write …`.
- `--max-rows` (default 500) caps the rows kept per result, and `--timeout`
  (default 30 s) bounds each run: the statement timeout for a read, a cancel
  of the whole script for `--write`.
- With `--json`, numbers, booleans and `json`/`jsonb` stay typed, `NULL` is
  `null`, and every other value is its PostgreSQL text form. Each result also
  lists its column names and types and the command tag (`SELECT 1204`, which
  counts every row, kept or not).

## Restore to a point in time

A restore creates a new database from any moment inside the 7-day restore
window. The source database and its apps are not changed.

```sh
gregale postgres restore orders --name orders-before-import --point-in-time 2026-10-30T09:00:00Z
```

`gregale postgres get` and `doctor` show how far back you can restore
(`restore_readiness` in JSON) and the latest verified restore. How to read
them, and how a restored copy counts toward your plan, is in
[Restore a database to a point in time](postgres-point-in-time-restore.md).

### Plan a restore drill

```sh
gregale postgres drill plan orders --expect-table public.orders --json
```

The plan reports current short-lived branch capacity and any restore
bounds the provider can confirm. When those bounds are available, omit
`--point-in-time` for a suggested point or supply an RFC3339 timestamp
to check. `--expect-table` selects the table the drill will try to read.

A `ready` plan includes `command_args` with the database ID, restore
point and a run ID to reuse if the start request needs a retry. A
`blocked` or `unknown` plan includes a stable `code` and `next_action`.
When the provider reports a policy without actual history bounds, the
plan stays `unknown` with code `restore_history_bounds_unverified`. If
admission and branch capacity are known, `verification_command_args`
offers a drill for the proposed point and pins a reusable run ID. Review
the point and branch usage before starting it. A passing drill verifies
that point for the current source data identity. A full branch allowance
or drill queue blocks both kinds of plan.
In scripts, read `status` and `next_action` to decide whether to proceed.
The command exits 0 when it retrieves a plan.

Planning uses `postgres:read` and leaves the database idle. Starting the
drill requires `postgres:manage` and checks admission again. On backends
that report retention, start verifies the point against the reported
window. An owner can queue up to its short-lived branch allowance in
outstanding drills. If the queue is full, wait for cleanup before starting
a new run. Retrying the same request with the same run ID still returns the
existing run. A drill copy uses one short-lived branch slot, standard
branch usage billing and a two-hour expiry.

### Run a restore drill

```sh
gregale postgres drill run orders --point-in-time "$RECOVERY_POINT" \
  --expect-table public.orders --wait --json
gregale postgres drill status orders "$RUN_ID" --json
gregale postgres drill list orders --json
```

A drill restores a temporary copy and runs a read-only SQL check on it.
By default it verifies that the copy accepts SQL. With `--expect-table`,
it also checks that the named table can be read, including when the table
is empty. Use an unquoted `schema.table` name. The source and its app
bindings stay in place. The copy uses a short-lived branch allowance and
ordinary branch usage billing, with a two-hour expiry as a cleanup backstop.
Drills require a backend that supports point-in-time restore and managed
read-only queries.

With `--wait`, the CLI exits successfully when the check passed and cleanup
finished. Use `restore-drill-status` to read the current step after a timeout
or a disconnect. Supply a UUID with `--run-id` and reuse it with the same
point, table and row checks when retrying an uncertain start.

Use `--checks` to verify which writes made it into the restored copy.
For a recovery point between two commits, require the earlier order to
exist and the later order to be absent. Save the JSON array below as
`postgres-recovery-checks.json`.

```json
[
  {"name":"earlier-order","kind":"row_exists","table":"public.orders","key_column":"id","key_value":"1001"},
  {"name":"later-order","kind":"row_absent","table":"public.orders","key_column":"id","key_value":"1002"}
]
```

```sh
gregale postgres drill run orders --point-in-time "$RECOVERY_POINT" \
  --checks ./postgres-recovery-checks.json --wait --json
```

The file accepts up to four checks and 8 KiB. Use distinct lowercase
names, unquoted `schema.table` and column names, and string key values
even for numeric or UUID columns. Each check compares one column for
equality in a local table. The drill fails if a check disagrees with the
restored data or cannot run, such as when the drill login cannot read the
full table. `check_results` records only the check name, status and stable
code. The receipt is available from status, history and the freshness
check after the copy is removed. With `--wait`, a failed check gives CI
a nonzero exit code after cleanup.

JSON reports the run ID, restore point, status, step, and result code.
A successful check records `checked_at` and `time_to_check_ms`.
`step: cleanup` means the result is recorded and copy removal is pending.
`step: complete` means the run has finished. `cleaned_at` records when
cleanup was confirmed. Database detail and `doctor` show the latest attempt
in `latest_restore_drill_attempt` and the last successful check in
`latest_restore_drill`, both for the current source data identity.
Doctor also returns the recovery verdict and its read-only follow-up in
`recovery`. A database with missing evidence can follow the plan command
from either doctor or its dashboard recovery brief.

`restore-drill-list` returns retained attempts for the database, newest
recorded first. This includes failed and in-progress checks and runs from
previous source data identities. Each item has `matches_current_source`
so you can tell whether it applies to the current data. Pass the response's
`next_cursor` as `--cursor` to read another page. Reading history leaves the
database idle.

To run drills on a schedule with row checks and gate releases on fresh
drill evidence, see
[Schedule PostgreSQL restore drills with row checks and release policies](postgres-restore-drill-schedules.md).
To restore a copy and prove your app reads the right data from it, see
[Rehearse app recovery from a PostgreSQL restore](postgres-recovery-rehearsals.md).

### Review recovery across databases

```sh
gregale --org commerce postgres recovery status
gregale --org commerce postgres recovery status --max-age 24h --json
```

The report shows the managed PostgreSQL inventory visible to a credential
with `postgres:read`. Omit `--org` for your personal inventory. It puts
databases that need attention first and defaults to a seven-day freshness
limit. It evaluates recorded drill evidence for the current source data
identity and includes the latest attempt, last passing check, and any
configured schedule's next due time and retry blocker.

JSON includes a stable `code`, a `next_action`, and drill run IDs for
follow-up. Pending drills appear with their current step. Preview databases
and databases scheduled for deletion are marked `not_applicable`. The
command exits 0 when it retrieves a report. Use the per-database
`restore-drill-check` command for a CI gate.

Agents can use [`gregale_list_postgres_recovery`](mcp.md#query-postgresql) to
review databases bound to consented workloads in one project environment.

### Read recovery status for one database

```sh
gregale postgres recovery status orders --max-age 24h --json
gregale --org commerce postgres recovery status orders
```

The brief combines the latest drill attempt, last passing check, schedule,
and recent alerts with their delivery and resolution state. It uses the
same recovery verdict as the fleet report and reads recorded metadata.
In JSON, `database` contains the verdict and evidence. When attention is
needed, `action` contains a stable code, the database ID, a run ID when the
action concerns a particular drill, and `command_args` for a read-only
follow-up. A successful read exits 0, including when action is needed.

When the alert policy requires scheduled row checks, the per-database and
fleet verdicts use `scheduled_evidence` from the current schedule revision
and data identity. Its age limit is the smaller of `--max-age` and the alert
policy's age limit. The general drill receipt remains available in `evidence`.
The CLI shows the qualifying run and any failed check names. While a revision
awaits its first result, `scheduled_grace_until` shows when the missing-evidence
alert grace period ends. Missing proof still needs attention during that
period. When now is a suitable time to try again, `scheduled_evidence.run_now_command_args`
contains a revision-pinned command for an operator with `postgres:manage`.

With native PostgreSQL operations enabled, databases with a portable backup
schedule or retained verification history include `portable_backup`. The
recovery inbox and CLI show the delivery and verification state. Use the
database brief to see the current archive ID, delivery time, latest run,
last passing receipt, and a read-only follow-up command.

A delivery that arrived after the last passing verification appears as
`delivered_unverified`. The older receipt remains visible with its archive
ID and SQL check time. Active cleanup appears as `cleanup_pending` and
links to the specific run through its status command. With
[verification after delivery](native-postgres-operations.md#automatically-verify-delivered-backups)
enabled, `verification_pending` shows the latest delivery is queued before it
has a run ID. `verification_blocker` explains why it is waiting. The recovery summary
counts and `--max-age` apply to restore drill evidence.

Add `--app` to include rehearsal evidence for one bound app and environment.

```sh
gregale postgres recovery status orders --app checkout --env staging --rehearsal-max-age 24h --json
```

The `database` verdict covers the restore drill, and `app_rehearsal` covers
the HTTP check, cleanup and current app source. A database can pass while
the app rehearsal is stale, failed or missing. Use `rehearsal_action.command_args`
to inspect the latest receipt or recheck the verdict. When the rehearsal
is stale and a completed passing receipt is available in this environment,
`rehearsal_plan_action.command_args` prepares a fresh plan using its probe.
The rehearsal age defaults to 24 hours. `--max-age` controls the restore drill age separately.
Omitting `--env` uses the linked environment or the default scope. Use
`postgres rehearsal check` for a CI exit code based on the rehearsal verdict.

Agents can read the same brief for a bound database in a consented app and
environment with
[`gregale_get_postgres_recovery_status`](mcp.md#query-postgresql). Supply
`rehearsal_max_age` to include the app rehearsal.

### Get recovery alert email

```sh
gregale postgres recovery alerts set orders --max-age 7d --blocked-for 30m
gregale postgres recovery alerts status orders --json
gregale postgres recovery alerts disable orders
```

Recovery alerts are opt-in per database. Gregale emails the current
verified owner when the latest drill fails, passing evidence exceeds the
maximum age, or a scheduled slot stays blocked beyond the grace period.
The defaults are seven days for evidence and 30 minutes for blockers.
A database without a passing check gets the maximum-age window from the
time monitoring was enabled.

The per-database status and `postgres recovery status --json` show recent
alerts with their reason, run ID when available, next action, and email
delivery status. A passing drill resolves failure and stale-evidence
alerts. A schedule that clears a blocker resolves the blocker alert.
Disabling monitoring records that reason on open alerts. Alert history
shows up to ten entries per database and keeps resolved entries for
30 days. Setting or disabling alerts requires `postgres:manage`.
Reading alert history requires `postgres:read`.

#### Alert on scheduled row checks

Set up a drill schedule with row checks, then require evidence from that
schedule in recovery alerts.

```sh
gregale postgres recovery alerts set orders --max-age 48h --blocked-for 30m --require-scheduled-checks
gregale postgres recovery alerts status orders --json
```

The policy uses the same evidence as `postgres drill check --require-scheduled-checks`.
A failing scheduled drill opens an alert. A passing scheduled drill on
the current revision clears failure and stale-evidence alerts. You can
start a new scheduled drill immediately with `postgres drill schedule run`.
Passing manual drills leave these alerts open.

Gregale gives each new schedule revision a full `--max-age` window to
produce its first result before alerting on missing evidence. A failed
check can alert during that window. Status and email include the revision
and failed check names when available. Use `scheduled_action.command_args`
in JSON output for the exact follow-up command. Use
`--require-scheduled-checks=false` to return to general drill evidence.

#### Alert on portable backup verification

For databases with native PostgreSQL operations enabled, opt into backup
alerts on the same policy.

```sh
gregale postgres recovery alerts set orders --backup-grace 30m
gregale postgres recovery alerts status orders --json
```

A terminal verification failure opens an alert on the next evaluation.
An unverified delivery or stalled cleanup opens an alert after the grace
period, measured from delivery or the start of cleanup. Choose a period
from `1m` to `24h`. The alert identifies the affected archive and run when
available. `action.command_args` provides a read-only status command, scoped
to the database and organization. The recovery brief keeps the last passing
receipt visible while the latest delivery needs attention.

When a current delivery passes verification, its passing receipt resolves
open verification failure and overdue alerts. Cleanup alerts follow the
run until its cleanup finishes. Repeated evaluations reuse the open alert
and its email delivery record. Use `--backup-grace off` on the existing
policy to stop backup alerts. Omitting the option preserves the saved
backup alert setting when changing drill thresholds.

### Restore and switch an app

`--switch` restores the database and moves one app to the copy in one step,
without changing its code. Use it when bad data, not bad code, is the
problem.

Preview the exact switch first:

```sh
gregale postgres restore orders --name orders-0900 --point-in-time 2026-10-30T09:00:00Z --switch my-api --env production --dry-run --json
```

The preview reads the serving release, binding keys that would move, database
capacity, restore evidence, and any blocker. It counts the other apps that stay
on the source and includes names for apps the caller can read. It leaves the database and traffic unchanged. A `ready`
verdict means admission checks passed and the provider reports bounds that
contain the selected point. An `unknown` verdict can include a plan hash
when a reported retention policy allows a reviewed attempt. The restore
itself must still verify that the point is recoverable.

To preview a switch at the exact point recorded in a rehearsal, supply the
run ID and choose a name for the restored database.

```sh
gregale postgres rehearsal switch plan "$RUN_ID" --app checkout \
  --env staging --name orders-recovered --json > switch.json
```

Gregale reads the source database and restore point from the receipt and
checks the selected environment lifetime. The existing switch preview
rechecks the release artifact, configuration, source, runtime binding, HTTP
verdict and cleanup. Its `rehearsal` field reports whether the evidence
matches and what to do when it cannot support the review. A successful
preview read exits zero. A preview with a review hash includes versioned
`saved_plan` metadata. Review the target, restore point, affected bindings,
downtime, and post-restore writes in that file before approval.

```sh
gregale postgres restore --plan switch.json --yes --json
```

Apply uses the saved app, serving release, environment, source database,
restore point, target name, and rehearsal. Select the same API endpoint and
organization you used to preview. A different selection returns
`restore_switch_plan_context_mismatch`. The preview needs `apps:read` and
`postgres:read`. Starting the switch requires the existing deploy and
Postgres management permissions. Add `--no-wait` to return the switch receipt
as soon as Gregale accepts the request.

Review hashes expire after 10 minutes. Handle
`restore_switch_plan_expired` and `restore_switch_plan_changed` by generating
and reviewing a fresh preview. Gregale also checks the reviewed release and
bindings before fencing traffic. The scalar form with `--plan-hash` and
`--rehearsal-run` remains available for an existing workflow.

```sh
gregale postgres restore orders --name orders-0900 --point-in-time 2026-10-30T09:00:00Z --switch my-api
```

The app stops serving for about a minute plus a cold start, and the original
database keeps every write. The steps, time limits and how to cancel are in
[Undo bad data: restore and switch an app](postgres-restore-and-switch.md).
The API is `POST /v1/apps/{slug}/database-switches`.

### Verify the application after a restore switch

Use the switch ID from the apply receipt. Gregale looks up the saved rehearsal,
confirms the serving deployment and its restored binding, and runs the
rehearsal's deployment-specific GET with the original expected response digest.

```sh
gregale postgres switch verify "$SWITCH_ID" --app checkout --json
```

The probe requires deploy access and `postgres:read`. It can wake the app and
execute the handler. The receipt includes the HTTP status and digest verdict.
Gregale rechecks the environment, release configuration, and restored binding
after the request so a target change returns a stale verdict.

Use `switch_phase` for cutover progress and `verification.status` for the
application check. The command exits `0` for a match, `2` for a failed probe,
`5` for a stale target, and `3` when the switch is pending or verification is
unavailable. Read `verification.code` and `verification.next_action` to
decide how to follow up. A switch recorded with a rehearsal reference can be
verified while the rehearsal is retained.

To go from cutover to verification in one command, add `--wait`.

```sh
gregale postgres switch verify "$SWITCH_ID" --app checkout --wait --timeout 20m --json
```

The wait reads the switch status until it completes. It defaults to one hour
and polls every two seconds. Use `--poll-interval` to adjust the delay.
Verification runs once after a completed switch. A failed or cancelled switch
or an elapsed wait exits 3 without sending a probe. Ctrl-C ends the local wait
with exit 130. An interrupted wait includes `switch_id`, `switch_phase` if
observed, a `verification.code`, and a `resume_command` for reading status.

If the verification reply cannot be confirmed, read the saved receipts before
retrying. The interruption receipt reports
`restore_switch_verification_outcome_unknown` and the `previous_attempt_id`
when the wait observed one. This lets another session distinguish that earlier
receipt from a newly recorded attempt.

### Read the verification receipts for a restore switch

Use the app and switch ID from the restore receipt to pick up verification
from another terminal or a CI job.

```sh
gregale postgres switch status "$SWITCH_ID" --app checkout --json
```

`switch.phase` shows current cutover progress. `latest_attempt` shows the
most recent recorded verification, and `last_pass` preserves the most recent
passing receipt across later failures. Each receipt includes an `attempt_id`,
`attempted_at`, and the verdict and follow-up from that attempt.

Status requires app read access and `postgres:read`. It reads stored evidence
from the control plane and exits zero when the read succeeds. Use
`latest_attempt.verification.status` to evaluate the stored verdict.

Agents can read the same receipts and a structured next action with
[`gregale_get_postgres_restore_switch_status`](mcp.md#query-postgresql).

### Check restore-switch verification in CI

```sh
gregale postgres switch check "$SWITCH_ID" --app checkout --max-age 30m --json
```

Use a credential with app read access and `postgres:read`. Gregale evaluates
the completed switch and its latest verification against the control-plane
clock. The check passes when the latest probe passed within the requested age
for the recorded deployment and restored database. A later failure blocks the
gate and the previous pass remains available in `last_pass`.

The command exits 0 for a pass and 1 for a blocked verdict. JSON includes
`check.passed`, `check.code`, `check.next_action`, and
`check.evidence_age_seconds` when a probe completion time is available. Both
verification receipts remain visible when present. The check reads stored
evidence without waking the app. MCP clients can pass `max_age` to
`gregale_get_postgres_restore_switch_status` for the same verdict.

Add `--require-current` when CI needs to confirm that the verified release still
serves in the rehearsed environment and its application binding still points to
the restored database.

```sh
gregale postgres switch check "$SWITCH_ID" --app checkout --max-age 30m --require-current --json
```

The current-target gate uses control-plane metadata and the retained rehearsal.
A changed release, environment, or binding blocks the gate and preserves the
passing receipt. Missing rehearsal or target evidence also blocks it. Read
`check.current_target` for `matched`, `changed`, `unavailable`, or
`not_checked` when the freshness gate already blocks. MCP clients can set
`require_current: true` with `max_age`.

### Recovery objectives

What a recovery gives back, and how long it takes:

| Situation | Recovery | Data | Time to serve again |
| --- | --- | --- | --- |
| Bad data or a mistaken write | `restore --switch` | everything up to the second you pick | 15 minutes or less, with the app unavailable 5 minutes or less |
| A bad migration | `gregale rollback --restore-databases` | everything up to the start of the release | the same |
| A database deleted by mistake | `gregale postgres recover`, within 7 days | everything | minutes |
| A provider zone outage | none from Gregale | committed writes are kept by the provider | until the provider recovers; no high-availability promise |
| The provider loses the database's project or region | none | no promise: Gregale keeps no copy outside the provider | no promise |

The data column is the recovery point (RPO): you can pick any second inside
your restore window, 7 days, or 24 hours while your restore history is
limited. Writes after that second are not lost; the source database keeps
them. The times are the recovery time (RTO) targets for 95% of switches,
measured on production. Pick a point inside the reported restore bounds. The switch's own steps
are bounded: the restore 1 hour, settling 2 minutes,
draining 3 minutes; a step that runs over fails the switch and the app keeps
serving.

## Branches

A branch copies a database from its latest point, or any time in its restore
window, and shares the source's storage until it is written to. Use one to
try a migration or a destructive job on real data.

```sh
gregale postgres branch orders pr-42 --ttl 2h
gregale postgres branch delete orders pr-42 --yes
```

Branches with a TTL of 7 days or less don't count toward your database limit;
each plan allows a few at once (Hobby 2, Pro 5, Scale 20). See
[Branch a database](postgres-branches.md).

## Change the compute class

Resizing is in beta.

```sh
REQUEST_ID=$(uuidgen | tr A-Z a-z)
gregale postgres resize orders --class burstable --request-id "$REQUEST_ID"
gregale postgres resize status orders "$REQUEST_ID"
```

- Keep the request ID, a lowercase UUID: repeating it returns the same
  resize's progress.
- A confirmed rejection reports `failed` and `last_error_code`, keeps the
  original configuration and permits deletion or a corrected request with a
  new ID. An uncertain outcome stays `pending` until it can be confirmed.
- Clients may be disconnected during the change. They reconnect with the same
  credentials.
- Region, version, storage and the restore window stay as they are.

## Usage and limits

```sh
gregale postgres usage
```

`usage` shows this month's compute, storage, restore history and egress
against your plan, and each database's share of the compute. In short:

- **Compute:** at the month's allowance, databases suspend until the 1st,
  unless compute overage (`gregale postgres overage on`) is on.
- **Storage:** at the pooled limit, writes that grow a database fail; reads
  and deletes keep working.
- **Restore history:** with overage off, a month with heavy writes keeps only
  the last 24 hours.
- **Egress:** each database has 500 GB a month. Past it, that database
  refuses connections until the 1st unless egress overage is on.

A database the platform stops shows the reason in `hold`. Prices, thresholds
and every hold are in
[Usage, limits and overage](postgres-usage-limits.md).

### Why is my database awake

```sh
gregale postgres activity orders-db --since 7d
```

`activity` lists what started the database (an app wake, a cron, a request,
a client outside Gregale), how long each cause kept it up, and the command
that fixes the largest. Reading it never wakes the database. See
[Why is my database awake?](postgres-why-awake.md).

## Delete, recover and purge

```sh
gregale postgres delete orders
gregale postgres recover orders
gregale postgres delete orders --purge
```

`delete` stops the database and keeps it for 7 days, during which `recover`
brings it back with its data. `--purge` removes it and its restore history at
once and cannot be undone. Until it is purged, a deleted database keeps its
name and counts toward your database limit. A database with attached apps
cannot be deleted. See
[Delete, recover and purge](postgres-delete-recover.md).

## Dashboard

The signed-in dashboard's `/dashboard/postgres` page shows your databases,
their bindings and any scheduled delete. It is read-only: create, restore,
delete and bind with the CLI or the API.

The **Recovery inbox** puts personal databases that need attention first.
It shows the last passing check, next scheduled drill, and recent alert
delivery status. Select a database to open its recovery brief, copy the
suggested read-only command, or review alert history. A passing drill clears
the recovery verdict when no other condition needs attention. Resolved
alerts stay visible for their retention period.

For shared databases, open **Organizations**, select your organization, and
choose **PostgreSQL recovery inbox**. Owners, admins, developers, and viewers can
review the same evidence as the organization recovery report. The inbox groups
app bindings by app and scope, shows the latest drill ID, and provides
organization-scoped follow-up commands. Select a database to see the drill
details and alert history.

## API and SDKs

Every command uses the public API under `/v1/postgres/*`, and the SDKs cover
the same operations. Company databases, in beta, use
`/v1/orgs/{organization}/postgres/databases`.
- API keys need `postgres:read` to read databases and usage.
- They need `postgres:manage` to create, restore, resize, delete, undelete or
  bind.
- Responses never contain passwords, connection URLs or provider IDs.
  Credentials reach your app only as app secrets.
- CLI commands accept `--json`. Doctor combines recorded metadata from
  several API responses into a diagnosis.

## Deleting your account

An account with databases cannot be deleted. Purge each database first:

```sh
gregale postgres list
gregale postgres delete orders --purge
```

A database whose delete is only scheduled still blocks account deletion until
its 7 days end.
