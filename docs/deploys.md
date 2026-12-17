# Deploys

The normal deploy path is source-first and wait-by-default:

```bash
gregale deploy
gregale deploy --path services/api
gregale deploy --tarball build/source.tar.gz
gregale deploy --image ghcr.io/acme/api@sha256:...
```
## What gets uploaded

By default `gregale deploy` uploads the committed `HEAD` of the selected
directory when the repository has an `origin` remote, and the files on disk
otherwise (`--source=worktree` includes uncommitted changes). Before upload:

- **Excluded by default:** `.git`, `.gregale` (the CLI's local context), `node_modules`, `vendor`, `__pycache__`,
  `.venv`, `dist`, `.next`, `target`, `coverage`, `.cache`, `.DS_Store`,
  `Thumbs.db` and `*.pyc`, at any depth. A Go `vendor/` directory with
  `vendor/modules.txt` ships, because it is source. When the app builds with
  a Dockerfile, `dist`, `.next`, `target`, `coverage` and `.cache` ship too
  (Dockerfiles commonly `COPY target/*.jar` or `COPY dist/`), and
  `.dockerignore` applies the way `docker build` reads it.
- **`.gregaleignore`** at the source root uses `.gitignore` syntax. Later lines
  win, so `!dist/` re-includes a directory the defaults exclude. `.git` can
  never be included.
- **Symlinks** inside the source directory are uploaded as the file or
  directory they point to. A link that leaves the directory, dangles or
  contains itself stops the deploy with the link's name; exclude it in
  `.gregaleignore` or copy its target in.
- **Submodules** that are checked out are uploaded at the commit the
  repository records. A submodule that is not checked out is uploaded empty
  with a warning; run `git submodule update --init --recursive`.
- **Git LFS** files are uploaded with their real content when the objects are
  downloaded locally. Otherwise the pointer files are uploaded with a
  warning; run `git lfs pull`.
- **`.env` files** are scanned locally and credential-shaped values are
  redacted before upload (`--secret-scan=off` disables this). Use
  `--secrets-file` or `gregale env set` for real secrets.
- **Credential files in a local-files upload.** When the deploy uploads the
  files on disk (no Git repository, no `origin` remote, or
  `--source=worktree`), files that usually hold credentials stay on your
  machine: `.env` and `.env.*`, `.npmrc`, `.pypirc`, `.netrc`, `.pgpass`,
  `*.key`, `*.p12`, `*.pfx`, `*.jks`, `*.pem` files holding a private key,
  `id_rsa*`/`id_ed25519*` private keys, `credentials.json`,
  `.aws-credentials`, `.aws/credentials`, Google service-account and OAuth
  client keys and similar files. The deploy names each file it left out on
  stderr and in the `--json` receipt's `warnings` (`.env.example`,
  `.env.sample`, `.env.template`, `*.pub` and certificate-only `*.pem` are
  uploaded). Set runtime values with `gregale env push` or `gregale env set`;
  to upload one of these files anyway, add a negated rule such as `!.npmrc`
  to `.gregaleignore`. A secret found in a file that stays local neither
  warns nor fails `--secret-scan=strict`.
### Inspect the payload before uploading

```bash
gregale deploy --dry-run --explain-files
gregale deploy --dry-run --explain-files --worktree --json
gregale deploy --dry-run --explain-files --path services/api --source=head
```

This local inspection needs no login and makes no API calls. It uses the deploy
packers and reports included paths, byte sizes, excluded paths and the ignore
file and line responsible for a match. Sizes come from the finished archive,
including generated Go build files and secret-scan replacements. Credential-like
filenames are marked; file contents, secret values and ignore-rule text are not
printed. `--secrets-file PATH` excludes that file without importing its values
as remote configuration.

The default source selection is the same as deploy. HEAD reports describe Git's
normalized archive, so uncommitted, untracked and export-ignored files are absent.
An excluded directory represents its pruned subtree. For a declared workspace
member, the report includes the repository context and the selected source root.
For a functions project, select one function with `--path`; use `--project` to
inspect a project root archive. Image, tarball, remote repository and template
inputs are not supported by file inspection.

JSON includes `source_mode`, `commit` for HEAD, `file_count`, `included_bytes`,
`compressed_bytes` and `files`. Each file records its logical `path`, included
`archive_path`, `included`, `bytes`, `reason` and any `rule_file`/`rule_line`.
Account upload limits, remote configuration and runtime readiness are unchecked;
`account_limit_checked` is false. Ordinary `--dry-run` without `--explain-files`
continues to compare authenticated remote state.
### Check PostgreSQL capacity during a rollout

