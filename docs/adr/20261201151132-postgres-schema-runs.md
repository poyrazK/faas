# ADR-20261201151132: Schema changes run on demand as schema tasks

- **Status:** accepted
- **Date:** 2026-12-01
- **Amends:** ADR-230 (deployment-attached app tasks: a new task kind),
  ADR-1448 (releases that change the database: schema runs count as releases)
- **Related:** ADR-1037 (interactive app task attach), ADR-20261117070620
  (`app exec` debug tools), ADR-20261120020751 (app task VMs are billed)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

A managed PostgreSQL database has two kinds of credentials an app can hold.
A `read_write` binding reads and writes data but cannot create or alter
tables. A `migration` binding can, and only release tasks receive it
(`SelectAppSecretsForDelivery`, ADR-1448): a release task is the deploy gate
that runs `release.command`, a Procfile `release:` process or a Compose
service the app waits for with `service_completed_successfully`.

That boundary is right for serving code, but it leaves no way to change a
schema except by shipping a release. Deploying a six-service Compose project
on 2026-12-01 needed 24 tables created from the services' `init.sql` files
before any service could start. The only working route was to write a
temporary app whose release command applied the SQL, deploy it, and delete it
afterwards. `gregale postgres connect` and `gregale postgres query` read a
binding from a task VM, which never holds the migration credential; they used
to fail with an opaque `command_failed` and now refuse with an explanation
(PR 8338), but still cannot run DDL.

Customer agents hit the same wall: bootstrapping a schema, adding an index or
fixing a failed migration all mean a code change and a redeploy.

## Decision

1. **`gregale postgres schema-run`.** The CLI command
   `gregale postgres schema-run <database> (<sql> | --file PATH | --file -)
   [--app SLUG] [--env KEY] [--timeout D] [--json]` runs a script against the
   database with a migration binding's credential. (`postgres migrate` is
   taken by database-to-database migrations.) `--app` and `--env` narrow the
   database's bindings, and exactly one ready `migration` binding must be
   left: a schema run never guesses between two migration credentials.

2. **A new app task kind, `schema`, on the existing task route.** The CLI
   sends an ordinary interactive app task request (ADR-1037) without a tty
   or shell whose command is the reserved built-in
   `__gregale_sql_v1__ ENV_KEY SHA256_HEX BYTES`. apid admits it on the app's
   serving deployment as kind `schema` only when all of these hold:
   - the platform flag `postgres_schema_runs` releases the account (off by
     default; otherwise the request is refused as an invalid app task);
   - the caller holds the `postgres:manage` scope, because the task receives
     a credential that can change the schema;
   - the app has a ready `migration` binding with that environment key in
     the deployment's scope;
   - no release command of that scope has an unknown outcome (ADR-1448
     amendment 1); the run would otherwise wait behind it.

   The state layer refuses the built-in under any other kind and any other
   command under kind `schema`. A schema task does not count toward the
   plan's concurrent app task cap.

3. **Only the one credential is delivered.** schedd resolves a `schema`
   task's secrets as for a release task (migration credentials included) and
   then keeps only the entry for the named key, so the VM receives that one
   secret and no other app or project secret.

