# ADR-20261204214006: SQL on a database no app is bound to runs as a database task

- **Status:** accepted (owner, 2026-12-05: build it on the VM path, phased)
- **Date:** 2026-12-04
- **Amends:** ADR-20261201151132 (schema runs: a database with no binding runs
  them as a database task), ADR-20261026150000 (binding egress: a database
  task reaches its own database)
- **Related:** ADR-461 (credential privileges), ADR-1037 (interactive app
  task attach), ADR-1448 (releases that change the database),
  ADR-20261117215858 (read-only query API), ADR-20261120020751 (task VMs are
  billed), ADR-361 (tenant egress default deny)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

Every way to send SQL to a managed database goes through an app bound to it:

- `gregale postgres query` and `gregale postgres connect` read a binding from
  a task VM of a bound app and tunnel through that VM.
- `gregale postgres schema-run` (ADR-20261201151132, behind
  `postgres_schema_runs`) runs in a task of an app that holds a `migration`
  binding.
- `POST /v1/postgres/databases/{id}/query` (ADR-20261117215858) needs no app,
  but it only reads, only on Neon, and the MCP tools in front of it still
  require the database to be bound to a named app.

A database that was just created cannot be used until an app exists. On
2026-12-04 we ran Scope's database benchmark (create a database and a notes
table; load 1,000 rows from a SQL file) with Claude Code and Codex, three
runs per task (`scripts/agent-eval`, faas#8435). All 12 runs passed. All 12
deployed a throwaway app and ran `postgres attach` before they could run any
SQL. The median task took 200–248 s, most of it the helper app's build and
deploy. 10 of the 12 then read `DATABASE_URL` out of the helper app
(`gregale app exec … echo "$DATABASE_URL"`) and pasted it into the
transcript; the other two wrote it to a temporary file. The rule meant to keep
credentials out of transcripts is what put them there: the only route from
an agent to its database was to pull out the app's credential.

The 2026-12-01 Compose deploy that led to schema runs, where 24 tables had to
exist before any service started, hit the same wall.

## Decision

1. **A database task.** A new kind of task that belongs to a database, not an
   app: `POST /v1/postgres/databases/{id}/tasks`, using the attach stream of
   ADR-1037. apid records the request in a new `postgres_database_tasks`
   table (database, mode, script SHA-256 and byte count). schedd owns the
   task's state and runs its VM, as it does for app tasks. Every state column
   has a CHECK.

2. **Only on a database with no binding.** apid admits a database task only
   when the database has no binding, ready or pending, in any scope.
   Otherwise it refuses with 409 `postgres_database_bound`, names the bound
   apps, and points to the app path (`postgres query --app`,
   `postgres schema-run`). Once an app depends on the schema, ADR-1448's
   rollback guard has to see every schema change against that app, and a task
   outside the app would get around it. A binding created while a database
   task runs does not wait for it, because the run started before any app
   depended on the schema.

   The check is atomic: the task insert locks the database row `FOR UPDATE`,
   which conflicts with the `FOR KEY SHARE` lock a binding reservation takes,
   and repeats the binding check under it. A task and a binding of one
   database are therefore admitted one after the other. The database must
   also be ready; a database that is provisioning, failed or being deleted is
   refused with 409 `postgres_database_not_ready`.

3. **Two modes, one built-in.** The CLI streams the script over the task's
   stdin, as a schema run does. guest-init runs a new built-in,
   `__gregale_sql_v2__ ENV_KEY MODE SHA256_HEX BYTES MAX_ROWS TIMEOUT_SECONDS`.
   It checks the size and the digest, connects with the credential in
   `ENV_KEY`, sets `statement_timeout` to the timeout, then:
   - `read`: sends one statement over the extended protocol, which refuses a
     second one, inside `BEGIN READ ONLY`, then rolls back. This is what
     `postgres query` does by default today.
   - `write`: sends the script over the simple protocol, as a schema run does.
     A script of several statements commits or rolls back as one implicit
     transaction. A single statement such as `CREATE INDEX CONCURRENTLY` runs
     on its own.

   For each result it prints one JSON line on stdout: the command tag, the
   columns with their type OIDs, the rows in PostgreSQL text form, and
   `truncated`. A value that is not valid UTF-8 prints as `\x` and hex, and
   the line sets `non_utf8`. Once a read result is cut at a cap, the built-in
   cancels the statement and prints the line without a command tag. Errors go
   to stderr with their SQLSTATE; a statement timeout (57014) is reported as
   `sql_timeout`. It never prints the DSN. `__gregale_sql_v1__` is unchanged. apid and the state layer refuse
   `__gregale_sql_v2__` in every app task: it runs only as a database task.

4. **Platform logins, issued per task.** A new optional provider capability,
   `managedpostgres.ConsoleLoginIssuer`, issues two fixed logins per
   database:
   - `read` mode uses `gregale-console-read`, a `read_only` login verified
     as every read-only binding is (`verifyReadOnlyRole` on Neon). It is not
     ADR-20261117215858's `gregale-agent-query` (amendment 1).
   - `write` mode uses `gregale-console`, a login with `migration` access
     (ADR-461). Its sessions set the non-login schema owner role, so tables it
     creates belong to the schema owner. An app bound later then reads,
     writes and migrates them as if its own migration had created them.

   Each task issues its login again with a new password, sealed the way
   binding credentials are. schedd delivers it into the task VM as the VM's
   only secret, under `DATABASE_URL`. apid's managed PostgreSQL worker
   disables the login when the task reaches any terminal state, and its sweep
   disables any login whose task ended without that happening. A backend
   without the capability refuses with 501
   `postgres_database_task_unsupported`.

5. **A VM that only runs the built-in.**
   - **Image:** the shared read-only runtime base (drive0) with an empty app
     layer. guest-init runs the built-in and nothing else: no customer code,
     no shell, no listening ports.
   - **RAM:** `PostgresDatabaseTaskRAMMB` = 128, with cgroup `memory.max` at
     128 + 8 MB.
   - **Egress:** only the database's recorded endpoints
     (`managed_postgres_database_endpoints`) on their port. The resolver's
     bound-name index gains a database-task entry keyed by the VM's source
     identity. vmmd adds that pair to `egress_db` exactly as it does for a
     binding, and ports 80 and 443 stay closed for this VM.
   - **Everything else** is the same as any tenant VM: jailer, a unique uid,
     and RAM admission under invariant 2.

6. **CLI.** `gregale postgres query` and `gregale postgres schema-run` use a
   database task when the named database has no binding, and work as today
   when it has one. `query --write` selects write mode; `schema-run` always
   uses write mode. On this path the CLI never receives a credential. That is
   stricter than the bound-app `query`, which reads the binding into the CLI
   process to open its tunnel. When `postgres create` makes a database, its
   output names the next command:
   `gregale postgres query <name> --write --file schema.sql`.

7. **Limits, billing, scopes, approval and audit.**
   - **Script and time:** the script is at most `PostgresSchemaRunMaxBytes`
     (1 MiB). The timeout defaults to 30 s in read mode and 10 min in write
     mode, with a 30-minute maximum.
   - **Output:** at most 10,000 rows per result and
     `PostgresDatabaseTaskMaxOutputBytes` (16 MiB) of output. Past that limit
     a last marker line (empty command, `truncated`) prints and nothing
     follows. Server notices on stderr stop after
     `PostgresDatabaseTaskMaxNoticeBytes` (64 KiB).
   - **Concurrency:** one database task per database at a time; a second
     request gets 409.
   - All new limits go in `pkg/api/limits.go`.
   - **Billing:** 128 + 8 MB per running second at the app task VM rate
     (ADR-20261120020751), charged to the database's account and held at the
     spend cap as app task VMs are. Waking a suspended database is billed as
     usage.
   - **Scopes:** read mode needs `data:read`, and write mode needs
     `postgres:manage` and, like the other managed Postgres writes, a
     verified email. In an organization, the caller also needs
     `org.bind_postgres`: anyone who could bind an app could already do the
     same through it.
   - **Agent approval:** for agent keys, a database task is a production
     write in `pkg/agentapproval`, as `POST /v1/apps/{}/tasks` is. That holds
     in both modes: approval is decided by route, and the mode is in the
     body. Read mode therefore asks where a query does not; a separate read
     route can lift that later if agents hit it.
   - **Audit:** apid records `postgres.database_task` at admission, with the
     database, task, mode, script SHA-256 and byte count, never the script
     text or any rows. The outcome is the task's status and exit code.

8. **Flag.** The new platform flag `postgres_database_tasks` is off by
   default and independent of `postgres_schema_runs`: `schema-run` on a
   database with no binding needs only the new flag.

### Amendment 1 (2026-12-13): read mode has its own login

Read mode first reused `gregale-agent-query`. apid uses that login for the
read-only query API, for schema reads (release promotion reads the schema
through it) and for the Data API catalog preview, and issues it again on
each call. Sharing it with tasks breaks both sides:

- turning it off when a task ends would make apid's calls fail until a
  later call turned it on again, and turning it on again would make a leaked
  task password work again;
- a new password per task would race apid issuing the same login. On a
  native database, where the password is derived, apid's next schema read
  would reset it before the task VM had connected.

Read mode therefore uses `gregale-console-read`, a second fixed `read_only`
login of the database with the same privileges and verification. Turning
it off touches nothing apid uses. Each database now has up to three
platform logins: the agent query login and the two console logins.

How the providers implement the capability:

- **Neon:** an existing console login is turned on with the new password
  before the usual credential checks run on it, so a password an earlier
  task held never works again. Turning it off sets `NOLOGIN` and ends its
  sessions, and keeps the role and its grants.
- **Native:** the password is random, not derived. The new verifier
  replaces the last one in the database and in `pgproxyd`. Turning the login
  off removes the verifier first, as revocation does.

### Amendment 2 (2026-12-16): secretd opens the login for the task's node

§4 says schedd delivers the sealed login into the task VM as its only
secret. On a node that opens sealed values through secretd
(ADR-20261110210000), vmmd cannot open it locally. `OpenAppSecrets` also
answers only for an app, from the app's owner node or a node the owner
granted, and a database task has no app.

secretd therefore gains `OpenPostgresDatabaseTaskLogin(task_id,
lease_token)`. It reads the task's sealed login itself, by reference, and
never takes ciphertext from the caller. It answers only when all of these
hold:

- the caller is an active compute node, and it is the task's lease owner;
- the task is `starting`, its lease is unexpired, and the lease token
  matches;
- the task has no cancel request, and its login is issued and not turned
  off;
- the envelope is bound to the task's account and holds only
  `DATABASE_URL`.

The open is recorded first, in `secret_open_audit` under the task's id. A
row now names exactly one of an app, a job or a database task. An open that
cannot be recorded does not happen.

The login can be opened only by the node whose schedd claimed the task and
holds the lease, so the task's VM runs on that node. Once the task is
`running`, its login can no longer be opened.

## Consequences

- A new database takes SQL in one command. An agent no longer needs an app
  to create a schema or load data.
- No credential reaches the laptop or a transcript on this path, so agents
  lose their reason to pull one out. This does not stop an agent from
  echoing a bound app's `DATABASE_URL` with `app exec`; that is a separate
  decision.
- Gregale still does not hand out connection strings, so Scope's "send me the
  connection string" step stays unmet by design.
- Each run boots a small VM, plus a wake if the database is suspended,
  instead of building and deploying an app.
- Each database gains two platform identities, `gregale-console` and
  `gregale-console-read` (amendment 1). Deleting the database or the account
  removes them together with the database.
- The MCP query tools keep their app-scoped consent. Whether MCP may reach a
  database with no binding is a later decision.

## Alternatives rejected

- **Return the connection string** when a database is created, or from a
  `postgres credentials` command. This is the simplest option and what
  Scope's benchmark expects. It puts the credential into transcripts and
  shell history, which the binding model and ADR-20261201151132 exist to
  avoid.
- **Extend `POST …/query` to writes, run in apid.** ADR-20261201151132
  rejected apid holding unsealed credentials and connecting to tenant
  databases. The read-only endpoint is a Neon-only exception, bounded by a
  read-only login.
- **Have the CLI create a hidden helper app.** That is still a build and a
  deploy per database, it counts against the deployed-app limit, and it
  leaves an app behind when interrupted. Agents already do exactly this by
  hand.
- **Allow database tasks on bound databases too.** A schema change made
  outside the app would get around ADR-1448's rollback guard.
- **Tunnel the console credential to the laptop**, as `postgres query` does
  with a binding. A migration-level credential would reach the laptop, which
  ADR-20261201151132 rejected.

## Rollout

1. State, schedd, the vmmd egress entry, the guest-init built-in, the
   providers, apid and the CLI ship together behind `postgres_database_tasks`
   (off).
2. Enable it for the owner account and run both modes against a Neon and a
   native PostgreSQL database. Check that:
   - the VM's environment holds only the one secret;
   - egress reaches only the database;
   - the login is disabled after the run;
   - the audit event holds no script text.
3. Rerun the agent-eval database tasks (Claude Code and Codex × 2 tasks × 3).
   No run deploys an app, every run passes, and the median task time falls
   well below the 2026-12-04 baseline of 200–248 s.

## Evidence required

- **Unit and conformance tests:**
  - admission is refused on a bound database;
  - the VM receives a single secret;
  - the login is disabled on every terminal state and by the sweep;
  - read mode refuses writes and a second statement;
  - the size, digest, row and output caps hold;
  - scope checks and agent-approval classification are correct.
- **Native metal:**
  - a VM with only the base image boots and runs both modes;
  - egress to anything but the database is dropped;
  - `make leakcheck` is clean.
- **Agent eval,** as in Rollout step 3.
