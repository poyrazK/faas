# Safe releases

Every deploy to production is a release. This page covers what makes one safe: how Gregale handles changes it cannot undo, releases that change the database, rollbacks that restore it, release gates on your own signals, and the release page.

## Guides

- [Roll back to an earlier revision](rollback-to-revision.md)
- [Undo a bad migration: roll back the app and its database](rollback-with-database.md)
- [Fix a failed release command](release-command-failures.md)
- [See what a release changes](releases-diff.md)

## Safe changes

Preview a change with `gregale deploy --diff` or `--dry-run`. For a bad live
release, use `gregale rollback APP`; rollback reuses the previous live
artifact instead of rebuilding it, and waits until it serves again. Without
`--to`, rollback (and automatic rollback) returns to the deployment that most
recently stopped serving traffic, not the most recently created one. It rolls
back production; an app that serves only in one other environment rolls back
that environment, and a release of any other environment needs `--to`. A
rollback that fails its readiness or hosting check leaves the current release
serving, and one that finds another release went live first is not applied
(`rollback_release_changed`). Every rollback has a receipt:
`gregale rollback status my-api --operation <id> --wait`. See
[Roll back to an earlier revision](rollback-to-revision.md), and
[`gregale release list`](cli-reference.md#release-list) for deployment
history and annotations.

## Releases that change the database

A release command (`release:` in a Procfile, or `release.command` in the
manifest), typically a migration, runs before the new version serves. The
release it replaces keeps serving while the command runs and through the
rollout, so the old code always runs against the new schema for a while.
Write migrations that the previous release can live with: add columns and
tables first, and remove what the old code uses only in a later release.

A command that exits non-zero or times out fails the deployment with
`release_command_failed`; one Gregale could not run fails with
`release_infrastructure_failed`. One that ended without an exit code makes the
next release of that environment fail with `release_outcome_uncertain` until
you check the database and run `gregale release resolve`. Release commands of
one app run one at a time per environment, oldest first. In every case the
previous release keeps serving. See
[Fix a failed release command](release-command-failures.md).

A rollback restores code, never the database. Rolling back to the release
that was serving when the migration ran needs nothing extra. If a release
command ran after the target last served, the rollback is refused with
`rollback_crosses_release`, which names the releases it crosses and the
`gregale postgres restore` point before them. Pass `--acknowledge-releases`
(at a terminal, type the app's slug; in the API,
`"acknowledge_releases": true`) to roll back anyway. A failed release counts
too. Automatic rollbacks never acknowledge: when one cannot roll back, the
release's decision records `rollback_skipped: "rollback_crosses_release"`
and its timeline shows `watch_regressed`. `gregale release summary <id>` and
`GET /v1/deployments/{id}` show a deployment's release run as `release`: its
status, start and finish times, and the databases it can migrate.

## Rollbacks that restore the database

`gregale rollback my-api --to v41 --restore-databases` rolls back the code and
the managed PostgreSQL database that its release commands migrate (attached
with `--access migration`) together. Gregale restores a copy named
`<name>-before-v<revision>` to the last whole second before the earliest
affected release command, including the release that replaced the target.
If a matching permanent copy is ready, Gregale can reuse it. Review any
writes to that copy before confirming. The app keeps
serving until the copy's credentials are verified. Then it is fenced and
drained, its bindings move to the copy under the same variable names, the
target becomes live, and the first request cold-boots it. Until that switch,
any failure or `gregale release rollback status my-api <id> --cancel` unwinds
it.

Run [`gregale rollback check my-api --to v41`](rollback-to-revision.md#check-a-rollback-before-changing-traffic)
to see code and database readiness together. Add `--restore-databases` to
use the database result for the exit code. For a new copy, a passing check
requires provider history covering the restore point and either room in
the plan or an available [replacement](rollback-with-database.md#recover-at-the-database-limit).
Both checks are read-only.

After the app resumes, Gregale [checks production HTTP health](rollback-with-database.md#verify-the-restored-app).
If the switch ends in `health_failed`, the bindings have already moved.
Keep both databases and inspect the live revision. Use
`gregale rollback diagnose <slug> <switch-id>` for probe evidence and
`gregale rollback verify <slug> <switch-id>` to recheck health once the issue
is resolved. A switch with
`health_status: skipped` needs a separate health check.

The CLI shows every affected migration before asking you to type the app name.
For automation, preview the pair with
`gregale release diff v43 --app my-api --against v41 --restore-impact` and
pass the reviewed hash with `--acknowledge-releases --restore-plan-hash <SHA256>`.
Gregale rejects a changed plan before starting the switch.
See [Review the plan before approval](rollback-with-database.md#review-the-plan-before-approval).

Writes after the restore point stay only in the original database. The app is
usually unavailable for under a minute plus a cold start. Each switch handles
one database. Approval reserves the exact copy. At the database limit
one extra billable copy may be reserved for recovery. An account runs at most three
switches at once (`database_switches_active`, 429). After a
switch, rolling back to a release whose migration it undid is refused with
`rollback_target_database_restored`.

When the code is fine and the data is not, restore the database to a point
you pick and switch the app without changing its code:
`gregale postgres restore orders --name orders-0900 --point-in-time <time> --switch my-api`
([Restore and switch an app](postgres.md#restore-and-switch-an-app)).

`gregale rollback switches my-api` lists an app's switches. The API is
`"restore_databases": true` on `POST /v1/apps/{slug}/rollback` (it needs
`"acknowledge_releases": true`, the `postgres:manage` scope and a verified
email), then `GET /v1/apps/{slug}/database-switches/{id}` and
`POST /v1/apps/{slug}/database-switches/{id}/cancel`. An enforced binding
release policy also applies: the switch checks the published bindings before
changing the serving code. See
[Undo a bad migration](rollback-with-database.md).

## Release gates

Gregale already stops a release whose 5xx rate, latency, crashes or memory
regress. Release gates add the signals only your app knows about:

```bash
# Abort or roll back when the release introduces a new error group with 3 or more events.
gregale release gate create --name no-new-errors --new-errors --min-events 3
# ...when orders per minute average below 5.
gregale release gate create --name orders --metric orders_per_minute --below 5
# ...when orders per minute drop more than 30% from before the rollout.
gregale release gate create --name orders-drop --metric orders_per_minute --max-drop 30
# ...when its AI gateway calls cost 30% more each than the previous release's.
gregale release gate create --name ai-cost --ai cost_per_call --max-increase 30

gregale release gate list
gregale release-gates rm orders
```

Release gates need the Hobby plan or higher. Two more gate kinds are in
preview, because the SLOs and synthetic checks they judge are; they work once
Gregale turns those on for your account:

```bash
# ...when the release burns the checkout SLO 10x too fast.
gregale release gate create --name checkout-slo --slo checkout --max-burn-rate 10
# ...when the canary fails the "checkout" synthetic check more than the
# release it replaces (and more than 10% of the time).
gregale release gate create --name checkout-probe --check checkout
```

The canary judges every gate on each tick, over the traffic since the rollout
started. The post-release watch judges them again for 30 minutes after the
release reaches 100%. When a gate fails, the canary is aborted (rule
`abort_release_gate`) or the release is rolled back (rule
`abort_post_release_gate`). The rollout decision names the gate and what it
measured. Because the post-release watch needs `rollback_on_5xx`, a
production release of an app with gates that takes traffic without a canary
cannot also turn `--rollback-on-5xx` off (`409`): nothing would judge it.

How each gate judges:
- **`slo` gates** compare the release's bad requests with the SLO's error
  budget. 5xx count as bad for availability SLOs; requests slower than the
  threshold count for latency SLOs. A gate fails only when the release is
  also worse than the revision it replaces.
- **`new_errors` gates** count error groups that the release produced first.
- **`custom_metric` gates** bound the metric's average over the window, read
  from the metric's history: every value you pushed, not only the latest. Push
  at least `min_samples` values (default 20) in the window, or the gate is not
  judged. Custom metrics are reported per app, not per revision, so these
  gates are most useful after the release takes all the traffic.
- Both metric gate kinds read the metric's aggregate. Add
  `--metric-label key=value` (repeatable; `labels` in the API) to judge the one
  labelled series with exactly those labels, for example
  `--metric orders_per_minute --metric-label region=eu --below 5`.
- **`metric_change` gates** (`--max-rise` or `--max-drop`) compare the
  metric's average, read from its history the same way, with its average over
  the same length of time before the rollout started. Use them when a fixed
  bound would have to be guessed: "orders must not drop by 30%" holds across
  seasons. Both windows need `min_samples` values. A metric that averaged zero
  before the rollout is not judged.
- **`synthetic` gates** (`--check`) send one of the app's
  [synthetic checks](synthetic-checks.md) to the canary and to the stable revision
  once a minute, pinned to each revision. A probe passes when the response
  has the check's expected status, or any 2xx when it names none. The gate
  fails when the canary fails more than `--max-failure-percent` (default 10)
  of its probes and more than the stable revision does, so an outage of a
  shared dependency does not abort a good release. Probes that get no answer
  are not counted. Synthetic gates run during canaries only: a release
  without a canary keeps its scheduled synthetic checks. A check that a gate
  probes cannot be paused or deleted (`409`) until the gate is removed, as an
  SLO a gate judges cannot be deleted.
- **`ai` gates** compare the release's AI gateway calls with the previous
  release's:
  `error_rate` (provider errors), `flagged_rate` (answers truncated, refused,
  empty, invalid JSON or with a failed tool call), `cost_per_call` or
  `ttfb_ms` (time to first byte). The gate fails when the release is more
  than `--max-increase` percent worse (default 50), and worse by more than a
  floor: 1 percentage point, 1 millicent per call or 50 ms. Both releases need
  `--min-samples` calls. Only calls from the app's instances count;
  `gregale ai deployments` lists them by deployment.

A gate that has too few requests, probes or values (`--min-samples`: default
20, or 6 probes for synthetic gates) is not judged. A gate never holds a
rollout on missing evidence. The rollout decision still lists it, with
`not_judged: true` and what it was waiting for, such as "not judged: 4 of 20
requests so far", so a canary that completes on a quiet app shows which gates
never ran. An SLO that a gate judges cannot be deleted until the gate is
removed.

## What changed between releases

`gregale release diff v42` shows what a release changes compared with the
release that served before it, and `gregale release diff v42 --against v38`
compares it with any release of the app. It reports code (commits, a GitHub
compare link, whether the image changed), configuration keys added, removed
or changed (never values), packages from the two builds' SBOMs, runtime
settings, and the release command. A section shows
as unknown when its history is gone: config history keeps the last 100
revisions per scope, and image releases have no build SBOM. The approval page
and the "approval needed" message show the same comparison.
`gregale release summary` remains the quick view: rollout status, rollback
target, and release fields against the previous deployment. See
[See what a release changes](releases-diff.md).

## The release page

Every release has a page at `/dashboard/releases/<id>` that tells its whole
story in one place. The terminal shows
the same history:

```bash
gregale release timeline v42           # phase, gates, approvals, then every event
gregale release timeline v42 --json    # GET /v1/deployments/{id}/timeline
```

The page and the command show:
- **Where the release is:** building, scheduled, waiting for approval,
  rolling out, held, watched after the rollout, released, rolled back or
  replaced, with one line saying why. For example: "Held at step 2 of 4, 10%
  of traffic: 12 of 50 requests".
- **What happened, oldest first:** creation, the schedule, approval requests
  and decisions, the rollout start, each canary step with the evidence
  behind it, holds, release gate results, completion, the post-release
  watch, an abort or rollback, and the release that replaced it. Repeated
  holds for the same reason show as one line with a count.
- **What changed:** the same comparison as `gregale release diff`.

For a public HTTP app's default production scope, the release page and
`gregale release timeline <id>` also show the staged HTTP and browser checks,
the required GitHub Actions job when configured, approval state, and current
production traffic assignments. When automatic promotion is configured, the
same view shows its policy and the current release's blocker or verification
status. For a balanced canary, it shows the step and any hold or abort reason.
The latest accepted
guarded promotion for that deployment includes its attempt ID and timestamped
gateway observations. After rollback, the candidate's failed observation stays
on its release while the traffic snapshot shows the restored release.

Use the deployment ID in the GitHub check to recover a promotion after a
disconnected terminal. The `release_evidence.next_action` field in `--json`
includes the next review or verification for the exact release, when available.

While a canary rolls out, the page can advance it one step or abort it and
return traffic to the stable release. It uses the same API routes as the CLI,
so the same roles, MFA, approval, freeze and gate checks apply. A release
waiting for approval links to its approval page. The page refreshes itself
while the release is in flight. The deployment page (build, scan and logs)
and the approval page link to it.