```sh
gregale deploy --name checkout --dry-run --postgres-pool-max 8 --json
```

For an existing request app in the default scope, the dry run can compare
one extra candidate replica with the database's current connection headroom.
Supply the candidate's total pool cap per replica for each bound database.
`--postgres-capacity` requests the check without a pool cap and reports the
missing input when the rest of the rollout evidence is available.

The `preview.postgres_capacity` JSON field identifies the source archive or
image digest, the serving deployment, and the assumptions. It reports the
projected headroom or shortfall and the budget expiry for each database. An
unverified candidate, a stale budget, or overlap already present in the
database-wide budget yields `unknown`. The estimate covers the additional
rollout replica. It leaves sleeping databases idle and is advisory.
### Limits

| Limit | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| Upload (packed archive) | 100 MB | 100 MB | 250 MB | 250 MB |
| Expanded source | 2 GiB | 2 GiB | 2 GiB | 2 GiB |
| Files and directories | 10,000 | 10,000 | 10,000 | 10,000 |
| App layer after build | 256 MB | 512 MB | 1 GB | 2 GB |
| Build | 2 vCPU, 2048 MB, 15 min | same | same | same |

A deploy over a limit fails before upload with the limit and the observed
size. Large source uploads resume after a dropped connection.
### Accept-time checks

Every source deploy, from the CLI, the API, a GitHub push or a project, is
checked before a build starts:

- **Credentials.** A known credential format (cloud, payment, VCS and AI
  provider keys, private keys, Gregale deploy tokens) refuses the deploy with
  the file and line. Heuristic high-entropy values and test-mode keys do not
  block; they are listed on the deployment
  (`gregale deployment ID --show-secret-scan`; see
  [deployment scans](deploy-scans.md)). Subresource Integrity digests
  are never flagged. To keep a deliberately committed value, such as a test
  fixture or a documented example key, add `gregale:allow-secret` to its line
  in a comment.
- **Stateless contract.** Apps lose local writes when they park, so a
  database file under a top-level `data/` or `db/` directory (SQLite, DuckDB,
  Postgres, MySQL, MongoDB or Redis data) refuses the deploy, as does a
  Dockerfile `VOLUME` or filesystem mount. Migrations, schemas and seed files
  in those directories are fine. Keep data in managed Postgres or object
  storage.

A GitHub push these checks refuse is not retried: the same commit gets the
same answer. The commit gets a failed `gregale / <app>` check naming the file
and line, and the organization's activity feed records the refusal. Fix the
file and push again.
### Dockerfile builds

To deploy any Dockerfile app, keep the `Dockerfile` at the source root:
Gregale builds it with BuildKit. To use another
Dockerfile or pass build options, declare them in `gregale.yaml`:

```yaml
build:
  dockerfile: docker/Dockerfile.prod   # relative to the source root
  target: runtime                      # a FROM … AS stage
  args:
    NODE_ENV: production
  secrets:
    - id: npmrc          # RUN --mount=type=secret,id=npmrc
      secret: NPM_TOKEN  # an app secret
```

Up to 64 arguments of at most 4 KiB each and 16 build secrets are accepted.
Secret values never reach the image or the build log. A `HEALTHCHECK` command
in the Dockerfile gates readiness: the deployment serves only after it passes,
and an instance whose check keeps failing restarts. Use `HEALTHCHECK NONE` to
opt out.

Gregale checks declared Dockerfile secrets and SSH keys in the target scope
before queuing a new source build. If a required key is missing or restricted
to release tasks, the API returns HTTP 409 with `build_secret_unavailable`
and the affected names. Check aliases and the target scope first. For a new
build-only token, run `gregale env set --app my-api NPM_TOKEN="$NPM_TOKEN" --build-only`
and resubmit. If Gregale cannot check the metadata, it returns HTTP 503 with
`build_secret_check_unavailable`. Retry the request once the store recovers.
The worker checks again when it starts.

For a production source review with `check_configuration` enabled,
`build_secret` checks cover the target's inline Compose build. A reviewed
release keeps the target's build settings. It ignores new build options in
the repository manifest.

### Retries and retention

`gregale release retry` rebuilds from the uploaded source for 24 hours after
the upload; after that, deploy again from your source. A build waiting in the
queue for 6 hours, or a deployment making no progress for 3 hours, fails
with a stable error code.

