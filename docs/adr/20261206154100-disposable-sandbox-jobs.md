# ADR 20261206154100 — Disposable sandbox jobs

## Context

Sandbox sessions already run commands, import connected GitHub source, and
persist workspace directories. A client that chains those calls must stay
connected or reconstruct its own progress and teardown.

## Decision

Apid admits one ephemeral sandbox and its job in the same database transaction
under the account's admission lock. The job owns the session, references it by
ID, and uses the existing queue, plan, egress, and snapshot limits. The same
account and idempotency key recover the job for the same request.

A control-plane worker claims a bounded step with a database lease. It records
the checkout's exact commit, command handle, retained stdout and stderr, and
optional workspace snapshot receipt. It checkpoints before dispatching a
command or writing an archive. A worker that reclaims an uncertain dispatch or
archive records a failure and closes the sandbox. Polling a known command
handle can continue after a restart. Cancellation requests teardown, and a
terminal job result is published after the session ends.

The job record follows the account's workspace snapshot retention period.
The sandbox owns command execution. The existing snapshot download endpoint
serves saved results after the session ends. CLI and MCP clients can retrieve
progress, logs, and a short-lived download link by the job ID.

## Local source snapshots

A job can start from an account-owned workspace snapshot. The CLI can upload
a local source archive directly under the existing snapshot quota and retention.
A direct upload reserves its compressed size and expected SHA-256 under the
account lock. Apid validates the complete archive before it publishes the
snapshot. A repeated upload of the same compressed bytes can reuse the
account's ready snapshot.

The job receipt records the snapshot ID and checksum. Existing sandbox boot
logic restores the source to `/workspace` before the job runs. Reruns use the
same snapshot ID while it is retained. Git working-tree uploads package
tracked files at their current local contents and unignored new files.

## Amendment 2026-12-13 — ordered steps in one sandbox

A job may supply `steps` in place of `command`. This keeps the whole sequence
under the existing admission, lifetime, worker lease and teardown rules.
One worker claims a single transition at a time. The existing JSONB request
stores the plan and progress stores the step receipts and retained output.
Ordered steps use the existing VM type and job states. Dependency caching
adds an index table over quota-bound workspace snapshots.

### Example

Send this body to `POST /v1/sandbox-jobs` with a distinct `Idempotency-Key`
per intended run. Use the same body with `POST /v1/sandbox-jobs/check` for
a dry run. A ready template named `node-22` must exist in the account.

```json
{
  "repository": "acme/service",
  "ref": "main",
  "template": "node-22",
  "timeout_seconds": 300,
  "steps": [
    {"name": "install", "command": ["npm", "ci"]},
    {"name": "test", "command": ["npm", "test"], "timeout_seconds": 120},
    {"name": "build", "command": ["npm", "run", "build"]}
  ],
  "artifacts": ["dist", "coverage"],
  "on_failure": "save_workspace"
}
```

- Supply one to 16 steps (`SandboxJobStepsMax`). Names are unique, up to 64
  ASCII letters, digits, dots, underscores or hyphens. Each command uses the
  existing argv limits and the request still has a 16 KiB limit.
- Each command starts a fresh process in the same checkout directory, or
  in `/workspace` for a source snapshot. File changes persist across steps.
  A shell's working directory and exported variables do not carry over.
  The worker resolves job credentials at each dispatch.
- The job timeout defaults to the plan's command limit. Its clock starts
  with the first command dispatch and includes time between steps. A step
  timeout further limits its own command. By default the worker stops at the
  first nonzero exit or signal, or if the shared budget expires between steps.
- The worker checkpoints `starting` before each dispatch. A reclaimed
  `starting` fails without repeating a command. A reclaimed `running` polls
  its saved handle. A successful intermediate step returns the job to
  `ready` with its receipt saved and the guest output cursors reset.
  Cancellation still requests teardown. Once a step has run, a retry
  needs review even when the job is between commands.
- `GET /v1/sandbox-jobs/{id}` returns `steps` in order. Each result has a
  name and state, with observed start and finish times, elapsed milliseconds,
  exit code or signal, retained byte counts and truncation when available.
  States are `pending`, `starting`, `running`, `succeeded`, `failed`,
  `cancelled` and `skipped`. The top-level exit refers to the last command
  that completed a successful sequence, or the first failed step after
  retries. Reruns start at the first step.
- `GET /v1/sandbox-jobs/{id}/logs?step=test` returns one step's logs using
  byte offsets relative to that step. Add `&attempt=2` to read only its
  second attempt, starting with offsets of zero. Without the filters, the two streams
  concatenate all steps in order. The existing 256 KiB combined limit covers
  the whole job. Each step reserves an equal share for later steps, and
  unused space carries forward. Log access checks are unchanged.
- Supply `artifact` or up to four non-overlapping `artifacts` directories.
  Each path is relative to the source. Saves run serially after the commands,
  including after a nonzero exit. The first save failure stops collection.
  Earlier completed archives remain available. Each entry of `artifacts`
  includes `path` and an `archive` receipt with the snapshot ID. The legacy
  `archive` field points to the first result. Snapshot quotas and expiry apply.
- With `on_failure: "save_workspace"`, a command failure or exhausted
  budget saves the entire source directory as `.` in place of the requested
  outputs. This may include generated or sensitive files. Cancellation,
  uncertain dispatch and a lost VM do not start an archive.

### Caching, concurrency and conditional execution

This example runs in one sandbox. A test failure skips the default success
path. Diagnostics and cleanup still run while the session and time budget
are available.

```json
{
  "repository": "acme/service",
  "ref": "main",
  "template": "node-22",
  "timeout_seconds": 300,
  "concurrency": {"group": "service-pr-42", "cancel_in_progress": true},
  "cache": [
    {"key": "npm-v1-${hashFiles(package-lock.json)}", "paths": [".npm"]}
  ],
  "steps": [
    {"name": "install", "command": ["npm", "ci", "--cache", ".npm"], "retries": 1},
    {"name": "test", "command": ["npm", "test"]},
    {"name": "diagnostics", "if": "failure", "command": ["npm", "ls"]},
    {"name": "cleanup", "if": "always", "command": ["npm", "run", "cleanup", "--if-present"]}
  ]
}
```

#### Dependency cache

- Configure the package manager to write to a **source-relative** directory.
  Workspace imports create new directories and leave existing directories
  untouched. Absolute paths and `~/` expansion are unsupported. Up to four
  non-overlapping paths may be cached. Cache only disposable dependencies.
  Job secrets and caches cannot be combined.
- Use a static key or include one `${hashFiles(path)}` expression naming
  an exact source file up to 2 MiB. Each key includes the account, repository,
  installation, requested ref, source snapshot ID, pinned template build,
  Docker setting and destination path. Replacing the file changes its hash.
  A pinned-commit rerun can therefore miss an entry created from a branch.
  Snapshot jobs reuse entries for the same input snapshot.
- Each path gets a separate bounded restore before command dispatch. The
  worker verifies the compressed archive checksum before importing into the
  guest. On a miss, successful jobs save the path after requested artifacts.
  Entries are immutable. Change the key to force a refresh. Concurrent fills
  keep the first published entry. A lost worker never repeats a cache write.
- Normal snapshot byte quotas and expiry apply. The index keeps at most 32
  entries per account by recent use. Evictions request deletion through the
  existing snapshot sweep. The maximum accepted compressed size per path
  is 128 MiB. Each restore or save has a 30-second worker budget. Cache
  failures do not block commands or required artifacts.
- The receipt's `cache` array gives `path`, `status` (`hit`, `miss` or
  `unavailable`), compressed `bytes`, `restore_ms`, `save_ms` and `saved`.
  Missing lockfiles and corrupt archives produce `unavailable`. A miss with
  no `saved` flag did not publish a new entry. The worker publishes the
  cache index and successful terminal job state in the same transaction.

#### Storage insights and cache cleanup

Use `GET /v1/sandbox-storage/insights` for the account's current workspace
snapshot quota. The existing `GET /v1/sandbox-storage` continues to show
hourly storage metering. All `_mb` fields here use MiB with fractions.

`used_mb` counts every snapshot once, including pending reservations,
expired archives and requested deletions until the storage sweeper removes
them. Browser profiles and reserved profile saves share this quota.
`breakdown` separates dependency caches, job artifacts, direct source
uploads, other workspaces, browser profiles, pending snapshot uploads and
snapshots awaiting the sweep. Once a job receipt expires, any remaining
archives without a known category count as other workspaces.
`available_mb` cannot fall below zero. `reclaimable_mb` counts all eligible
indexed caches, regardless of the active policy. `protected_entries` and
`protected_mb` show what cache cleanup must leave alone.

To preview a policy, send `POST /v1/sandbox-storage/cleanup-preview` with
one or both limits. For example, the following policy keeps up to 300 MiB
of dependency caches and expires entries after three full days without use.

```json
{"max_cache_mb": 300, "cache_idle_days": 3}
```

The preview reads the same inventory without touching last-use times,
changing the active policy or requesting deletions. `active_policy` shows
the saved limits when present. `cleanup.policy` identifies the proposed
limits, and `cleanup.would_delete_mb` and `cleanup.would_delete_entries`
estimate their impact now. A regular insights request shows `cleanup`
for the active policy only. No response includes cache keys or archive IDs.

Use `PUT /v1/sandbox-storage/cache-policy` with the same body to replace
the account policy. `max_cache_mb` accepts 1 through 4096 and
`cache_idle_days` accepts 1 through 90. Omitted limits are removed.
`DELETE /v1/sandbox-storage/cache-policy` disables both custom limits.
The normal entry cap, snapshot expiry and already requested deletions
remain in effect. Reads and previews require account-wide sandbox read
access. Policy changes require account-wide sandbox write access.

The cleanup planner removes idle entries and entries too large to fit,
then selects the least recently used eligible entries until the cache
fits. It compares exact bytes. Cache restores receive a 30-second grace
period. Active session and job inputs, retained definition and pipeline
pins and known artifacts are protected from cache eviction. A protected
cache can keep usage above the limit, reported as `cleanup.over_budget_mb`.
Normal snapshot expiration still applies. This policy does not delete
artifacts, direct source uploads, profiles or ordinary workspace snapshots.

Saving a policy makes it due for the next job maintenance pass. The
existing worker processes up to eight due accounts per pass and checks
each again after an hour. New cache publications also enforce the limits.
Only the snapshot sweeper deletes objects. Space becomes available after
that sweep. Use the preview again if the inventory has changed.