4. **The script stays in the session; the credential stays in the VM.**
   The CLI streams the script over the task's stdin. guest-init handles the
   built-in itself with the pgx client it already links for binding probes,
   so it works for every image, including full-rootfs images, with no runner
   in the runtime base. It reads at most the admitted size, checks the
   SHA-256, connects with the DSN from the environment and sends the script
   as one simple-protocol query: a multi-statement script runs in one
   implicit transaction and an error rolls it back, while a script that is a
   single statement such as `CREATE INDEX CONCURRENTLY` runs on its own. It
   prints each statement's command tag on stdout and notices and errors on
   stderr, and never prints the DSN. Gregale records the script's SHA-256 and
   byte count (in the task's command and the audit event), never its text.

5. **A schema run is a release for safety purposes.**
   - It serializes with release tasks: the release-task claim rule of
     ADR-1448 amendment 1 covers `schema` tasks, so one schema change at a
     time runs per app and scope, never alongside a release command, and
     none starts after a release command whose outcome is unknown.
   - Its start takes the app's lifecycle lock and the release admission
     clock as a release task's start does, so it serializes with rollback
     cutover.
   - ADR-1448's rollback guard counts a started `schema` task like a started
     release task (`ReleaseRunsCrossedBy` and the project rollback guard), so
     a rollback to a deployment that has not served since the run is refused
     with `rollback_crosses_release`.

6. **Limits and billing.** The script is at most 1 MiB and the timeout
   defaults to 10 minutes and is at most 30 minutes
   (`PostgresSchemaRunMaxBytes`, `PostgresSchemaRunDefaultTimeoutSeconds`,
   `PostgresSchemaRunMaxTimeoutSeconds` in `pkg/api/limits.go`). The task VM
   is billed like any app task VM (ADR-20261120020751).

7. **Audit.** apid records `postgres.schema_run` at admission with the app,
   task, deployment, database, scope, binding environment key, script SHA-256
   and byte count. The outcome is the task's status and exit code.

## Consequences

- A schema can be created or changed without a release, through the same
  credential boundary: the migration credential still reaches only a
  platform-run task, never a laptop, an agent transcript or serving code.
- An interrupted run (lost connection, Ctrl-C) may or may not have
  committed; the CLI says so and the rollback guard counts it either way.
- The rollback guard now sees ad hoc schema changes, which before this were
  invisible to it when they came from a temporary app's release.

## Alternatives rejected

- **Let `postgres connect` / `postgres query` read the migration
  credential.** The DDL credential would reach laptops, shell history and
  agent transcripts, which is the exposure the release-only rule prevents.
- **Grant DDL to `read_write`.** Every serving process could then alter the
  schema.
- **Keep the temporary-app workaround.** Each change costs a build and a
  deploy and leaves an app behind, and the rollback guard does not tie the
  change to the app that depends on the schema.
- **Run the SQL in apid.** apid would hold an unsealed database credential and
  connect to tenant databases. Secrets are unsealed only on the way into a
  VM.
- **Reuse kind `release` without a deployment gate.** Release tasks are tied
  to a candidate deployment's rollout. Overloading the kind would make every
  reader of release tasks (rollout gating, release reporting, promotion)
  distinguish the two anyway.

## Rollout

1. State, schedd, guest-init, apid and the CLI ship together behind
   `postgres_schema_runs` (off).
2. Enable it for the owner account; apply a multi-table schema against a
   Neon and a native PostgreSQL database; check the task env holds only the
   one key and the audit event has no script text.

## Evidence required

- Unit and conformance tests: kind validation, claim serialization with
  release tasks, single-secret delivery, the rollback guard counting a
  started schema run, script size and digest checks in guest-init.
- Native metal: a schema run creates tables in a transaction and rolls back
  on error; a single `CREATE INDEX CONCURRENTLY` succeeds;
  `make leakcheck` clean.

## Amendment 1 (2026-12-12): migration tunnels

**Context.** `gregale data-api move` and `data-api import` (without `--as`)
write a Data API's database with its `migration` binding. They read the
credential with `printenv` in an ordinary task VM and tunnelled to the
database with it. Only release and schema tasks receive migration
credentials (ADR-1448), so on production the read failed with
`command_failed` for every customer; the journey `TestDataAPISwitching`
found it on 2026-12-12. The commands need a PostgreSQL connection, not a
script: `move` streams `pg_dump` output through `COPY` and reads the target
back to verify.

**Decision.**

1. **A second schema built-in, the tunnel.** `__gregale_pg_tunnel_v1__
   ENV_KEY` runs as kind `schema` under every rule of §2–§7: an interactive
   task without a tty or shell, admitted only with `postgres:manage` and a
   ready `migration` binding with that key in the deployment's scope, never
   after a release command with an unknown outcome, given only that one
   secret, serialized with release tasks and other schema tasks, and counted
   by the rollback guard. It times out after
   `PostgresMigrationTunnelDefaultTimeoutSeconds` (1,800 s) unless the caller
   asks for up to `PostgresMigrationTunnelMaxTimeoutSeconds` (3,600 s).
2. **The credential stays in the VM.** guest-init serves the session as
   `apptaskmux` streams (the port-forward framing). For each stream it reads
   the client's startup packet, declines SSL and GSS encryption (the session
   is the transport), connects and authenticates to the database with the
   credential over the DSN's TLS, and then answers the client with
   AuthenticationOk, the server's parameters, its key data and
   ReadyForQuery, and relays bytes. The client's user, database and password
   are ignored; only `application_name` is passed on. A failed upstream
   connection reaches the client as SQLSTATE 08006 with a fixed message,
   never the driver's error, which can name the host or user. Cancel
   requests are not relayed.
3. **No listening socket on the client.** The CLI dials streams in memory
   (`pkg/pgtunnel`), so no other local process can reach the authenticated
   connection, unlike `postgres connect`'s localhost port, which still needs
   the password.
4. **Its own flag and audit action.** `postgres_migration_tunnels` (off)
   releases the built-in, independent of `postgres_schema_runs`; off, apid
   refuses it as an invalid app task and the CLI says so. apid records
   `postgres.migration_tunnel` with the app, task, deployment, database,
   scope, environment key and timeout. The traffic is not recorded.

**Rollout.** State, schedd, apid and the CLI tolerate the built-in before
guest-init has it, because the flag is off. Turn the flag on for the owner
account only after every compute node runs a runtime release whose guest-init
has the built-in (an older guest-init runs the name as a program and fails
with exit 127); run `TestDataAPISwitching`; then widen it.

**Alternatives rejected.** Handing the CLI the DSN from an owner-only API
would take the migration credential out of Gregale's VMs for the first time.
Moving the schema with a schema run and the rows through the Data API with a
server key would depend on the REST path's limits and the server key's row
security, and would not carry policies or very large tables. A database task
(ADR-20261204214006) runs only on a database with no binding, and a Data
API's database always has two.
