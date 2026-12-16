# Roll back to an earlier revision

Every deploy creates an immutable revision, numbered per app: `v41`, `v42`,
`v43`. Rolling back puts an earlier revision back on traffic. It reuses that
revision's build, so nothing is rebuilt.

## Roll back to the previous release

```bash
gregale rollback my-api
```

```text
✓ Rolled back: 3add53b1-… serves again after 8.3 s
```

Without `--to`, the rollback returns to the deployment that most recently
stopped serving traffic, not the most recently created one. After an earlier
rollback or a completed canary, that is the release that was just replaced.

The command waits until the previous release actually serves again and
reports how long it took. If it cannot restore it, the command exits non-zero
with the reason, and the current release keeps serving.

## Roll back to a specific revision

Find the revision in the app's history, then name it:

```bash
gregale release list --app my-api
gregale rollback my-api --to v41
```

To pick from the history at a terminal instead, run
`gregale rollback my-api --interactive`; see
[guided rollback](cli-inspect.md#guided-rollback).

A rollback acts on production. An app that serves in only one other
environment rolls back that environment; a release of any other environment
needs `--to`.

## Follow a rollback later

`--no-wait` returns as soon as the rollback is requested and prints its id.
Every rollback, including an automatic one, keeps a receipt you can read
later:

```bash
gregale rollback my-api --no-wait
gregale rollback status my-api --operation <id> --wait
```

## When a rollback is not applied

- **The target fails its readiness or hosting check.** The current release
  keeps serving. The target returns to `superseded` with the error recorded,
  so you can try it again.
- **Another release goes live first.** If a release goes live in that
  environment while the target is getting ready, the rollback is not applied
  (`rollback_release_changed`). A rollback whose receipt already reported a
  failure such as `rollback_timeout` never cuts over later.
- **A canary is rolling out.** A plain rollback is refused because traffic is
  split. Stop the rollout and return its traffic to the release it replaced
  with `gregale release traffic rollback my-api`.
- **A release command ran since the target last served.** The rollback is
  refused with `rollback_crosses_release`, because the old code would run
  against the migrated schema. See
  [Undo a bad migration](rollback-with-database.md).

## Cancel a deploy that is not live yet

A deploy that is still pending, building or snapshotting can be cancelled
with `gregale release cancel <id>`. A live deployment cannot be cancelled
(`deployment_cancel_live_forbidden`): roll back instead.

## Related

- [Revisions](deploys.md#revisions)
- [How the default canary decides](rollouts-automatic-canary.md), including
  automatic rollbacks
- [Roll back a Compose project](compose-rollback.md)
- [Safe releases](releases.md)