The Go client provides `GetSandboxStorageInsights`,
`PreviewSandboxStorageCleanup`, `PutSandboxCachePolicy` and
`DeleteSandboxCachePolicy`. Apply migration
`20261219195938130_sandbox_cache_policies.sql` and upgrade all apid
replicas before enabling custom policies so every restore records its lease.

#### Concurrency groups

A group is scoped to the account. Use a repository prefix to distinguish
unrelated branches. A second job in a busy group gets HTTP 409
`sandbox_job_group_busy` by default. With `cancel_in_progress`, admission
requests cancellation under the existing account lock, releases the lock
and waits up to 12 seconds for teardown. The previous job can be cancelled
even if the replacement later fails admission. A timeout returns 409 with
no replacement reserved. Retry the request with the same idempotency key
if the replacement is still wanted. Idempotent replays of admitted jobs
always return the original receipt. A dry run never cancels another job.

Set `concurrency.policy` to control how a busy group handles new submissions.
The default is `reject`. The existing `cancel_in_progress: true` also works
as `policy: "cancel_in_progress"`. The two waiting policies are opt-in.

```json
{
  "concurrency": {
    "group": "acme/api-pr-42",
    "policy": "latest_only",
    "queue_timeout_seconds": 600
  }
}
```

- `queue` admits one waiter at a time in ticket order after the previous
  job reaches a terminal state. Teardown retains ownership of the group.
- `latest_only` leaves the active job alone and keeps one waiting job.
  Replacing a waiter and admitting the new one share a transaction. If the
  replacement fails, the original waiter keeps its position. Its old key
  still retrieves its cancelled receipt after successful replacement.
- While waiters exist, submitting with a different policy returns 409.
  This prevents queue jumping or discarding FIFO work. Queue timeouts
  default to 300 seconds and accept 1 to 3,600 seconds.

Waiting jobs report `state: "queued"`, `phase: "waiting"` and a one-based
`queue.position` among waiters in their group, with a `queue.deadline`.
After waiting ends, the receipt carries `queue.ended_at` and a reason of
`released`, `superseded`, `cancelled`, `session_closed` or `timeout`.
Cancellation closes a held session immediately. A timeout fails the job
with `sandbox_job_queue_timeout` before any command starts.

The queued session counts against the plan's shared account queue cap.
The job worker and agentd both exclude held sessions from claims. The
cleanup worker checks for one eligible or expired waiter per pass, then
rechecks the group under the account admission lock. Waiting consumes no
VM or command time. The session retains its execution lifetime on release.
Queue position and timeout cleanup can lag a worker tick under load.

#### Conditions and retries

`if` accepts `success` (default), `failure` or `always`. The worker
remembers the first failed step's exit or signal through later commands.
At least one step must be eligible before a failure. Set `retries` from
zero to two on commands safe to repeat. A retry requires an observed
nonzero exit without a signal. The command runs again in the same working
directory with the same filesystem changes. Its own timeout is capped
by the remaining job budget on every attempt. The step receipt reports
`attempts` and total duration, and logs concatenate all attempts in order.
An ambiguous dispatch, cancellation, loss of the VM or exhaustion of the
shared budget stops execution, including `always` steps.

For commands with distinct exit codes for transient errors, select the
codes that are safe to retry. In this example, the test runner uses 75
and 100 for temporary failures.

```json
{
  "timeout_seconds": 120,
  "steps": [
    {
      "name": "test",
      "command": ["./scripts/test"],
      "retries": 2,
      "retry_on_exit_codes": [75, 100],
      "retry_backoff_seconds": 5,
      "retry_backoff": "exponential",
      "retry_min_runtime_seconds": 20,
      "retry_reserve_seconds": 15
    },
    {
      "name": "diagnostics",
      "command": ["./scripts/diagnostics"],
      "if": "failure"
    }
  ]
}
```

The first retry waits at least five seconds and the second waits at least
ten. With `retry_backoff: "fixed"` or an omitted mode, both waits use the
same base delay. Omit the delay and mode for the usual worker cadence.
An explicit mode requires a positive delay in whole seconds. Retry options
require `retries` greater than zero. An exit list must contain one or more
unique codes from 1 to 255. Omit the list to retry all confirmed nonzero
exits without a signal.

The wait releases the worker lease and keeps the same sandbox. The delay
counts toward the job timeout. If it leaves no time to run, the step fails
immediately with `retry_reason: "insufficient_time"` on that attempt.
Eligible failure handlers and cleanup steps can still use the remaining
time. Cancellation wakes a waiting job for teardown. Upgrade all workers
before enabling new retry options on a saved definition.

#### Leaving time for later steps

Both budget settings apply only to retries. Omit either field or set it
to zero to disable that check. The worker subtracts the backoff and
`retry_reserve_seconds` from the remaining job time, then applies the
step timeout. It schedules a retry only if the resulting limit is at
least `retry_min_runtime_seconds` and there is at least one millisecond
to run. The minimum must fit the step timeout and the job or plan limit
after the reserve.

With 40 seconds left in the example, the first retry can wait five seconds
and run for 20, leaving 15 for diagnostics. The worker checks again just
before dispatch. Even a small delay at that boundary skips the retry.
The reserve caps the guest command. Worker scheduling, result collection
and other steps still consume time, so diagnostics may have less than
15 seconds to finish.

The failed attempt records `retry_reason` as `retry_reserve` if the reserve
leaves no execution time, or `retry_min_runtime` if the available time
falls short of the minimum. A skip at dispatch retains `retry_at` and
adds `retry_skipped_at`. It keeps the failed exit and adds no attempt.

#### Inspecting individual attempts

`steps[].attempt_history` records one entry per dispatch checkpoint. Each
entry has a one-based `attempt`, state, timestamps, effective `timeout_ms`,
`duration_ms`, observed exit code or signal, and retained output ranges.
Attempt duration excludes backoff. The step's total duration includes
time between attempts. An omitted exit code means the worker did not
observe one.

`retry_at` is the earliest scheduled retry time. A later attempt entry
confirms that the worker reached its dispatch checkpoint. The reason
is `exit_code_matched` for a selected code or `nonzero_exit` for an
unfiltered retry. A filtered exit records `exit_code_not_selected`.
The last failed attempt records `retries_exhausted` when the policy
has no attempts left.

`stdout_offset` and `stderr_offset` in an attempt entry point into the
step's retained streams. `stdout_bytes`, `stderr_bytes` and `logs_truncated`
describe that attempt alone. For attempt-specific pagination use
`GET /v1/sandbox-jobs/{id}/logs?step=test&attempt=2` or the Go client's
`ReadSandboxJobAttemptLogs`. Each page returns offsets relative to the
attempt and `done` can be true while another attempt is pending. Older
jobs without individual receipts retain their original step logs. A
request for an unavailable attempt returns a validation error.

### Saved job definitions

Save the plan once with `PUT /v1/sandbox-job-definitions/ci`. Omit the
source so callers can use the same plan for different revisions of a
repository or for a workspace snapshot.

```json
{
  "timeout_seconds": 120,
  "steps": [
    {"name": "test", "command": ["./scripts/test"]},
    {"name": "report", "if": "always", "command": ["./scripts/write-report"]}
  ],
  "output_file": "report.json"
}
```

The response contains the name, immutable revision, spec and creation
time. Repeating the current spec returns its existing revision. A change
appends a revision unless the name requires a draft. Each account can
store 128 names with 256 revisions
per name. Names use 1–63 lowercase letters, digits or inner hyphens.
Store only non-sensitive arguments and references to credentials.
Readers with access to the definition can see its entire spec.

- `GET /v1/sandbox-job-definitions` lists active plans in `items` and
  newer staged revisions in `drafts` when present.
- `GET /v1/sandbox-job-definitions/ci?revision=2` reads a specific plan.
  Omit the query parameter for the active revision.
- `POST /v1/sandbox-job-definitions/ci/check` with
  `{"repository":"acme/api","ref":"main"}` checks admission without
  allocating a VM. The response identifies the selected revision.
- `POST /v1/sandbox-job-definitions/ci/run` accepts the same body and requires
  an `Idempotency-Key`. Include `"revision":2` to pin a checked plan.
  Pin the repository ref to a commit as well for reproducible source.
  Both endpoints accept `snapshot_id` instead of a repository checkout.
  The caller can only select the source and definition revision. Admission
  checks the account's current limits and credential access on every new run.
- `GET /v1/sandbox-jobs?definition=ci&revision=2` filters job history.
  Omit the revision for all executions of that definition. Retrying a run
  with the same key and same input recovers the original job even after
  the active revision changes. A rerun uses the original resolved plan.

The sandbox MCP toolset exposes `gregale_put_sandbox_job_definition`,
`gregale_list_sandbox_job_definitions`, `gregale_get_sandbox_job_definition`,
`gregale_check_sandbox_job_definition` and `gregale_run_sandbox_job_definition`.
Saving and running require writes to be enabled.

### Deleting a saved definition

Amendment 2026-12-21. The name and revision caps had no way out: a name, once
saved, could never be reused for something else or freed. `DELETE
/v1/sandbox-job-definitions/ci` (same scopes as saving) removes every
revision, staged draft and publication record and frees the name; it answers
204. It refuses:

- a protected definition (409 `sandbox_job_definition_protected`): remove
  the protection first, which needs an admin;
- a definition in use (409 `sandbox_job_definition_in_use`): an unfinished
  job runs it, or a stored workflow of the account names it in its draft or
  published definition. Finish the job and remove the workflow step first.

Finished jobs and workflow journals keep their own copy of the plan they
ran, so history reads stay intact. A rerun of such a job uses that copy. A
pipeline run prepared earlier pins revisions in its plan; resuming it after
the definition is deleted fails its stage, as for an expired snapshot.
The audit log records `sandbox.job_definition.deleted`. Saving the name
again starts at revision 1.

### Protecting a saved definition

Protection is optional and applies to one account and definition name.
Read `GET /v1/sandbox-job-definitions/ci/protection` with sandbox read
access. An unprotected plan returns `{"require_draft":false,"require_passing_gate":false}`.
An unknown name returns 404.

An account admin can replace the policy with
`PUT /v1/sandbox-job-definitions/ci/protection`. To require a draft
while allowing manual promotion, send `{"require_draft":true}`.
To also require a passing comparison, include at least one limit.

```json
{
  "require_draft": true,
  "require_passing_gate": true,
  "comparison_mode": "matched",
  "min_runs": 5,
  "max_runtime_growth_percent": 20,
  "max_compute_growth_percent": 15,
  "max_success_rate_drop_points": 5,
  "max_retry_rate_growth_points": 10
}
```

