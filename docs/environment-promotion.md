# Environment promotion

Promote what you tested: put the exact build that serves one [project
environment](project-environments.md), such as staging, live in another, and
go back if it was wrong.

Promoting services and rolling a promotion back are in beta on the Hobby, Pro
and Scale plans. Everything from [Preview: promote configuration, health and
migrations](#preview-promote-configuration-health-and-migrations) on is in
preview and not yet available to every account.

## Promote services

Preview, confirm and promote every service of a project:

```sh
gregale environment promote my-project --from staging --to production --wait
```

Gregale puts the exact build that serves staging live in production, without
building again. Production keeps its own variables, secrets, bindings and
domains. A service whose production release already has the same build is left
as it is. To choose the environments from a list, run
`gregale environment promote my-project --interactive`.

Services switch one after another unless production has a
[release set](#promote-a-tested-http-configuration-snapshot), which switches
them together. Afterwards Gregale checks its records: each service's live
release must be the build you promoted. It sends no request to your
application. Test the environment yourself, or use
[health checks](environment-promotion-health.md) where they are available.

A preview is blocked when:

- a service has a canary or a traffic split running in the target. Finish or
  abort it first, because a rollback could not bring that split back.
- an earlier promotion into the target did not finish. The message names the
  promotion and the command that rolls it back; then promote again.
- another promotion into the target is still running.

In a script, `--json` prints the blocked preview and exits 1.

### Release commands

A promotion does not run a service's release command (for example a database
migration) in the target environment. If a service that would change has one,
the promotion is refused and names the service. Run the command in the target
environment first, then repeat with `--skip-release-command`. API clients read
`skipped_release_commands` in the preview and send `skip_release_command`.

### Interrupted promotions and rollback

A promotion continues when your terminal or network disconnects. `gregale
environment history my-project production` shows how it ended. If one stopped
part way, finish it, or go back to the releases before it:

```sh
gregale environment resume my-project PROMOTION_ID --to production
gregale environment rollback my-project PROMOTION_ID --to production --yes
```

Both also work for a promotion that has shown `running` for more than two
minutes without a health check. `resume` leaves the services that already
switched as they are, and needs no second approval. It is refused when a
release or the configuration in either environment changed since the promotion
started; roll back and promote again then. A rolled back promotion cannot be
resumed.

A rollback restores the release each service ran before. It does not undo
changes to data, such as a migration you ran in the target.

### Protected environments

Promoting into a protected environment needs an approval from a person signed
in with MFA. After `gregale login`, running the command is that approval. An
API key cannot give it, so a CI job asks a person and waits:

```sh
gregale --wait-for-approval --agent-reason "Release 2.4" environment promote my-project \
  --from staging --to production --yes --wait --approval-timeout 4h
```

The command prints a review link. The page shows the releases that would
change and your reason. In a company project, a member who may approve the
environment opens it; in a personal account, you do. Once it is approved, the
job promotes exactly what the page showed. The link works for one hour unless
`--approval-timeout` sets another time, from one minute to 24 hours. If nobody
approves in time, or a release changes meanwhile, nothing is promoted and the
command exits 1. A promotion with `--sync-config` cannot be reviewed this way.

Removing the protection needs one too: `gregale environment
unprotect` refuses API keys, deploy tokens and agent keys.

## Preview: promote configuration, health and migrations

The rest of this page, and the guides it links, describe preview features:
`--sync-config`, `--verify`, `--migrate`, `--workers` and
`--release-secrets-file` need an active release set in both environments.

### Promote a tested HTTP configuration snapshot

Use the existing environment promotion command to transfer a tested artifact and
its pinned non-secret variables together:

```sh
gregale environment promote my-project --from staging --to production --sync-config --yes --wait
```

Both environments must have an active release set: one published version that
names a release for every service. Without one in the target, `--sync-config`
is refused, so promote without it. The preview
lists changed variable keys and binds the exact configuration versions. Production
keeps its own secrets, secret version pins, authentication credentials, service
bindings and infrastructure assignments. An explicitly empty source variable set
clears the candidate's variables. Promotion reuses the source artifact without a
new build, and protected targets still require source qualification and approval.

A change after preview requires a fresh preview. Once published, verification
checks the graph, artifact and captured configuration identities. Its automatic
rollback restores the previous graph and pinned variables with the previous
configuration document. Later production edits block rollback from overwriting
them. Interrupted requests resume from the stored capture using the same
idempotency key. Secret envelope rotation preserves the approved identity.

Workers, jobs, migrations, sidecars, reload hooks and owned work/queue policies
are not transferred with the snapshot. Generated service URL variables
require the opt-in
[verified service graph mode](environment-promotion-health.md#promote-a-complete-http-service-graph). Environment-owned
bindings remain at the destination.

### Guides

- [Check PostgreSQL before an environment promotion](environment-promotion-postgres-checks.md):
  restore drills, staged writer evidence and destination schema baselines.
- [Require verified backups for environment promotions](environment-promotion-backups.md):
  the backup policy, destination checks, admission evidence and refresh batches.
- [Plan PostgreSQL backup schedules for protected environments](environment-promotion-backup-schedules.md):
  preview a backup time, apply it and follow the first backup.
- [Verify health during an environment promotion](environment-promotion-health.md):
  route-health checks, complete service graphs, queue workers, abort and recover.
- [Promote a release with a database migration](environment-promotion-migrations.md):
  run a backward-compatible migration and recover an interrupted one.

### Promotion admission

Verified environment promotions start immediately when capacity is available.
An account can run up to eight active promotions, within a platform-wide limit.
Excess requests wait durably with `status=running` and `health.phase=queued`;
the CLI displays the reason and wait deadline. Waiting lasts at most 15 minutes,
with up to 32 queued requests per account. These limits do not increase your application's resource quotas.

The status endpoint includes `health.admission.queued_at`, `wait_deadline`,
`reason`, and, once dispatched, `started_at`. Before dispatch, the health
checkpoint's timestamps describe waiting. Dispatch starts a fresh health window
only after checking that the approved inputs, including the backup policy,
are still current and the approved releases are still retained. The destination's
current backups must also pass the approved policy. While evidence is stale or
unavailable, the request stays queued with `health.admission.reason=backup_not_ready`.
A fresh verified backup under the same policy lets it start within the original wait
window. Changed inputs finish as conflicted and require a fresh preview and approval.
Expired waiting requests fail without starting workloads.

A full queue returns HTTP 429 with code `project_promotion_queue_full` and
`Retry-After: 5`. No promotion was accepted and the approval remains available.
Retry with the same idempotency key and approval while the preview is still valid.
Previously accepted keys continue to return their original operation.

Use the existing abort command with the current generation to cancel waiting,
including a queued migration. A local CLI wait timeout leaves the durable operation
running; use the printed status command to resume observing it. Rollback and
recovery continue while new starts wait.

### Promote artifacts with production secret changes

For a complete HTTP project, stage a destination-only secret rotation while
promoting the tested artifacts:

```sh
gregale environment promote shop \
  --from staging --to production --sync-config --verify --yes \
  --release-secrets-file production.json --wait
```

`production.json` maps workload names to complete proposed secret maps, for
example `{"api":{"TOKEN":"new-production-credential"}}`. Omitted workloads
inherit production secrets; an empty workload map removes its serving secrets.
Only existing application-owned persistent production secret keys are supported.
Migrations, workers, managed credentials, sidecars, explicit grants and reload
hooks are outside this mode.

Values go only to encrypted secret staging. Preview and approval bind immutable
version references and show secret key changes. Use the printed request ID with
`--release-secrets-request-id ID` to replay staging within 24 hours. Candidates
receive the proposed production versions, and rollback restores the previous
code, configuration and secret versions. Keep old external credentials valid for
the rollback window. Staging credentials are never copied to production.

Promoting with production secret changes is not available yet.
