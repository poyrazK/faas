# Diagnose a PostgreSQL connection with doctor

When an app cannot reach its database, or a deploy fails on a migration,
`gregale postgres doctor` checks the database, the app's credential and the
latest release in one command, without waking the database.

```sh
gregale postgres doctor orders --app my-api
```

```text
PostgreSQL doctor for orders, app my-api, scope default
  [ok]      database (database_ready) — The database is marked ready.
  [ok]      runtime_binding (binding_ready) — Gregale reports the binding credential delivered. Application connectivity is unverified.
  [ok]      release_command (release_command_succeeded) — The latest deployment's release command succeeded.
  Database 956b241e-3b54-43f6-85ac-9df805807c52 is ready
  Restore readiness: unknown (restore_history_bounds_unverified)
  Runtime key DATABASE_URL
  Binding DATABASE_URL (read_write, ready)
  Binding MIGRATION_DATABASE_URL (migration, ready)
  Latest attempted release 763eafbd-1d9f-4158-af27-5e5bef167b82 [live] (release command succeeded)
  Currently serving: 763eafbd-1d9f-4158-af27-5e5bef167b82
  Optional connection probes may wake the database.
    gregale app binding verify my-api --release 763eafbd-1d9f-4158-af27-5e5bef167b82 --postgres DATABASE_URL
```

## What it checks

- **Database:** its state, and any hold that stops it (compute, egress, plan).
- **Credential:** whether the binding is ready and delivered, and whether a
  rotation is pending.
- **Release:** whether the latest deployment's release command succeeded,
  and which deployments are serving. A failed release leaves an earlier
  version serving, and doctor shows both.
- **Restore readiness** and the latest restore drill.

## Options

- `--app` and `--scope` default to the linked checkout. Outside one, pass
  `--app`; the scope then defaults to `default`.
- `--env` checks a key other than `DATABASE_URL`, for example
  `ORDERS_DATABASE_URL`.
- For an organization's database, run `gregale --org ORGANIZATION postgres doctor`.

## Probe the real connection

Doctor reads metadata only. To prove the app can connect, run the command
it prints for each serving deployment:

```sh
gregale app binding verify my-api --release RELEASE_ID --postgres DATABASE_URL
```

The probe connects from that deployment and runs `SELECT 1`. It can wake the
database. It does not check your schema.

## Use it in scripts

```sh
gregale postgres doctor orders --app my-api --json
```

- Each entry in `checks` has a stable `name`, `status` and `code`. A
  `next_action` names the follow-up when one is needed.
- `deployment_id` is the latest attempt. `serving_deployment_ids` lists what
  serves now: an empty list means nothing serves in that scope, and `null`
  means the serving set could not be read.
- `connectivity_probes` holds the probe command for each serving deployment.
- The exit status is 0 when every check is `ok` or `na`, and 1 for `fail`,
  `pending` or `unknown`.

## From a failed deploy

When a deploy fails on a database it can identify, its output includes the
doctor command for that database and binding. Run it as printed.

## Related

- [Troubleshoot managed PostgreSQL](postgres-troubleshooting.md)
- [Connect an app](postgres-connect-app.md)
- [Run database migrations on deploy](postgres-migrations.md)
