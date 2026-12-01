# ADR-20261201151132: Schema changes run on demand as release-kind tasks

- **Status:** proposed
- **Date:** 2026-12-01
- **Amends:** ADR-230 (deployment-attached app tasks: a new task kind),
  ADR-1448 (releases that change the database: schema runs count as releases)
- **Related:** ADR-1037 (interactive app task attach), ADR-20261117070620
  (`app exec` debug tools in the runtime base), ADR-20261120020751 (app task
  VMs are billed)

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

1. **`gregale postgres migrate`.** The CLI command
   `gregale postgres migrate <database> (<sql> | --file PATH | --file -)
   [--app SLUG] [--env KEY] [--no-transaction] [--timeout D] [--json]`
   runs a script against the database with a migration binding's credential.
   The binding is chosen as `postgres query` chooses one: `--app` and `--env`
   narrow it, and the database must have exactly one ready `migration`
   binding left after narrowing.

2. **A new app task kind, `schema`.** apid admits the run as an interactive
   app task (ADR-1037) of kind `schema` on the app's serving deployment in the
   binding's scope, with the reserved built-in command `__gregale_sql_v1__`
   and the binding's environment key as its only argument. The admission uses
   the same auth chain as `app exec` and also requires the `postgres:manage`
   scope, because the task receives a credential that can change the schema.
   A deploy token cannot start one.

3. **Only the one credential is delivered.** schedd resolves a `schema`
   task's secrets with `requested = {KEY}` and `release = true`, so the VM
   receives the migration credential for that binding and no other app
   secret. A `schema` task never runs customer code: apid refuses any other
   command for this kind, and guest-init runs only the built-in.

4. **The SQL never leaves the VM's session, and the credential never leaves
   the VM.** The CLI streams the script over the task's stdin. The built-in is
   a static runner (`gregale-sql`) shipped in every runtime base at
   `/usr/lib/gregale/sql/`, handled like the debug tools of
   ADR-20261117070620 (a detached mount guest-init keeps across the pivot;
   nothing on `PATH`; about 5 MB per base generation per node, nothing per
   app). It reads the DSN from the environment, runs the script and streams
   command tags, notices and errors to stdout and stderr. It never prints the
   DSN. By default the script runs in one transaction and any error rolls it
   back; `--no-transaction` runs statements one at a time for statements that
   cannot run in a transaction (`CREATE INDEX CONCURRENTLY`). Gregale stores
   the script's SHA-256 and byte count on the task, never its text.

5. **A schema run is a release for safety purposes.**
   - It serializes with release tasks: the release-task claim rule of ADR-1448
     amendment 1 covers `schema` tasks, so one schema change at a time runs
     per app and scope, never alongside a release command.
   - ADR-1448's rollback guard counts a started `schema` task like a started
     release task. A rollback to a deployment that has not served since the
     run is refused with `rollback_crosses_release`, and the problem lists the
     run with its `gregale postgres restore` point (the task's `started_at`).
   - Agent approvals treat a production schema run like a production deploy.

6. **Limits and billing.** The script is at most 1 MiB and the timeout
   defaults to 10 minutes and is at most 30 minutes; both go in
   `pkg/api/limits.go` (`PostgresSchemaRunMaxBytes`,
   `PostgresSchemaRunDefaultTimeoutSeconds`,
   `PostgresSchemaRunMaxTimeoutSeconds`). The task VM is billed like any app
   task VM (ADR-20261120020751).

7. **Audit.** apid records `postgres.schema_run` with the database, app,
   binding, scope, script SHA-256 and byte count, and the outcome. Task logs
   follow the existing app task retention.

8. **Gate.** The capability `postgres-schema-runs` is off by default and
   enabled per account by allowlist. Without it the route answers like an
   absent route and the CLI hides the command.

## Consequences

- A schema can be created or changed without a release, through the same
  credential boundary: the migration credential still reaches only a
  platform-run task, never a laptop, an agent transcript or serving code.
- An app built from an image without a runtime base (a full-rootfs image)
  has no runner. Its schema run fails with `schema_runner_unavailable`, which
  names `release.command` as the alternative.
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

1. State and schedd: the `schema` kind, its claim rule and its secret
   selection, with conformance cases for both stores.
2. Runtime bases ship `gregale-sql`; guest-init runs `__gregale_sql_v1__`.
3. apid route, audit and limits behind `postgres-schema-runs`; the CLI
   command.
4. Allowlist the owner account; apply a multi-table schema against a Neon and
   a native PostgreSQL database; check the task env holds only the one key.

## Evidence required

- Unit and conformance tests: kind validation, claim serialization with
  release tasks, single-secret delivery, the rollback guard counting a
  started schema run.
- Native metal: a schema run creates tables in a transaction and rolls back
  on error; `--no-transaction` runs `CREATE INDEX CONCURRENTLY`;
  `make leakcheck` clean.