An identical save still returns the active revision. A changed plan
must go through [staging and promotion](#staging-and-promoting-a-definition).
For this policy, `{"revision":7,"expected_active_revision":6,"require_passing_gate":true}`
on `/promote` runs all four checks using fresh history. Omitted settings
inherit the policy. The policy defaults to strict comparison and five
runs. Callers can add checks, lower limits, raise the minimum or request
strict comparison when matched comparison is allowed. A direct change,
a manual promotion when a gate is required or a weaker setting returns
409 with `sandbox_job_definition_protected`. Insufficient evidence
blocks promotion. The service never starts trial jobs automatically.

The explicit `/rollback` operation remains available to sandbox writers
for previously active revisions. It rechecks the plan, records the
rollback and leaves protection in place. Only an account admin can remove
protection with `DELETE /v1/sandbox-job-definitions/ci/protection`.
Setting or removing a policy is audited and creates no plan revision.

The Go client provides `GetSandboxJobDefinitionProtection`,
`PutSandboxJobDefinitionProtection` and `DeleteSandboxJobDefinitionProtection`.
Apply `20261219195938150_sandbox_job_definition_protection.sql` before
deploying the API. During rollout the database rejects publication by
older replicas for protected names. Enable policies once all API replicas
support protected promotion and rollback.

### Previewing a promotion

Send `POST /v1/sandbox-job-definitions/ci/preview-promotion` with the
same body and permissions as [promotion](#staging-and-promoting-a-definition).
For a draft covered by the [policy above](#protecting-a-saved-definition),
omit the limits to use the saved settings.

```json
{
  "revision": 7,
  "expected_active_revision": 6,
  "require_passing_gate": true
}
```

Check `ready` even when the response is HTTP 200. For example, when
only three of the required five pairs are available, the response
includes these fields.

```json
{
  "ready": false,
  "protected": true,
  "preflight": "passed",
  "gate": "not_evaluated",
  "required_runs": 5,
  "comparable_pairs": 3,
  "blockers": ["insufficient_evidence"],
  "recommendations": [
    "Collect at least 2 more comparable pairs using the same inputs on both revisions."
  ]
}
```

The preview stops at the first blocking check. Policy conflicts, a
changed active revision and a candidate that is no longer a draft
leave `preflight` at `not_run`. A failed plan check returns `failed`
with `preflight_code`. The gate is `not_required` for an allowed
manual promotion and `not_run` if an earlier check prevented evaluation.
When the gate runs, `gate_report` includes the effective limits, measured
changes and reasons. Check for unmatched inputs before scheduling trials.
The minimum pair count alone cannot guarantee a passing comparison.

Invalid requests, missing definitions or revisions, authorization errors
and unavailable services keep their usual HTTP errors. The Go client
method is `PreviewSandboxJobDefinitionPromotion`. The preview starts no
jobs, publishes no changes and reserves no revision. An explicit
`/promote` request repeats every check against current data.

### Staging and promoting a definition

For unprotected names, `PUT` publishes immediately. To test a change without
changing the default, first create an active plan. Then send the same
plan format to `PUT /v1/sandbox-job-definitions/ci/draft`. Both staging
and promotion require the same write access as a save. Neither starts
a job. A draft for an unknown name returns 404.

For example, with revision 6 active, staging a plan returns revision 7
with `"draft": true`. Unpinned checks, jobs and new pipeline plans
continue to use 6. Pin `"revision": 7` on `/check` and `/run` to test
the draft. Use the same verified inputs as the active plan to produce
[comparable results](#comparing-saved-revisions). Each trial is a normal
job with the usual admission checks and costs.

To activate revision 7, send `POST /v1/sandbox-job-definitions/ci/promote`.

```json
{
  "revision": 7,
  "expected_active_revision": 6,
  "require_passing_gate": true,
  "comparison_mode": "matched",
  "min_runs": 5,
  "max_runtime_growth_percent": 20,
  "max_success_rate_drop_points": 5
}
```

Promotion rechecks the saved plan against current template, credential,
network and account limits. With `require_passing_gate` set to `true`,
provide at least one [regression limit](#evaluating-a-definition-regression-gate)
or inherit limits from a saved policy.
The server reads fresh history for the candidate and the expected active
revision. In this example, five draft jobs can qualify against twenty
active jobs if every draft job has a distinct match. Omit `comparison_mode`
for the policy default, which is strict unless configured otherwise.
Promotion always uses fail mode. Only `passed` permits gated activation.
A failed or unevaluated gate returns 409 with `sandbox_job_promotion_blocked`
and the report in `sandbox_job_definition_gate`. If manual promotion is allowed,
send `"require_passing_gate": false` and omit `comparison_mode`, `min_runs`
and all limits. Omitting the switch or supplying `baseline` or `mode` returns 400.

The store rechecks the active revision and policy version under the
account lock shared by saves, policy updates, promotions and rollbacks.
A stale expectation returns 409 with `sandbox_job_definition_conflict`.
Read the active plan and policy again before
retrying. A successful promotion returns the active definition with the
same revision, creation time and job history. Already admitted jobs,
retries and locked pipelines keep the revisions they resolved.

Each draft uses one of the 256 revision slots. Repeating the newest
pending draft's plan reuses that draft. Promotion uses no extra slot.
`latest_revision` includes drafts and `previous_active_revision` skips
unpublished revisions. A newer active plan supersedes older drafts.
They remain readable and runnable by number, but cannot be promoted or
used as rollback sources. Stage the plan again for a fresh review.

The Go methods are `PutSandboxJobDefinitionDraft` and
`PromoteSandboxJobDefinition`. Apply the draft migration before deploying
the updated API. Drafts stay separate from published history so older
readers keep selecting the active plan. During rollout a database trigger
rejects older writers that try to reuse a draft's number. Finish updating
all writers before enabling draft use. A database downgrade drops the
draft table. Preserve unpublished plans and drain any pinned draft work
before downgrading. Published revisions stay in the original table.

### Publication history

To see how `ci` became active, send
`GET /v1/sandbox-job-definitions/ci/history?limit=1` with sandbox read
access. The response lists published revisions newest first. For
example, a rollback from revision 7 to the plan from revision 5 could
produce this page.

```json
{
  "name": "ci",
  "items": [
    {
      "revision": 8,
      "previous_active_revision": 7,
      "method": "rollback",
      "published_at": "2026-12-15T21:07:00Z",
      "published_by": "account:11111111-1111-1111-1111-111111111111",
      "restored_from_revision": 5,
      "protection": {
        "require_draft": true,
        "require_passing_gate": true,
        "max_runtime_growth_percent": 20
      }
    }
  ],
  "next_before_revision": 8
}
```

Continue with `?before_revision=8` to see older publications. The cursor
is exclusive and stays valid across new publications. The default page
size is 20, with `limit` from 1 to 50. The final page omits
`next_before_revision`. Unknown definitions return 404.

- `save` records the first publication or a changed direct save.
- `promotion` records when a draft became active. Its original creation
  time remains on the definition. For gated promotions, `gate` captures
  the effective limits, measurements, verdict and contributing job IDs
  in `gate.matching.pairs` for both strict and matched comparisons.
- `rollback` records the revision copied in `restored_from_revision`.
  An explicit rollback can retain a required gate policy without
  evaluating a gate.

`published_by` identifies the authenticated account or API key by ID.
Internal writes without a caller are labeled `system`. `protection`
captures the policy at publication, including an unprotected state.
Changing that policy or expiring the underlying job records leaves the
saved evidence intact. The response excludes job commands, credential
values and source contents.

The history write and publication commit together. Staging, previews,
policy edits, identical saves and failed attempts create no publication.
The Go client provides `GetSandboxJobDefinitionHistory` and
`GetSandboxJobDefinitionHistoryWithOptions`.

Apply `20261219195938160_sandbox_job_definition_publications.sql` before
updating the API. Revisions published before this feature or by older
replicas appear as `legacy`. They retain their revision relationships
but omit unknown publisher, time, policy and gate details. Downgrading
the migration removes recorded publication details and keeps the plans.

### Comparing saved revisions

Use `GET /v1/sandbox-job-definitions/ci/compare?revision=5&baseline=4`
to see what changed between two saved plans and how their retained jobs
performed. The same report is available through
`CompareSandboxJobRevisions(ctx, "ci", 5, 4)` and the read-only MCP tool
`gregale_compare_sandbox_job_revisions`. It requires the definition read
grant. No jobs run and no archives are opened.

Omit `revision` for the active revision and `baseline` for the most
recent published revision before the target. In Go, zero omits a selector.
Both revisions must exist under the same account and name. Duplicate,
out-of-range or identical selectors return 400. Revision 1 needs an
explicit, different baseline. A missing revision returns 404.

`current` and `baseline` each include configured RAM, Docker and the
job timeout, plus measurements from up to 20 unexpired terminal receipts.
Zero RAM or timeout in the configuration means the plan default. `delta`
subtracts the baseline from the current value. A `success_rate` delta
of 0.15 means an increase of 15 percentage points.

- `jobs` includes cancellations. Rates exclude them. Success requires a
  successful job and its configured quality checks. `retry_rate` counts
  each job with a step retry or infrastructure retry once.
- `median_command_ms` uses completed command phases, including retry waits.
  `mean_compute_mb_seconds` averages admitted RAM times command duration
  per measured job. These measurements exclude provisioning and teardown.
  Check `timed_jobs` and `compute_jobs` for coverage. A metric without
  observations is omitted, along with its delta.
- `changed_fields` lists changed top-level settings. `steps` matches by
  name in current order, followed by removals. Each added, modified or
  removed step shows the available timeout, retry policy, condition and
  one-based position. Inserting another step leaves the relative order of
  existing steps unchanged. The report omits command arguments, secret
  references, logs and output values.
- `failure_changes` compares [failure groups](#recurring-failures) before
  limiting the response to the 50 most frequent differences. A `new` or
  `resolved` failure requires a recorded pass on the opposite side for
  the step, test or job. Without it the result is `only_current` or
  `only_baseline`. Check `omitted_failure_changes` for additional groups.
  Test names are untrusted report data.

`comparable_pairs` matches jobs one-to-one on verified source commit or
snapshot, template build, Docker, admitted RAM and network. Jobs with
extra inputs, secret bindings or unverifiable source or execution context
cannot form a pair. Metrics always describe the full windows. With fewer
than five non-cancelled jobs on either side or missing measurements,
`confidence` is `insufficient`. When both windows contain jobs and some
cannot be matched, `incomparable` takes precedence. Check `reasons` before
interpreting deltas. Even `sufficient` evidence describes an observed
difference and cannot establish its cause.

### Evaluating a definition regression gate

Send `POST /v1/sandbox-job-definitions/ci/evaluate-gate` with at least
one limit. This read-only operation uses the same grant, retained jobs
and workload matching as [revision comparison](#comparing-saved-revisions).
It starts no jobs and saves no policy. The Go method is
`EvaluateSandboxJobDefinitionGate` and the MCP tool is
`gregale_evaluate_sandbox_job_definition_gate`.

```json
{
  "revision": 6,
  "baseline": 5,
  "min_runs": 5,
  "max_runtime_growth_percent": 20,
  "max_compute_growth_percent": 15,
  "max_success_rate_drop_points": 5,
  "max_retry_rate_growth_points": 10
}
```

Omit `revision` to evaluate the active plan and `baseline` to compare
against its published predecessor. Each side must have at least `min_runs`
non-cancelled jobs (default 5, range 1 to 20). The gate reads the newest
20 retained terminal jobs per side. Choose how to compare these histories
with `comparison_mode` on either the gate or a gated promotion.

- `strict` (default) requires every non-cancelled job on both sides to
  match exactly once. Both summaries describe the complete windows.
- `matched` pairs every non-cancelled target job with the newest unused
  comparable baseline job. It processes target jobs newest first using
  the [same workload criteria](#comparing-saved-revisions). Surplus
  baseline jobs have no effect on any metric or rollback suggestion.
  Outcomes and timing measurements never break ties. A missing measurement
  on a selected job cannot be replaced with an older observation.

For example, send `{"revision":7,"baseline":6,"comparison_mode":"matched","max_runtime_growth_percent":20}`
to evaluate a draft with five jobs against an active revision with twenty.
If all five match, `comparable_pairs` is 5, `baseline.jobs` is 5 and
`matching.pairs` links each `current_job_id` to its `baseline_job_id`.
The other fifteen non-cancelled baseline IDs appear in `matching.excluded_baseline`.
`current` still describes the entire target window. An unverified or
unpaired target job appears in `matching.unmatched_current` and blocks
evaluation even when other pairs meet `min_runs`. Cancellations appear
separately in `matching.cancelled_current` and `matching.cancelled_baseline`.
Empty ID lists are omitted. Ordinary revision comparisons still use the
complete windows.

The gate reports `not_evaluated` with `no_baseline` for a first revision without an
explicit baseline, `too_few_runs` for insufficient history, or
`incomparable_work` for an unmatched workload. An explicitly requested
revision that does not exist returns 404.

The gate checks only the supplied limits. Use whole numbers from 0 to
10,000 for percent growth in median command time or mean compute per
job, and 0 to 100 for rate changes in percentage points. A success rate
falling from 95% to 90% is a drop of 5 points. Equality passes, so a
zero limit allows no deterioration. Each entry in `checks` identifies
the metric, unit, limit, outcome and reason. A positive `observed` value
means a regression. Skipped checks omit `observed`.

Read `outcome` even when the response is HTTP 200. Any exceeded limit
produces `failed` by default (`mode: "fail"`) or `warning` in `"warn"`
mode. A runtime or compute check with incomplete data or a zero baseline
reports `missing_measurement` or `zero_baseline`. If no limit was
exceeded and any check was skipped, the result is `not_evaluated`.
Only a complete set of passing checks yields `passed`.

On a breach, `suggested_rollback` may contain the request body for
[explicit rollback](#rolling-back-a-saved-definition). The evaluated
revision must be active with room to append another revision, and the
baseline must be previously active with at least one successful job. Review
the plan before applying it. The gate never invokes rollback.

### Rolling back a saved definition

After comparing revisions, restore an earlier plan with
`POST /v1/sandbox-job-definitions/ci/rollback`. Send the source revision
and the active revision you reviewed.

```json
{
  "revision": 3,
  "expected_current_revision": 5
}
```

If revision 5 is still active and there are no newer drafts, this appends
revision 6 with revision 3's plan. With drafts, rollback takes the next
unused number. The response and later definition reads include
`"restored_from_revision": 3` alongside `revision` and `spec`. A rollback
of a rollback records its immediate source. Each explicit rollback uses
one of the 256 revision slots, even for identical plans. Ordinary saves
still deduplicate the current plan.

The operation requires the same write access as saving a definition.
Both numbers are required and the source must have been active before
the expected revision. The endpoint accepts no plan overrides. Preflight checks the
saved plan against current limits, template availability, network policy
and secret access without starting a sandbox or opening a checkout.
It restores references, so future jobs resolve current credentials and
template builds and recheck admission with their actual source.

The store checks the active revision again under the same lock as a
normal save. A concurrent activation or a repeated request after success returns
409 with `sandbox_job_definition_conflict`. Read the active revision
before retrying. If a response was lost, check the active revision
and its `restored_from_revision`. A missing definition or revision returns
404. The existing revision limit returns 409 with `sandbox_job_definition_limit`.

New unpinned runs use the restored plan. Running jobs, pinned revisions
and existing execution history keep their original plans. The Go client
method is `RollbackSandboxJobDefinition`. The write-enabled MCP tool is
`gregale_rollback_sandbox_job_definition`.

### Structured results and resource usage

An optional `output_file` on a saved or inline job names a path relative
to the source directory. After the last command finishes, the worker reads
at most 16 KiB of JSON before teardown, including on a nonzero exit.
Write a nonempty object such as `{"passed":24,"failed":1,"coverage":83.5}`.
Use up to 64 distinct keys of 1–64 ASCII letters, digits, dots, underscores
or hyphens. Values can be strings, finite numbers or booleans. Numbers
are limited to 1,024 bytes and three exponent digits for JSONB storage.

Read `outputs` with `GET /v1/sandbox-jobs/{id}`. History omits these values.
Treat them as untrusted guest data visible to job readers. Jobs using
secret references cannot opt in. Missing or unreadable files, invalid JSON
and oversized results set `output_error` to `unavailable`, `invalid` or
`too_large` respectively and preserve the command outcome.

Completed jobs with a recorded timeline expose `usage.provisioning_ms`
and `usage.command_ms`. Both measure elapsed phase time, including worker
overhead. When session measurements are available, `usage.memory` reports
peak private memory, integrated private MB-ms, measured, paused and frozen
time, sample counts, cold boot and whether the reading was final. The
measurement covers the whole VM session. Missing samples do not imply
zero memory consumption.

### Quality gates

Use `assertions` with `output_file` to check up to 32 output values in
inline jobs or saved plans. For example, let the test process write
`{"coverage":81.5,"failed_tests":0}` and submit the following settings.

```json
{
  "output_file": "report.json",
  "assertions": [
    {"field": "coverage", "operator": "gte", "value": 80},
    {"field": "failed_tests", "operator": "eq", "value": 0}
  ]
}
```

Use `eq` or `ne` for numbers, strings and booleans. Numeric fields also
support `gt`, `gte`, `lt` and `lte`. Numeric comparisons preserve decimal
precision. Missing keys, mismatched types and output collection errors fail
their assertions. The optional `quality` receipt includes `passed`, `checked`
and failures with a zero-based index, field, operator and reason. It omits
the values. Execution state and exit code remain independent. A consumer
requiring both should check for `state == "succeeded"` and
`quality.passed == true`. There is no verdict if output collection was
never reached.

### JUnit test gates and quarantine

Save a definition with `junit_file` and `test_gate` to evaluate a test
report after the commands finish. For example, send this body to
`PUT /v1/sandbox-job-definitions/checkout-tests`.

```json
{
  "steps": [{"name": "test", "command": ["./run-tests", "--junit", "reports/junit.xml"]}],
  "junit_file": "reports/junit.xml",
  "test_gate": {
    "mode": "fail",
    "max_failures": 0,
    "max_errors": 0,
    "min_tests": 10,
    "require_report": true,
    "quarantine": [
      {
        "suite": "payments",
        "class": "CheckoutTests",
        "name": "testConcurrentCheckout",
        "reason": "Intermittent timing failure",
        "expires_at": "2026-12-21T00:00:00Z"
      }
    ]
  }
}
```

Use `warn` to record violations while allowing the workflow to continue.
Use `fail` to set `quality.passed` to false and block the workflow on a
violation. Either mode preserves command state, exit code, output assertions
and archive policy. A failing command still fails the stage, even when
every failed test is quarantined. If you want the gate to decide test
failures, configure the runner to report them in XML and reserve a nonzero
exit for execution errors.

- Set at least one threshold or `require_report: true`. Omitted thresholds
  are disabled. Both maxima are inclusive, from 0 to 5,000. `min_tests`
  accepts 1 to 5,000 and counts passed, failed and errored cases, including
  quarantined cases. Skipped cases do not count.
- An unavailable, malformed or oversized report triggers `require_report`
  when enabled. Otherwise the gate records `not_evaluated`. Set `min_tests`
  as well to catch an empty but valid report. The worker checks every case
  in a parsed report before applying the smaller history limits.
- Each of up to 16 exceptions requires an exact, case-sensitive match on
  suite, class and test name. Omitted suite and class match empty values.
  Duplicate, unnamed or clipped identities cannot receive exceptions.
  Each identity field and the required reason can use up to 256 bytes.
  The exception stops applying at its RFC 3339 `expires_at` time, evaluated
  when the worker reads the report. Changing the policy creates a new
  definition revision. No exception renews automatically.

Preflight returns the configured policy. The job and workflow receipts
include `quality.test_gate` with the report status, evaluation time, outcome,
violated setting names, raw and effective counts, and applied exceptions.
Only the effective failure and error counts exclude quarantined tests.
Reliability totals appear in `junit.test_gate`. Flaky test comparisons
keep the original outcomes. A new workflow cannot reuse a result that
applied a now-expired exception. Existing receipts retain their verdict.
Upgrade all workers before enabling gates. A workflow missing its required
verdict stops with `sandbox_quality_unavailable`.

### Simulating a JUnit test gate

Send `POST /v1/sandbox-job-definitions/checkout-tests/simulate-test-gate`
with a complete proposed gate. The request uses sandbox read access.
For example, this policy tests revision 2 without any exceptions.

```json
{
  "revision": 2,
  "window": 20,
  "mode": "fail",
  "max_failures": 0,
  "max_errors": 0,
  "min_tests": 10,
  "require_report": true
}
```

Omit `revision` for the active revision. It must declare `junit_file`.
The window covers the newest 1 to 20 retained completed jobs of that
revision, defaulting to 20. Cancelled jobs do not consume a slot. The
simulation reads stored evidence only. It starts no jobs, reads no
archives and leaves the saved definition and original verdicts intact.

The response counts `passed`, `would_block`, `would_warn` and `inconclusive`.
The first three add up to `evaluated`. Each entry in `jobs` includes
`job_id`, `job_path`, the actual execution `state`, the proposed gate
`outcome` and any violated settings. A passing simulation only describes
the JUnit gate. A failed command or output assertion still fails its stage.

Include `quarantine` in the proposal to test specific exceptions. All
jobs use the same current `evaluated_at` time. The `quarantine_dependent`
count includes passes that would violate a threshold after the proposed
exceptions expire. Those jobs include `impact_at` and `expiry_violations`
for the first expiry that would change the outcome. This accounts for
limits that can tolerate some failures and exceptions expiring together.

The worker stores full report totals and distinguishes failures from
errors in the bounded inventory, even without a saved gate. Older receipts
can supply raw totals through a recorded gate. Missing evidence, ambiguous
failure types and omitted identities that prevent replay produce an
inconclusive result with a reason. A recorded unavailable, invalid or
oversized report violates `require_report` when enabled. Without that
requirement the result is inconclusive.

### Reviewing quarantine

`GET /v1/sandbox-job-definitions/checkout-tests/reliability?revision=2`
returns `junit.quarantine` for the **saved** policy. Each entry includes
its reason, expiry, status, passes, failures (including errors), most
recent failed job ID and separate `suppressed_failures` and
`suppressed_errors` counts from the original gate receipts. These counts
remain visible after expiry. The status becomes `expiring_soon` with seven
days or less remaining and `expired` at the expiry time.

`recent_passes` counts consecutive passes from the newest non-cancelled
job back. A missing, skipped or ambiguous case or a run without reliable
source and runtime evidence interrupts the streak. After three passes,
an unexpired exception gets `recommend_removal: true`. Review the
suggestion by simulating the policy without that exception. Save a
new definition revision to remove it. Suggestions never edit a rule.

### Performance insights

`GET /v1/sandbox-jobs/{id}/insights` and the read-only MCP tool
`gregale_get_sandbox_job_insights` compare a completed saved run with a
window of up to 20 earlier successes of that definition revision. Only
runs completed by the target's creation time with the same repository,
admitted RAM, template build, Docker setting and network policy count. Snapshot inputs
can differ. The result uses retained job receipts only.

Command time, per-step duration and peak private memory include a sample
count and historical median. A regression requires at least three comparable
samples, a 20% increase and an absolute increase of at least 1,000 ms or
32 MB. Only successful steps contribute durations. Whole-job comparisons
require successful execution. Memory requires a final reading with complete
sample coverage. A missing verdict means there is insufficient evidence.
Steps also report how many prior runs succeeded after retrying. Cache
counts cover hits, misses and unavailable paths across comparable runs.

The optional `recommendations` object suggests changes to the next definition
revision. A successful target with a passing quality verdict, if configured,
needs at least five earlier comparable observations per suggested setting.
The calculation includes the target in the maximum and adds 25% headroom.

- `ram_mb` rounds peak private memory up to a 512 MB increment and respects
  the Docker minimum. Only complete, final samples qualify. The estimate
  `estimated_reserved_mb_ms_saved` multiplies the proposed RAM reduction
  by median historical command milliseconds. This measures reserved memory
  during a typical command phase. It does not predict a bill.
- `timeout_seconds` rounds command time up to whole seconds with a ten-second
  minimum and respects the largest explicit step timeout.
- `unused_cache_paths` lists paths missed on this run and at least five
  previous runs with no hits in the comparison window. Unavailable reads
  do not count as misses.

Only reductions are suggested. Review the source mix and try a new revision
before adopting smaller limits. The service never applies recommendations.

### Job reliability and flaky tests

Use `GET /v1/sandbox-job-definitions/ci/reliability?revision=2`,
`GetSandboxJobReliability(ctx, "ci", 2)` in Go, or the read-only MCP tool
`gregale_get_sandbox_job_reliability`. Omit the revision (zero in Go)
for the active revision. The request needs the same read access as
the definition. It reads up to 20 unexpired terminal jobs for this account
and revision, newest by submission time. It does not request artifacts,
start a sandbox or schedule retries.

The unit is a job receipt. An infrastructure retry creates a new job.
`jobs` includes cancellations. Both rates divide by `jobs - cancelled`
and are omitted when that denominator is zero. A value of 0.8 means 80%.

- `first_attempt_success_rate` counts successful jobs that passed their
  configured quality checks without a step retry or infrastructure retry.
- `eventual_success_rate` includes successful jobs that needed retries.
  `steps` shows how often each step ran, retried, recovered or failed.
  Skipped steps do not count as executions.
- `failures` separates command, quality, infrastructure, setup, report
  and unknown failures. `infrastructure_retries` counts replacement jobs.
- `failed_attempt_compute_mb_ms` sums admitted RAM in MB multiplied by the
  measured milliseconds from dispatch to an observed failed exit or
  signal, including failed attempts that later recovered. It excludes
  time between attempts and is a measure of reserved resources. Older
  receipts may only have a combined step duration. In that case the
  response increments `unmeasured_failed_attempts` instead of estimating
  the failed portion.

To collect test evidence on future jobs, save a definition with a
`junit_file` relative to the source directory. For example, a project
with a test command that writes JUnit XML can use this request body.

```json
{
  "steps": [{"name": "test", "command": ["./run-tests", "--junit", "reports/junit.xml"]}],
  "junit_file": "reports/junit.xml"
}
```

The worker reads one final report after the commands, including after
a command failure. The XML limit is 1 MiB. The receipt stores up to 512
case identities and outcomes within a 64 KiB inventory budget. It never
stores failure text or raw XML in this summary. Use a separate file from
`output_file`. Jobs with secret references cannot collect JUnit results.
Without a [test gate](#junit-test-gates-and-quarantine), report collection
only supplies evidence for reliability analysis.

`junit.flaky_tests` flags a case when at least one job passed it and
another failed or errored on the same repository and commit, or the same
source snapshot digest. Admitted RAM, effective network and template build
must match. Workspace edits, previous-stage output inputs, unresolved
sources and infrastructure failures provide no test evidence. A case
matches by suite, class and name. Skipped, ambiguous and clipped identities
are omitted. `omitted_cases` includes cases outside the inventory budget.
Missing reports are never passes. The result ranks up to 50 matches by
failures, then passes, with the most recent job ID for each outcome.
Mixed outcomes warrant investigation. Changes in external services or
dependencies can also cause them.

Upgrade all apid workers before setting `junit_file`. Existing retained
jobs contribute to the reliability metrics. Test evidence starts with
the new definition revision and does not backfill historic archives.

### Recurring failures

Read `failure_groups` in `GET /v1/sandbox-job-definitions/ci/reliability?revision=2`,
the Go client's `GetSandboxJobReliability` result or the read-only MCP
reliability tool. Groups use the same window of up to 20 retained jobs of
one account and saved revision. Cancelled jobs are ignored. No logs,
failure messages, command arguments or output values enter a fingerprint.

Each `fingerprint` is a versioned SHA-256 digest of the structured fields
that identify the group. The response includes those fields so you can
interpret the digest.

- A command group identifies the step (omitted for a single command),
  phase, failure code, nonzero exit and signal where available.
- Infrastructure, setup, report and other recorded job failures use the
  outcome category, failure phase and code. An interruption during a
  recorded attempt also identifies the step.
- A `junit` group identifies a case by suite, class and test name.
  Failures and errors for the same identity count together. Quarantined
  failures still count, even when the gate passed. Treat names as
  untrusted report data. These groups span source changes in the
  revision. The separate flaky test report requires comparable inputs.

An `isolated` group affected one job. A `recurring` group affected at
least two. It is marked `intermittent` when there is a retry recovery
or a later pass and the current streak is shorter than two. The pass
must be for the same step or test, or a successful job for a job-level
failure. Matching fingerprints can have different underlying causes.

`consecutive_failures` counts an unbroken streak starting at the newest
non-cancelled job. A missing or skipped observation breaks the streak
without supplying evidence of a pass. Only the last failed attempt of
a step that ultimately failed can extend a command streak.

For example, a step that exits 7 twice and then succeeds contributes one
affected job, two `failed_attempts`, one recovery and no current
failure to the exit-7 group. `retry_recoveries` counts recovered jobs.
`failed_compute_mb_seconds` includes measured failed attempts multiplied
by admitted RAM. It excludes retry waits and successful attempts. A
legacy step with several attempts can supply its final exit, but its
combined duration cannot be assigned to that exit. Check
`unmeasured_attempts` for gaps. Compute is omitted when none is measured.

Follow `jobs[].job_path` to inspect affected receipts, newest first.
A job can appear in several groups, so their counts do not sum to job
failures. The response returns up to 50 groups ranked by affected jobs,
then current streak, most recent occurrence and fingerprint.
`omitted_failure_groups` reports any remaining groups.

### Retry effectiveness and policy simulation

Read `steps` in the [reliability report](#job-reliability-and-flaky-tests)
to decide which retry policy to try. For each step, `recovery_rate` is the
fraction of retried jobs in which that step eventually passed. It is absent
if the step never retried. A subsequent step can still fail the job.

- `retry_exit_codes` groups retries by the exit code that triggered them.
  A job that exits 7 twice and then passes contributes two retries, one
  retried job and one recovery to code 7. A job can appear under several
  codes. `ineffective_retries` counts additional attempts that failed,
  even if a later attempt succeeded.
- `retry_compute_mb_seconds` sums the duration of additional attempts
  multiplied by admitted RAM. `retry_backoff_ms` totals the scheduled
  delays before those attempts. `retry_wait_ms` measures the actual gaps
  between attempts, including worker scheduling time.
- `recommended_retries` gives the smallest cap that preserves every
  observed recovery. It appears only when at least five jobs used the
  first retry the cap would remove. Zero suggests disabling retries.
  A code marked `review_exclusion` triggered retries in at least five
  jobs without a recovery. Both suggestions require complete measurements.
  `unmeasured_retries` counts extra attempts with incomplete history or
  missing RAM. Older receipts still contribute to the overall step counts.

To try a complete replacement policy for one step, send
`POST /v1/sandbox-job-definitions/ci/simulate-retries` with a JSON body.

```json
{
  "revision": 2,
  "window": 20,
  "step": "test",
  "retries": 1,
  "retry_on_exit_codes": [75],
  "retry_backoff_seconds": 5,
  "retry_backoff": "fixed",
  "retry_min_runtime_seconds": 20,
  "retry_reserve_seconds": 15
}
```

The example allows one retry after exit 75 with a five-second delay,
at least 20 seconds to run and 15 seconds reserved for later steps.
Omitted options take their usual defaults, including an immediate retry
for any confirmed nonzero exit when no filter or delay is supplied.
Use `{"step":"test","retries":0}` to disable retries in the simulation.
The Go method is `SimulateSandboxJobRetries`. The MCP tool
`gregale_simulate_sandbox_job_retries` also takes `name`. All require
definition read access. They start no jobs and leave the definition intact.

The simulator reads the newest 1–20 retained successful or failed jobs
(default 20) of the specified revision, or the active revision if omitted.
It replays decisions up to the first change using the recorded job timeout.
Each result links to the original job.

- `unchanged` means the policy would run the same attempts with the
  same observed outcomes.
  `retries_avoided` means the step would have stopped earlier and still
  failed. `lost_recovery` means it would have stopped before a success.
- `avoided_retries`, `saved_compute_mb_seconds` and `saved_backoff_ms`
  include the attempts removed by **lost recoveries**. Check
  `lost_recoveries` alongside those totals. They cover this step alone
  and exclude changes to subsequent steps, scheduling and billing.
- `skipped_at_dispatch` means the budget fit at scheduling time but
  fell short by the recorded dispatch. The elapsed backoff is excluded
  from `saved_backoff_ms`.
- `capped_retries` counts recorded retries whose timeout would shrink.
  If a changed cap could have affected a command's exit, the result is
  `inconclusive` with reason `retry_timeout_changed` and no estimated
  savings. The simulator keeps the saved step timeout.
- A different dispatch time, an extra attempt or insufficient evidence
  makes the result `inconclusive`. A skipped or unreached step is `not_run`.
  Neither contributes to `evaluated` or savings.

### Step timeout recommendations and simulation

Use `GET /v1/sandbox-job-definitions/ci/reliability?revision=2&headroom_percent=25`.
Each step's `timeout` section measures individual attempts in the retained
window. `configured_seconds` is the saved step cap. Zero means each attempt
inherits the remaining shared job budget.

- `median_ms`, `p95_ms` (nearest rank) and `max_ms` include successful and
  failed attempts with complete records. The elapsed time includes worker
  dispatch and polling. It excludes the gap between attempts.
- `peak_utilization` is the highest ratio of elapsed time to the timeout
  actually sent to the sandbox. Earlier steps and backoff can reduce that
  timeout. `near_limit_attempts` and `near_limit_rate` count attempts at
  or above 90% of their dispatch budget and give their share of measured
  attempts. A late poll can produce a ratio above one. It cannot prove
  the command timed out.
- `confidence` is `insufficient` until the step succeeds in five distinct
  jobs. Missing attempt evidence or a signal also withholds advice. See
  `reason`, `successful_jobs` and `unmeasured_jobs`. Skipped steps and
  cancellations do not contribute.
- `recommended_timeout_seconds` adds `headroom_percent` (0–100, default 25)
  to the longest measured attempt, rounds up to seconds and keeps at least
  ten seconds. The cap must exceed the observed maximum, even with zero
  headroom. Suggestions only reduce limits. `no_reduction` means the
  proposed cap would be at least as large as an applicable limit.

For example, a longest attempt of 12 seconds with 25% headroom suggests
15 seconds if the current cap and job budget are larger. Test that proposal
with `POST /v1/sandbox-job-definitions/ci/simulate-timeouts`.

```json
{"revision": 2, "step": "test", "timeout_seconds": 15, "window": 20}
```

Supply one step and a whole-second cap within its job and plan limits,
or zero to remove the step cap. The simulator selects the active revision
when omitted and the newest 1–20 retained completed jobs (default 20).
It excludes cancellations before applying the window. Each job links to
its receipt. The simulation needs definition read access, starts no work
and leaves saved settings unchanged.

- `at_risk` identifies the first observed attempt that reached or exceeded
  a newly reduced limit in each job. `successes_at_risk` counts jobs where
  the step eventually passed. `recoveries_at_risk` is the subset that
  needed a retry. These are possible interruptions. The worker cannot
  predict how the command or later attempts would respond.
- `unchanged` means the effective limits stayed the same or the observed
  attempts finished within both limits. Lifting a step cap still respects
  the time remaining at that dispatch.
- `inconclusive` covers missing evidence, signals under a changed limit and
  attempts that reached a limit now being extended. `not_run` means the
  step was skipped or never reached. Both are excluded from `evaluated`.

The Go client provides `GetSandboxJobReliabilityWithOptions` and
`SimulateSandboxJobTimeouts`. The existing `GetSandboxJobReliability`
method uses the default headroom.

### Sequential sandbox workflows

An app workflow can run a chain of up to 16 saved definitions. Each stage
after the first must depend on its immediate predecessor. This keeps each
run to one active sandbox, including cleanup. Use the workflow's existing
concurrency controls to limit independent runs. A stage can pin a revision.
Omitting it selects the active revision when the whole run is prepared.

```yaml
name: ci
steps:
  - name: test
    sandbox: {definition: run-tests, revision: 3}
  - name: build
    depends_on: [test]
    sandbox: {definition: production-build}
  - name: verify
    depends_on: [build]
    sandbox: {definition: smoke-test}
```

Grant a specific app access by including a `workflow` binding when saving
each definition. For example, `run-tests` and `production-build` can each
use a binding like the following, with the app's actual UUID and a pinned
commit for reproducible builds.

```json
{"app_id":"d130714c-5a4b-491b-9efc-1261d832ae71","repository":"acme/api","ref":"main"}
```

The binding can use `snapshot_id` in place of a checkout. To verify a
build artifact, save `production-build` with `"artifacts":["dist"]` and an
`output_file`, then save `smoke-test` with a plan like this.

```json
{
  "workflow": {
    "app_id": "d130714c-5a4b-491b-9efc-1261d832ae71",
    "artifact": "dist",
    "previous_outputs": true
  },
  "command": ["./smoke-test", ".gregale-inputs.json"],
  "ram_mb": 1024,
  "timeout_seconds": 60
}
```

The selected directory becomes the next workspace root. With
`previous_outputs` enabled the worker writes the preceding stage's JSON
object to `.gregale-inputs.json` before the first command. Reserve that
filename and treat its values as untrusted data. Missing required inputs
fail the stage. Only the previous successful stage in this run can provide
inputs. Plan for snapshot expiry when resuming long after a failure.
Bindings disallow job secrets and tenant-scoped runs. The workflow journal
retains job IDs, revisions, artifact receipts, outputs and quality verdicts.
Keep outputs appropriate for workflow readers.

A failed command, missing required verdict or failed quality gate stops the
chain. The workflow wait defaults to 90 minutes and covers admission, queueing,
execution and teardown. Set `timeout` on the workflow step to adjust it
within plan limits. For an eligible failed run, use
`POST /v1/workflows/runs/{id}/resume` with `{"expected_resume_count":0}`
on the first resume. Completed stages stay intact. Resuming creates a new
job for the failed stage and waits for earlier attempts to close. Choose
commands safe to repeat. Cancellation requests teardown and suppresses
the next stage.

### Pipeline preflight and execution locking

Use `POST /v1/sandbox-pipelines/check`, the Go client's
`CheckSandboxPipeline` or `gregale_check_sandbox_pipeline` to inspect a
plan without creating a workflow run, opening a checkout or allocating a VM.
The endpoint uses the same account-wide access as job checks.

```json
{
  "app_id": "d130714c-5a4b-491b-9efc-1261d832ae71",
  "workflow": {
    "name": "ci",
    "steps": [
      {
        "name": "test",
        "sandbox": {"definition": "run-tests", "revision": 3},
        "changes": {"include": ["backend/**", "go.mod", "go.sum"], "exclude": ["backend/docs/**"]}
      },
      {"name": "build", "depends_on": ["test"], "sandbox": {"definition": "production-build"}},
      {"name": "verify", "depends_on": ["build"], "sandbox": {"definition": "smoke-test"}}
    ]
  }
}
```

The response includes resolved stages, source commits, definition revisions,
snapshot IDs, template builds and run or skip decisions. `peak_ram_mb` is
the largest active stage. `max_command_seconds` sums command budgets and
`max_wait_seconds` sums workflow wait limits, including queue and teardown.
`max_storage_bytes` sums the configured archive and cache upload ceilings
before the account's `storage_quota_bytes` applies. These are upper bounds
for one pass, excluding filtered stages. Existing usage, variable output
sizes and future capacity remain unknown. A successful check reserves no
resources and makes no guarantee about a later submission.

At the first handoff the worker checks the entire saved workflow again,
including the app grant on every definition, repository access, snapshot
availability, template readiness, plan limits and the declared artifact and
output dependencies. A missing declaration blocks the run before provisioning.
The actual files and outputs must still exist when the consumer starts.
Use a branch, the default branch or a full lowercase commit SHA in workflow
bindings. Resolve tags to a commit SHA before saving. Branch lookup uses
GitHub metadata. A supplied SHA is checked against the fetched archive when
the job checks out its source.

The first successful preparation persists an immutable plan for that run.
Every stage and manual resume reuses the same revisions, commit SHAs,
snapshot checksums, template builds and filter decisions. Admission still
checks current permissions, quotas and source availability. If a pinned
input expires, start a new run to select new inputs. Removing a workflow
run also removes its plan.

### Change-aware execution

On a repository-backed stage, `changes` gates that stage and its dependent
chain. Put it on the first stage to skip the entire pipeline. A path must
match at least one `include` pattern if supplied and no `exclude` pattern.
Use `**` as a whole directory component to match zero or more components.
`*` and `?` match within one component. Each list accepts up to 16 distinct
patterns of at most 256 bytes. Both paths of a rename are considered.

The baseline is the last fully successful, unskipped run of this app's
named workflow. The workflow, revisions, builds and source identities must
still match. An unchanged commit or a complete comparison with no relevant
paths can skip work. A missing baseline, independent source change,
divergent history, invalid or truncated comparison or unavailable comparison
service causes execution. An inaccessible source fails the preflight.

The filtered step's journal output includes `decision.reason`
(`paths_filtered` or `unchanged_commit`), both commits and the compared
file count when available. Its workflow route is marked skipped. Followers
receive `dependency_skipped`. A filtered run never advances the baseline.

### Pipeline compute budgets

Add an optional `budget` at the workflow root. The same fields work in the
`workflow` object sent to `POST /v1/sandbox-pipelines/check`.

```yaml
name: ci
budget:
  max_ram_mb: 2048
  max_compute_mb_seconds: 614400
  max_duration_seconds: 600
  max_artifact_mb: 256
steps:
  - name: test
    sandbox: {definition: run-tests, revision: 3}
    changes: {include: ["backend/**", "go.mod", "go.sum"]}
  - name: build
    depends_on: [test]
    sandbox: {definition: production-build}
```

Specify at least one positive limit. Omitted or zero fields keep the usual
plan and account limits. Negative values are invalid. The budget covers
one workflow run across retries, worker restarts and manual resumes.
An independent rerun starts fresh. Agent-key spending limits still apply.

Preflight excludes stages skipped by change detection. It counts stages
whose runtime conditions are still unknown. Peak RAM is the largest stage
reservation. Duration sums command timeouts in seconds. Compute sums each
stage's reserved MB multiplied by its own command timeout. For example,
1024 MB for 60 seconds followed by 512 MB for 30 seconds yields 1024 MB
peak RAM, 90 seconds of command time and 76,800 MB-seconds. Queueing,
provisioning, checkout and teardown are outside these command limits.
Use workflow step timeouts to bound waits. A plan exceeding any of the
three limits fails before the first VM. The check names the limiting field.

Each stage reserves its full command allowance at admission. Retries within
a job share that allowance. Completion releases unused time using the command
timeline, capped at its timeout to exclude polling overruns. A missing
timeline after dispatch retains the full charge. A resumed stage must fit
its entire reservation into the remaining balance. An over-budget admission
reports `sandbox_pipeline_budget_exceeded` in the workflow result.

`max_artifact_mb` caps compressed report archives across all attempts in
units of 1,048,576 bytes. A check bounds `max_artifact_bytes` by the
configured limit. Output sizes become known during execution. Each archive
upload grant is capped by the remaining allowance and the normal storage
limits. An oversized report fails the archive operation. Source snapshots
and dependency caches are outside this allowance. Cache writes are still
included in `max_storage_bytes` and subject to account storage limits.

### Daily pipeline budgets

Use `usage_policy` on a sandbox workflow to limit independent runs and
their combined compute across a UTC day. For example, this workflow can
start work on up to 100 runs per day and use up to 10 million MB-seconds.

```yaml
name: ci
usage_policy:
  daily_compute_mb_seconds: 10000000
  daily_runs: 100
  on_exceeded: reject
steps:
  - name: test
    sandbox: {definition: run-tests}
```

Set at least one positive integer limit. Zero or omission leaves that
dimension uncapped. Choose `warn` to keep running and record the
violation, or `reject` to fail admission with
`sandbox_pipeline_daily_limit_exceeded`. An exact fit passes. A stage's
workflow result lists `usage_violations` with the scope, action, metric,
limit, usage before admission, request and reset time. Compute in these
records is in MB-ms. A warning does not change the job outcome.

An independent app policy applies to **all sandbox workflows in the app**
including workflows without `usage_policy`. Both policies apply and any
rejection blocks the stage. They do not cover standalone jobs, interactive
sessions or other apps. Per-run `budget` and agent-key limits still apply.

| Method on `/v1/sandbox-pipelines/apps/{id}/daily-usage` | Effect | Go client |
| --- | --- | --- |
| GET | Read the app policy and today's balance | `GetSandboxPipelineDailyUsage` |
| PUT | Replace the app policy with the JSON policy object | `PutSandboxPipelineAppPolicy` |
| DELETE | Remove the app policy and retain the day's usage | `DeleteSandboxPipelineAppPolicy` |

Use the app UUID. The GET route uses the pipeline insights read grant.
Writes require deployment write access. For example, PUT the following
body to observe how often the app would exceed 200 daily runs.

```json
{"daily_runs":200,"on_exceeded":"warn"}
```

All three methods return `reset_at` and `app`. Each balance includes
`runs`, `reserved_compute_mb_ms`, `used_compute_mb_ms`, the current policy
if set, and `remaining_runs` and `remaining_compute_mb_ms` where capped.
Remaining values include outstanding reservations and stop at zero.
The MCP tool `gregale_get_sandbox_pipeline_daily_usage` takes `app_id`.

`POST /v1/sandbox-pipelines/check` and pipeline insights include
`daily_usage` for both `app` and `workflow`. Preflight estimates
`usage_violations` for a new run at the maximum planned command time,
excluding filtered work. This preview creates no reservations. A stage may
still fit if earlier work finishes quickly or a result can be shared.
Insights show today's live usage against the run's locked workflow policy
and the current app policy. The recorded stage result preserves the
admission decision. Changing the daily policy alone keeps the execution
signature stable for filters and regression gates.

The first admitted job of a run each UTC day consumes one run slot.
Stages, infrastructure retries and manual resumes of that run share the
slot for that day. Each new job reserves its RAM multiplied by its command
timeout in the same transaction as job creation. An explicit group queue
reserves at admission. An account capacity wait, a filtered stage or a
consumer of a reused or joined job consumes neither runs nor compute.
The producer pays once. The account lock serializes admission and policy
changes. Idempotent replays cannot reserve twice.

On completion, release unused compute and charge the recorded command
time, capped at the reservation. A job that never dispatched costs zero
compute. A missing timeline after dispatch retains the full charge.
Work belongs to its UTC admission date even when it finishes after
midnight. The next day starts with a fresh allowance. Deleting runs or
changing limits cannot reset the counters. Old daily totals are removed
by the existing job cleanup worker. These counters start with the upgraded
workers and do not backfill earlier admissions.

### Pipeline insights

Request `GET /v1/sandbox-pipelines/{id}/insights` with the workflow run
UUID, call `GetSandboxPipelineInsights` in Go, or use the read-only MCP
tool `gregale_get_sandbox_pipeline_insights` with `run_id`. The endpoint
requires account-wide sandbox read access and an existing locked plan.
Preflight-only requests and rejected initial plans have no report.

The report includes the original one-pass estimate, remaining budget
after reservations, and per-stage and total usage across all generations.
`usage.compute_mb_ms` multiplies the observed command phase, including
worker overhead, by reserved RAM. This metric can exceed a reservation due
to polling and does not measure billed memory. Pending attempts reserve
capacity until terminal delivery. `missing_timelines` identifies gaps.
`avoided_max_compute_mb_seconds` sums the configured ceilings for stages
actually skipped without an attempt. This is an upper bound on avoided
work. The slowest stage is ranked by cumulative command time.

History considers up to 20 earlier successes completed before planning in
the same app and named workflow. Regression comparisons require matching
configuration and executed stages, one job per executed stage and complete
command timings. Resumes with repeated stages still contribute to totals.
The job insight thresholds and headroom apply to pipeline and stage
command time and stage RAM or timeout advice. RAM advice requires complete
final memory samples. Recommendations never change saved definitions.
Compact usage records survive job receipt expiry and are deleted with the
workflow run. They contain no job logs, user outputs or artifact contents.

### Comparing pipeline runs

Use `GET /v1/sandbox-pipelines/{id}/compare?baseline=last_successful`,
`CompareSandboxPipelines(ctx, runID, baseline)` in Go or the read-only MCP
tool `gregale_compare_sandbox_pipelines`. Omit the baseline for the latest
retained success that finished before the target was planned. Supply a
different run UUID to include a failed run, a newer run or one outside the
insights history window. Both plans must belong to the same account, app
and named workflow. The endpoint uses the insights read grant. An unavailable
target or baseline returns 404. A malformed or identical run ID returns 400.

The response includes `current`, `baseline` and `delta` at run and stage
level. Signed deltas are current minus baseline. Compare command and
provisioning milliseconds, peak private MB, compute MB-ms, artifact bytes,
cache counters, step retries and infrastructure retries. Missing peak
samples leave the peak delta unset. Check `pending` and `missing_timelines`
before interpreting partial totals. Reused work carries no producer charge.

Stages match by name in target order, followed by removed stages. The
`change` field is `added`, `removed`, `newly_failed`, `recovered`,
`status_changed` or `unchanged`. Added and removed stages have only one
reading. Inspect both stage plans for changed revisions, resources, sources
and template builds. A moving branch head alone changes `source_changed`
without changing the execution signature.

### Pipeline regression gates

A workflow may set growth limits on one or more measurements. Start with
`warn` to observe outcomes before switching to `fail`.

```yaml
name: ci
regression_gate:
  mode: warn
  max_duration_growth_percent: 20
  max_memory_growth_percent: 15
  max_artifact_growth_percent: 25
steps:
  - name: test
    sandbox: {definition: run-tests}
  - name: build
    depends_on: [test]
    sandbox: {definition: production-build}
```

Each configured percentage is an integer from 0 through 10000. Zero
allows no increase. A value exactly at the threshold passes. Duration
is total command time across stages, memory is the largest measured
private peak, and artifacts are the total compressed report bytes.
Changing only the gate does not change the execution signature.

The worker checks the final stage before delivering its workflow receipt.
It uses the automatic baseline rule above. A first run, changed execution
signature, skipped or shared work, or repeated attempts leave the gate
`not_evaluated`. A zero baseline or missing measurement skips only that
metric. Other configured metrics still apply. Existing command and quality
failures keep their own error. Check the individual results for skipped
metrics even when the evaluated metrics passed.

The final stage records `regression_gate` in its workflow result. If a
filter stops the pipeline earlier, that stage records `not_evaluated`.
Insights and comparisons expose the recorded `gate_result` with the baseline ID,
measurements, limits and verdict. A warning allows the workflow to finish.
In `fail` mode, any exceeded limit fails the workflow with
`sandbox_pipeline_regression`. The completed job keeps its original
status. Upgrade apid and schedd across all replicas before enabling
gates. These features use the existing plan and workflow receipt storage.

### Simulating a regression gate

Before enabling a gate, send `POST /v1/sandbox-pipelines/{id}/simulate-gate`
with a workflow run UUID and at least one proposed percentage limit.

```json
{
  "max_duration_growth_percent": 20,
  "max_memory_growth_percent": 15,
  "max_artifact_growth_percent": 25,
  "window": 20
}
```

The Go client exposes `SimulateSandboxPipelineGate(ctx, runID, request)`
with `SandboxPipelineGateSimulationRequest`. The MCP tool
`gregale_simulate_sandbox_pipeline_gate` takes `run_id` and the same fields.
All three need the same sandbox read access as comparisons. A simulation
reads retained data without starting jobs, changing policy, reserving
capacity or writing workflow results. No previous gate is required.

The optional `window` accepts 1 through 20 and defaults to 20. It counts
terminal runs of the same account, app and named workflow, newest plan
first, through the specified run. A terminal anchor is included. An active
anchor selects earlier terminal runs. An unknown or inaccessible plan
returns 404. A known plan with no terminal history returns an empty `runs`.

Each run uses its own recorded baseline if available. A missing recorded
baseline yields `baseline_unavailable`. For runs without a recorded choice,
the simulator finds the last success completed by that run's planning time,
even outside the window. A recorded `no_baseline` stays unevaluated.
Simulated decisions never affect baseline selection for later runs.

The service applies the live limits in `fail` mode. The response includes
`evaluated`, `passed`, `would_fail`, `not_evaluated` and `violations` by
`duration`, `memory` and `artifact_size`. Each run counts once even if it
exceeds multiple limits. In `runs`, `status` is the actual workflow status
and `outcome` is `passed`, `would_fail` or `not_evaluated`. Inspect
`baseline_run_id`, `checks` and `reason` for the measurements, limits and
skipped checks. A prior gate failure can pass a looser policy. Cancelled
runs and other workflow failures stay unevaluated. The live rules for
changed configuration, incomplete work and missing measurements still apply.

### Reusing deterministic stages

Opt in on each stage whose result is fully determined by its declared
inputs. Both completed results and in-flight work can be shared. For
example, `offline-tests` could run a compiler and a test suite using a
toolchain and dependencies already installed in a template.

```yaml
name: ci
steps:
  - name: test
    sandbox: {definition: offline-tests, revision: 3}
    reuse: {enabled: true, ttl: 24h}
```

The saved definition must select a template and use `network.mode: none`.
The default preset lacks an immutable build ID. Secrets, egress proxies
and mutable dependency caches are ineligible. Avoid opting in tests
that read the clock, depend on random state or need to execute every time.
Omit `reuse` for ordinary fresh runs. The TTL defaults to one hour.
It accepts whole-second durations from `1s` through `24h`.

The preflight response exposes `reuse_ttl_seconds`. Estimates still
allow for a full execution if the result expires. Path filters apply
first. Once upstream inputs exist, admission checks the account, app,
definition revision, pinned commit or snapshot checksum, preceding JSON
outputs, template build and boot settings, execution options, resources
and effective network policy. Decisions and queue state stay local to
each workflow. Independent job submissions and explicit job reruns do
not participate.

Only the original execution supplies results. Both the original and
requesting TTLs apply from completion. A hit never extends retention.
A failed quality gate, incomplete required output, missing job or expired
or deleted archive causes fresh execution. Artifacts are referenced in
place and continue to follow normal expiry and deletion rules. A consumer
can pass these outputs and artifacts to its own following stage.

Each participating stage gets an independent `receipt.id` and a
`receipt.source_job_id` identifying the VM job. The mode is `executed`,
`joined` for a concurrent subscriber, or `reused` for a completed hit.
Joined stages receive the actual outcome, including failures. Cancel an
individual workflow to detach it. Cancelling the owner workflow preserves
the job while another workflow is waiting. Cancelling the physical job
directly affects every subscriber.

Only the executing run receives a compute charge. Pipeline insights
report receipts, `joined_stages`, `reused_stages` and the additional
upper bound on avoided compute in `avoided_max_compute_mb_seconds`.
Shared results supply no command-time or memory samples.

### Keeping the newest branch run

An event-triggered workflow can wait briefly before starting its first
sandbox. For example, add the following policy to a workflow where
`run-tests` checks out a branch.

```yaml
name: ci
supersession:
  policy: latest_only
  scope: branch
  debounce_seconds: 15
  cancel_in_progress: false
steps:
  - name: test
    sandbox: {definition: run-tests, infrastructure_retries: 2}
```

The first stage must use a branch. All repository stages must resolve to
the same installation, repository and branch. The scope also includes the
account, app and workflow name. Dispatch orders eligible runs by their
stored event outbox IDs, so late delivery of an older event cannot replace
a newer run. A run skipped by change filters at its first stage does not
participate. Manual runs, resumes and runs without event receipts bypass
the policy. A workflow concurrency limit still applies before planning.

The delay starts when the first plan is locked. It defaults to zero and
accepts up to 300 seconds, strictly below the first stage's wait timeout.
The waiting run holds no VM. A newer eligible run cancels older pending
runs, including jobs held in a concurrency queue. Once work has started,
both runs must enable `cancel_in_progress` to cancel the older run.
Shared producers continue while another active run needs them.

Superseded runs use the existing workflow cancellation status. Pipeline
insights include `superseded_by`, `debounce_until`, and the number of
superseded stages that avoided admission. `avoided_max_compute_mb_seconds`
is an upper bound based on each skipped stage's RAM and timeout. It does
not estimate savings from partially executed work.

### Diagnostics and infrastructure retries

Terminal jobs and stage results can include a `diagnostic` with a category,
confidence, structured evidence, a recommendation and `retry_eligible`.
The last 4 KiB of stderr can suggest a missing dependency. A kill signal
or exit 137 with measured peak memory at or above 95% of the allocation
can suggest memory pressure. Both are hints. Diagnostics omit log text
and output values, and these hints never trigger a retry.

`sandbox.infrastructure_retries` defaults to zero and allows one or two
extra attempts after a delay of 5 and then 10 seconds. Eligibility requires
a pinned source, a recorded unstarted command, no prior steps or template
startup hooks, and a structured VM loss, node evacuation or transient
provisioning, workspace or checkout failure. Command errors, unknown
dispatch, cancellation, artifact failures and quality gates stop normally.
The setting applies to failed admitted jobs. Preflight and admission
errors still return directly.

Each attempt uses the locked inputs and a distinct job key under the
same workflow wait. The wait deadline does not reset. Normal admission,
budget, queue and reuse checks still apply. Pipeline insights retain the
failed job ID, reason, retry number and scheduled time per stage. Prior
charges remain in the budget. Only the final result closes the wait.

### Account capacity and fair scheduling

Preflight and pipeline insights return a live `capacity` snapshot with
`live`, `concurrent_limit`, `queued`, `queue_limit`, `memory_mb`,
`memory_limit_mb`, `waiting_stages` and `pressure`. Agent runs and sandbox sessions share the account limits.
Available slots can change after preflight. The snapshot stays outside
the locked plan and the reuse signature.

Admission first looks for an eligible reusable or shared result. For an
ungrouped stage that needs a VM, `concurrency_limit`, `memory_limit`, `backlog` or
`queue_full` parks the workflow handoff. No session, attempt, budget
reservation or retry is consumed. Rechecks run after 3, 6, 12, 24 and then
30 seconds under the original workflow deadline. Insights show the waiting
stage, reason, first wait time, recheck count and next check in `capacity_wait`.
Explicit concurrency groups keep their requested FIFO, replacement or
rejection semantics. The same account execution ceiling applies to them.

`estimated_wait_seconds` is advisory. Under pressure it uses the median
creation-to-close duration of placed ephemeral sessions among the account's
200 most recent sessions (20 before ADR-20261226180000), multiplied by the number of waves of outstanding
work at the plan's concurrency limit. It is omitted with fewer than three
samples. Long-running sessions and different job sizes can change the wait.

The dispatcher rotates between accounts, giving cancellation and completion
priority. At VM placement, each account contributes its oldest eligible
session to the claim window. Agentd rechecks the shared limit under the
existing account lock before starting it.

The [pipeline events](../account-webhooks-preview-events.md#sandbox-events) publish
on the existing account bus and webhook path. Retry scheduling and terminal
events commit in the transaction that records the corresponding transition.

### Rollout

Apply the additive `sandbox_job_cache_entries`, `sandbox_job_definitions`,
`sandbox_job_waiters`, `sandbox_workflow_stages`, `sandbox_pipeline_plans`,
`sandbox_pipeline_attempts`, `sandbox_pipeline_reuse`, `sandbox_pipeline_dispatch`,
`sandbox_pipeline_events`, `validate_sandbox_pipeline_events`,
`sandbox_pipeline_capacity`, `sandbox_pipeline_daily_usage`,
`sandbox_cache_policies`, `sandbox_job_definition_drafts`,
`sandbox_job_definition_protection` and `sandbox_job_definition_publications`
migrations first. Upgrade agentd for session rotation and apid for pipeline capacity
checks and the new event filters. Upgrade every apid and schedd replica
before enabling daily policies. Older apid workers do not record or
enforce daily reservations. If rolling out mid-day, use `warn` until
at least the next UTC reset so the first enforced day has complete counts.
Upgrade all apid and schedd replicas before authoring `reuse`,
`supersession` or `infrastructure_retries`. Drain
shared work before rolling back to workers without receipt support.
Upgrade every agentd, apid and schedd
replica before setting `FAAS_SANDBOX_JOB_QUEUE=1` on apid. Queuing also
requires the steps flag. Older agentd replicas cannot honor holds. Disable
queue admission and drain the waiters table before rolling back either
component. Existing waiters continue to progress with admission off.
Deploy the reader and worker changes to every apid replica before setting
`FAAS_SANDBOX_JOB_STEPS=1` on apid. The switch gates admission of new options
and reruns. Existing jobs continue to completion when it is switched off.
Before rolling back to a single-command worker, turn off admission and drain
all nonterminal jobs using these options. Older workers cannot interpret the
new progress records.

Pipelines default off. Drain any older pipeline workers and unfinished
runs without attempt accounting before upgrading. Upgrade agentd on every
node for archive limits before accepting budgets. Enable the steps flag on apid, then enable
`FAAS_SANDBOX_JOB_PIPELINES=1` on apid and schedd with workflow dispatch
and the account's agents capability enabled. Enable queueing only for
definitions that need it. Stop submitting new pipelines and drain active
runs and `sandbox_workflow_stages` before disabling the workers or rolling
back. No idle sandbox capacity is allocated by these flags.

For a live check on a dedicated staging account, set `GREGALE_JOB_TEST_URL`
to the staging HTTPS API base, `GREGALE_JOB_TEST_TOKEN` to a test token and
`GREGALE_JOB_TEST_SNAPSHOT` to a small workspace snapshot ID. Run
`go test -run '^TestLiveSandboxJobSteps$' -count=1 ./pkg/apid/sandboxes`.
This uses two sequential jobs with a unique group and cache key. It checks
the shared filesystem, step logs, structured outputs, phase usage and a
cache hit in the second VM. The
small test cache entry expires with the account's snapshots.
