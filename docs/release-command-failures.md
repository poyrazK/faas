# Fix a failed release command

A release command, usually a database migration, runs once per deploy before
the new version takes traffic. Set one up with
[Run database migrations on deploy](postgres-migrations.md). This page covers
what happens when it fails, and how to get deploys moving again.

In every case below, the release it would have replaced keeps serving.

## The command failed: `release_command_failed`

The command exited non-zero or timed out, so the deployment failed. See how it
ended:

```bash
gregale release summary v42 --app my-api
gregale postgres doctor orders --app my-api   # the latest release command's result
```

`gregale release summary` shows the release run as `release`: its status,
start and finish times, and the databases it can migrate. Fix the command or
the migration, then deploy again.

## Gregale could not run it: `release_infrastructure_failed`

The task's environment could not be prepared, or its result channel broke,
so Gregale cannot tell what the command did. Your command is not at fault:
deploy again.

## The outcome is unknown: `release_outcome_uncertain`

A release command can end without an exit code: its worker was lost, it timed
out, or it was cancelled while running. It may have changed part of the
database. The next release of that environment then fails with
`release_outcome_uncertain` before its own command runs.

Check the database, record what you found, and deploy again:

```bash
gregale release resolve v41 --app my-api --note "migration 42 applied; schema matches"
```

A later release command in that environment that succeeds also clears it.

## Release commands run one at a time

Release commands of one app run one at a time per environment, oldest first.
If you deploy again while a release's command is still waiting to start, the
newer release replaces it and the older command never runs. A command that
already started finishes before the next one starts.

## Keep the previous release working

The release being replaced keeps serving while the command runs and through
the rollout, so the old code runs against the new schema for a while. Write
migrations it can live with: add columns and tables first, and remove what the
old code uses only in a later release. See
[Write migrations that survive a rollback](postgres-migrations.md#write-migrations-that-survive-a-rollback).

## Roll back past a release command

A rollback never undoes a migration. Rolling back to a release older than the
last release command is refused with `rollback_crosses_release`; see
[Undo a bad migration](rollback-with-database.md) for your options.

## Related

- [Releases that change the database](releases.md#releases-that-change-the-database)
- [Troubleshooting](troubleshooting.md)
- [Error codes](error-codes.md)