When a build finishes while no compute node has room for the app's first
boot, the deployment waits in `snapshot_prepare` for up to 5 minutes and is
retried each minute; only then does it fail with `capacity_unavailable`.
A release command waits the same way: while no node has room for its task
environment, the task returns to the queue and is placed again every 20
seconds, for up to 5 minutes from the first refusal, and only then fails the
deployment with `release_infrastructure_failed`. One-off commands such as
`gregale app exec`, and command crons, do not wait; they fail at once with
`capacity_unavailable`.
### Follow a GitHub PR preview

`gregale release follow --preview` waits for a preview of the commit you just
pushed and can print its build logs. See
[Create and follow a pull-request preview](pr-preview-create.md#follow-a-push-until-its-preview-is-ready).
### Follow a GitHub push

`gregale release follow` waits for the deployment a push starts and follows it
to a verified release, including pushes deployed by GitHub Actions and
CI-gated deploys. See [Follow a GitHub push to its release](github-follow-push.md).
### Rebuild a GitHub release

Open a GitHub deployment in the dashboard and select **Rebuild**, or use
the exact deployment ID from the CLI. A rebuild fetches the original full
commit through the app's bound GitHub installation, even if the branch has
advanced. The review shows the build root, cache choice, serving predecessor,
and the new release's required checks.

When `gregale release follow` stops at an exact failed build, it prints a
command to review that deployment. With `--json`, the same command and
pinned selectors are in `rebuild_review`. The MCP release card also offers
**Review rebuild**, followed by **Start rebuild** and the exact receipt watch.

```sh
gregale release rebuild DEPLOYMENT_ID --cache bypass
gregale release rebuild DEPLOYMENT_ID --rebuild REBUILD_ID --apply
gregale release rebuild DEPLOYMENT_ID --rebuild REBUILD_ID
```

The default cache mode is `reuse`. Choose `bypass` to build with fresh
artifact and dependency caches and a cold builder. The receipt reports
`build_cache_status: bypassed` once the builder records that decision.
A rebuild still resolves mutable dependencies using the repository's build
instructions.

Use the original rebuild ID to recover after an interrupted submission.
Reading the receipt shows the exact new deployment and build. If submission
stopped before queuing the build, apply the same saved review to resume it.
The dashboard keeps the receipt ID in the address bar, so reopening the
page resumes the same rebuild. Hosted MCP exposes
`gregale_plan_deployment_rebuild` and `gregale_apply_deployment_rebuild`
in the release toolset and `gregale_get_deployment_rebuild` in core.

To follow the exact build through staging from the saved receipt, add
`--follow`. `--timeout` sets the observation deadline, which defaults to
10 minutes. After an interrupt or a timeout, reuse the same command.

```sh
gregale release rebuild DEPLOYMENT_ID --rebuild REBUILD_ID --follow
```

The watch reports the build step when available, the builder's cache
decision, and any failed build step or required check. A verified result uses
the stored HTTP evidence for the exact rebuilt deployment. The watch stops
at verified staging, a terminal failure, or a gate that requires action.
The output links to that release. Hosted MCP shows the same read in a
live card on clients that support MCP Apps. Text clients can repeat
`gregale_get_deployment_rebuild` with the same IDs for the structured
`observation`. Build-step names follow existing build-log permissions.

For public HTTP apps, the watch prints a guarded `gregale release traffic promote`
command for the latest verified production candidate while its recorded
predecessor still owns traffic. The command includes both deployment IDs and
`--verify-production`. On the MCP card, open **Review promotion** to inspect
the same traffic change before confirming it. Gregale applies the existing
production approval rules. Reopen the rebuild watch to recover the promotion
attempt and the canonical production response.

If that response failed on the rebuilt release while it still serves
production, **Review rollback** shows the failed GET and the recorded
predecessor before approval. The watch recovers the accepted operation ID
and reports the traffic switch and the restored release's HTTP check
separately. Follow the printed `release rollback status --operation` command
to resume from a terminal.

The rebuild watch also prints `gregale release diagnose --from-promotion`
for the original failed request. On either MCP card, **Investigate failed
check** reads the original request ID and correlated runtime logs using the
existing diagnostic permissions. The recorded failure stays visible after
rollback and when its request evidence is unavailable. Investigation reads
stored evidence and sends no request to the app.

After the reviewed `release submit-fix --from-promotion` creates and
registers a draft, reopen the same rebuild to find **Continue repair**.
The watch links the draft and reports the reviewed commit, exact private
deployment, and the result of the original GET. A newer pull request head
needs its own review and preview check. From the CLI, use the printed
verification command or run `release submit-fix --from-promotion ATTEMPT --status`.

After merge, **Continue repair** follows the exact staged release through the
retained preview receipt. **Review repair promotion** uses the existing traffic
guard and approval. The CLI prints the equivalent
`release verify-fix --app APP --from-promotion ATTEMPT --promote` command.
The accepted promotion queues the original production GET. Reopen the same
rebuild watch to see its attempt and the release that answered.

Open a saved rebuild and its repair from a GitHub PR or a Gregale dashboard
release link with `gregale release open LINK`. Add `--watch` to follow the
selected rebuild. If several rebuilds share the source, the CLI lists the exact
builds and how to choose one with `--rebuild ID`.

Rebuilds currently support single-app HTTP projects with a bound GitHub
repository, an unchanged build root, and one serving production release
on a plan that supports traffic splitting. The new deployment starts at
zero traffic. It must pass its own staging checks and be promoted explicitly.
## Waiting and resuming

While a build runs, its log gets one `build step:` line for each new BuildKit
step, such as `build step: [build 3/5] RUN mvn package`. `gregale deploy`
prints them as they arrive. A project deploy shows each building service's
newest step next to its stage (`orders: image_build [build 3/5] RUN mvn
package (2m10s)`), and `--json` writes a `service_build_step` event with
`service`, `deployment_id`, `step` and `elapsed_s`. A step's own output stays
out of the live view; the end of the build output follows when the build
finishes, and `gregale logs <app> --deployment <id>` shows the whole log.

Interrupted single-app deploys save a local session. Run
`gregale release resume --app my-api`, or `gregale release resume SESSION_ID --json`,
to reconnect to the same accepted deployment and finish pending lifecycle/scaling
settings without local source. Resume checks saved app identity and conflicting
settings before writing. See [saved deploy recovery](cli/deploy.md#recover-an-interrupted-deployment).

A release can be live while its cron configuration is still incomplete. Inspect
an API, Git, or CLI deployment with `gregale deployment <deployment-id>` or
`gregale deployment v42 --app my-api --json`. Deployment details include
`configuration.crons.status`, a stable `reason` code, an explanation and recovery
hint. Status is `pending`, `activated`, `conflicted`, `discarded`, or `not_managed`
when no deferred activation is recorded. Current schedules stay active while
builds or partial rollouts are in progress.

Pending cron changes activate automatically when the release is ready and owns
all production traffic. A conflict reports operator edits, changed quotas, or
cron identity changes. A discarded intent reports failed, canceled or
superseded work. Inspection and saved-session resume do not submit another build
or overwrite schedules. Inspect the stated reason and current crons before
starting a new deployment attempt to resolve a terminal conflict.

In JSON, `configuration.complete` covers server-managed cron activation.
The deploy receipt's `configuration_complete` also covers pending saved CLI
lifecycle and scaling settings. An `activated` result records that the intent
was applied; a later deployment can subsequently change schedules.

Use `--no-wait` when a CI job only needs the queued deployment ID. Use
`--timeout 900` to bound a wait, and `--idempotency-key KEY` when a retry must
represent the same logical deploy. Archive and full-commit-SHA deploys without
secrets derive a key from the source and flags, so repeating an identical deploy
returns the deployment already in progress or live. Branches, tags, short SHAs,
and secret bundles use a fresh key per invocation; transport retries reuse it.
A local wait timeout or interruption preserves accepted deployment configuration;
resume with `gregale release wait <deployment-id>`. The server bounds every
deployment on its own: a build still waiting in the builder queue after 6 hours
fails with `deployment_queue_timeout`, and a deployment with no build running
that makes no progress for 3 hours fails with `deployment_stalled` (a running
build is bounded by the build timeout). Deploy again after either. Submission errors report
accepted, rejected, or unknown acceptance. Accepted and unknown outcomes retain
staged triggers, profiling, and tracing; only definite rejection restores prior
settings. Inspect deployment history and reuse the printed retry key when
acceptance is unknown. A deployment that failed, was
cancelled, or was superseded is never replayed: re-running the same deploy
starts a new one.
`--reason`, `--tag`, and `--deployed-by` annotate deployment history.

Every successful wait ends with readiness plus a platform-side smoke request;
a queued build is not reported as live. The final output includes the app URL,
a release summary against the previous deployment, and a copy-paste rollback
command when a previous release is available:

```
✓ Deployed. https://my-app.gregale.app
Release summary:
  Changes since d0:
    commit_sha         "old" -> "new"
  Rollback: gregale rollback my-app --to d0
```

With `--json`, the receipt keeps the existing deployment/provenance fields and
adds `release_summary` with `previous_deployment_id`, `changes`,
`rollback_target_id`, and `rollback_command`. A queued `--no-wait` deploy has
no release summary yet because the new release is not live.

### Measure deployment time

`GET /v1/deployments/{id}` returns `timings` when measurements are available.
`GET /v1/apps/{slug}/deployments/{id}/summary` includes the same fields under
`deployment.timings`. Durations use milliseconds. An omitted field means
the interval is unavailable or still open. Zero is a recorded duration.

| Field | Interval |
| --- | --- |
| `time_to_ready_ms` | Deployment creation through the first completed readiness stage, excluding upload time |
| `build_queue_ms` | Build enqueue through worker start |
| `build_execution_ms` | Worker start through build finish, including cache lookup |
| `post_build_image_ms` | Successful build finish through the end of the enclosing image build stage |
| `hosting_verification_ms` | Hosting verification from first attempt through completion, including retries |

Intervals overlap. For example, verification can run during snapshot
preparation. Use `time_to_ready_ms` for the total.

From the repository root, run `python3 scripts/first-hour/deployment_timings.py receipts/*.json`
on saved detail or summary responses. The report counts each deployment
once, separates incomplete, cancelled and failed runs, and shows the median
and nearest-rank p95 for ready deployments by build cache outcome. Each
interval has its own sample size. Older receipts contribute any recorded
stage durations and verification timestamps.

### Explain a rebuild

Deployment details and the current deployment in a summary can include
`build_cache` alongside `build_cache_status` and `cache_key_sha256`.

```json
{
  "build_cache": {
    "status": "miss",
    "reason": "source_changed",
    "previous_deployment": "63ea27d9-705a-467a-810d-d9e4a3655554",
    "dependencies_restored": true
  }
}
```

In this example the source archive changed from the older live deployment
in the same app and scope. The builder imported a dependency cache. BuildKit
checks each step against its inputs and can still run an install step.
The previous deployment identifies the comparison only.

| Reason | What happened |
| --- | --- |
| `exact_match` | The builder used a verified cached image and skipped the build VM. |
| `clean_rebuild` | The deployment explicitly bypassed the cache. |
| `source_changed` | The source archive digest differs from the live revision. |
| `recipe_changed` | Same archive, different build key. Check build settings, runtime and builder versions. |
| `entry_missing` | The worker found no matching local image and could not establish an input change. |
| `cache_unavailable`, `builder_unavailable`, `lease_failed`, `reuse_unavailable` | The worker could not use the cache, identify its build environment, reserve the artifact or enable the requested reuse. |
| `entry_invalid`, `source_maps_invalid`, `builder_changed`, `origin_unverified` | The worker rebuilt after a validation failure or builder change. |

`dependencies_restored: false` means an eligible build started without
a staged dependency cache. An absent field means no restore was reported.
Older builds may only have the original status. The timing report groups
ready deployments with known results by `by_cache_reason` and
`by_dependency_cache` so you can compare restored and cold builds.

When a service keeps an unchanged BuildKit cache imported from an eligible
sibling, the builder can retain it under the service's own key. Changing
another service's dependencies then leaves that cache available. Files
are hard-linked on the builder node and remain subject to cache eviction.

## Deploy from GitHub

Connect GitHub once, bind an app to a repository, and every push to the app's
production branch deploys it. Gregale reports each deployment as a `gregale`
Check Run on the pushed commit.

```bash
gregale github connect
gregale github link my-api --repo acme/my-api
```

Pull requests into a bound branch get [preview environments](preview-environments.md).

- [Connect a GitHub repository and deploy on push](github-connect-repository.md)
- [Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md)
- [Deploy from any CI with a deploy token](github-deploy-tokens.md)
- [Follow a GitHub push to its release](github-follow-push.md)
- [Troubleshoot GitHub deploys](github-troubleshooting.md)
## GitHub Actions

`gregale github setup my-api --repo acme/my-api` writes a deploy workflow and
hands production deploys to it; `--wait-for CI` deploys only commits your CI
passed. `gregale deploy --github` prints a starter workflow. See
[Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md).
### Deploy tokens

Other CI systems deploy with a deploy token, a credential bound to one app:

```bash
gregale app deploy-token create --app my-api --label ci   # default expiry: 90 days
```

See [Deploy from any CI with a deploy token](github-deploy-tokens.md).
## Revisions

Every deploy creates an immutable revision, numbered per app and shown as
`v41`, `v42`, `v43`. A revision is never rewritten — a redeploy supersedes it
and creates the next one — so it is a stable handle you can keep in a runbook
or an incident channel.

Deploys of one environment go live in the order you start them, not the order
they finish. If you start another deploy before an earlier one goes live, the
earlier one never goes live: it is superseded when it reaches the cutover,
whether or not the newer deploy succeeds.

When a revision goes live, the previous one stops taking new requests at once.
Its instances that are still answering requests keep running for up to
30 seconds so those requests can finish, then park. An instance with nothing
in flight parks immediately. The draining instances use the one extra
instance a rollout may run beside the app's limit, so a one-instance app keeps
its old instance's requests while the new revision starts. Only an app that
is already past that, its limit plus the extra instance, parks the old
instances at once so the new revision can start.

Use a revision anywhere a deployment ID is accepted (see
[Roll back to an earlier revision](rollback-to-revision.md)):

```bash
gregale rollback my-api --to v41
gregale release traffic set --app my-api --release v42 --percent 10
```

`gregale release traffic status my-api` lists the live revisions and their weights.
While a canary rolls out it also prints the canary's current step and the
`gregale deployment advance --expected-step` command for it.

Setting one revision's weight hands the rest to the other live revisions, in
proportion to their current weights, or evenly when all of them are at 0%. Two
kinds of revision stay at 0% and never take that remainder: a canary its
rollout aborted, and a revision that has not served yet (one staged with
`--no-traffic`). They receive traffic only when you name them. A change that
would leave only such revisions to take the remainder fails with
`traffic_percent_sum_invalid` (409).

Every revision in a split runs its own instance, and an app runs at most its
`max_concurrency` plus one instance during a rollout. A split can therefore
send traffic to at most `max_concurrency` + 1 revisions: with the default
`max_concurrency` of 1, that is two. A change that would send traffic to more
fails with `traffic_split_release_limit` (422), which reports the limit and
the requested count. Take a revision out of the split first, or raise the
limit with `gregale app my-api --max-concurrency N` (up to your plan's
concurrency).

Revision numbers are per app, so `v41` of one app is unrelated to `v41` of
another. Numbers may skip values: preview deploys and retries consume them
too.
## Cancel

`gregale release cancel <id>` stops a deployment that is still pending,
building, imaging or snapshotting. The release that is live keeps serving: a
`gregale deploy` waiting on the cancelled deployment reports that it was
cancelled before it went live and exits with status 2. Over the API, send
`POST /v1/apps/{slug}/deployments/{id}/cancel`.

A live deployment cannot be cancelled
(`deployment_cancel_live_forbidden`); roll back to an earlier one with
`gregale deploys rollback` instead.

`gregale release hide <id>` hides a finished deployment from lists. It does
not stop anything, so a deployment that is still in progress is refused with
`deployment_hide_in_flight`: cancel it first, then hide it.
## Deployment aliases

A deployment alias gives one exact revision a stable hostname of its own:

```bash
gregale release alias set --app my-api --name candidate --release v44
```

An alias can point only at a live or in-progress deployment, and that
deployment's build is kept while the alias exists. Each app can have 5
aliases on Free, 10 on Hobby, 25 on Pro and 50 on Scale. Setting a new alias
above the limit fails with `plan_limit_deployment_aliases` (403), which reports
the limit and the current count; re-pointing an existing alias always works,
so delete one (`gregale release alias delete`) to make room.
## More on this topic

- [Safe releases](releases.md) — Safe changes, database releases and rollbacks, release gates, and the release page.
- [Release approvals, freezes and schedules](release-controls.md) — Require approvals, freeze deploys, and schedule releases for a chosen time.
- [Progressive rollouts](rollouts.md) — Dark deployments, canary stages, safe-by-default rollouts and sticky revisions.
- [Roll back to an earlier revision](rollback-to-revision.md) — Put an earlier revision back on traffic.
- [Atomic project releases](project-releases.md) — Release every service of a project together, with readiness checks and schema contracts.
- [Environment promotion](environment-promotion.md) — Promote a tested artifact and its configuration from one environment to the next.
