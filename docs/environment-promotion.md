# Environment promotion

Promote what you tested: move an artifact and its pinned configuration from one environment (such as staging) to the next, with health checks, migrations and queue workers handled together.

## Promote a tested HTTP configuration snapshot

Use the existing environment promotion command to transfer a tested artifact and
its pinned non-secret variables together:

```sh
gregale environment promote my-project --from staging --to production --sync-config --yes --wait
```

Both environments must have complete active HTTP release graphs. The preview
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

## Guides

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

## Promotion admission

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
