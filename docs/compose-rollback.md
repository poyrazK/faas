# Roll back a multi-service project

You can roll back one service, or every service the project's latest deploy
changed. A project rollback goes one service at a time, callers first, and a
rerun picks up where a failed one stopped.

## A single service

```sh
gregale rollback shop-api
```

The service goes back to its previous live deployment. The other services are
not touched.

## Every service the last release changed

Preview the plan, then run it:

```sh
gregale project rollback shop --dry-run
gregale project rollback shop --yes
```

The plan shows each service's revisions, such as `v4 -> v3`, and the
services it leaves as they are:

| Left alone | Why |
|---|---|
| A service the latest deploy did not change | It serves another commit, or a release more than 15 minutes older. Add `--all` to roll these back too. |
| A service the latest deploy added | It has no earlier release. |
| A service already rolled back | Nothing left to do. |

## The order

Services roll back in the reverse of deploy order: a service rolls back
before the services it depends on. A caller is never left calling an API
that has already gone back. Each step waits until the service serves its
previous release before the next one starts.

## When a step fails

The command stops at the first service that fails and names the services
already rolled back and those still on their current release. Fix the cause
and run the same command again: services already rolled back are skipped, so
the rerun finishes the rollback instead of undoing it.

## Migrations

A rollback across a release command, such as a migration, needs
`--acknowledge-releases`, as it does for a single app:

```sh
gregale project rollback shop --yes --acknowledge-releases
```

The release command does not run in reverse. Make sure the older release
works with the current schema before you acknowledge.

## Not one atomic switch

A project rollback is a sequence of per-service rollbacks. For a moment, a
service that has already gone back can receive calls from a service still on
its newer release. Keep service APIs compatible across one release. To cut
several services over in one step when deploying, use an atomic project
release; see [project releases](project-releases.md).

## Related

- [Rename, remove or detach a project service](compose-rename-remove.md)
- [Run migrations and order service releases in Compose](compose-migrations.md)
- [Deploy a multi-service app](multi-service-apps.md#roll-back)
