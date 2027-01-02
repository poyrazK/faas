# Sandbox jobs run on pull requests

Date: 2026-12-23
Status: Accepted (owner 2026-12-24)
Amends: ADR-20261206154100 (disposable sandbox jobs)
Builds on: ADR-20261027090010 §9 (GitHub pull request events)

## Context

A saved job definition can test a repository, but someone has to start it.
Nothing starts one when a pull request opens, and nothing reports the result
on the pull request.

- **Pipelines don't cover it.** A stage takes its source from the definition's
  `workflow` binding: a fixed branch, commit, snapshot or earlier artifact. An
  event can start a pipeline, but not on that event's commit.
- **The events exist.** githubd turns each `pull_request` delivery into a
  bounded `gregale.github` event and hands it to apid
  (`PublishGitHubEvent`). `FAAS_GITHUBD_AUTOMATION_EVENTS` is off in
  production. The production GitHub App already has `checks: write` and
  `pull_requests: write`, and receives `pull_request` deliveries.
- **Reading a pull request exists.** apid can ask githubd for a pull request's
  current state, head commit and repositories (`GetCIPullRequest`). The
  preview handlers use it.

### The internal CI engine

`pkg/ci` (ADR-1571 to 1592 and 1651 to 1657) is a separate CI system from October
2026: its own YAML pipelines, execution ledger, scheduler path, GCS storage and
Checks. All its switches are off, its accounts allowlist is empty, and it has
no customer API. It runs ordinary Gregale Jobs at 1 vCPU and 512 MiB, without
Docker, caches or secrets, and needs a runner image that was never qualified.

Sandbox jobs have since shipped most of what it planned: steps, caches,
artifacts, Docker, templates, JUnit gates and queues, on sandboxes that run in
production.

## Decision

### 1. One CI product, on sandbox jobs

Pull request runs start sandbox jobs. `pkg/ci` stays off and gets no new work.
This change copies its proven rules and shares no tables or switches with it:
check the pull request again before starting, write Checks from a leased
delivery record, and recover a lost create by the Check's external ID.
Removing `pkg/ci` is a separate decision.

### 2. A trigger connects a definition to a repository

```
PUT    /v1/sandbox-job-definitions/{name}/trigger
GET    /v1/sandbox-job-definitions/{name}/trigger
DELETE /v1/sandbox-job-definitions/{name}/trigger
```

```json
{"repository": "acme/api", "base_branches": ["main"]}
```

- A definition has at most one trigger. Without `base_branches` the trigger
  matches every base branch. Several definitions may watch one repository, and
  each gets its own Check.
- The trigger sits beside the definition, not in a revision: revisions are
  immutable and don't name a source.
- Saving stores GitHub's numeric repository ID beside the name. Events are
  matched by that ID, so a renamed or transferred repository keeps its trigger
  while the installation can still read it. The event passed from githubd to
  apid gains the ID as an optional field, and apid is deployed first, because
  an older apid refuses event fields it does not know.
- A run uses the definition's active revision when it is admitted. The plan
  never comes from the pull request, so a pull request can change the code and
  scripts a job runs, but not its commands, memory, network or gates.
- Saving needs the scope that saves a definition, and a repository the
  account's GitHub installation can read. Deleting a definition that has a
  trigger is refused, as for a stored workflow that uses it.
- MCP gets matching tools. The CLI saves definitions with `gregale sandbox job
  definition set` and triggers with `gregale sandbox job trigger set`.

### 3. Which pull requests run

`opened`, `reopened`, `synchronize` and `ready_for_review` record a run for
each matching trigger. The record is unique per trigger, pull request and head
commit, so a redelivered webhook starts nothing twice. A commit whose run
stopped before it gave a verdict (replaced, closed, a draft, over a limit)
starts over when a later event names it again, so reopening the pull request
or pushing the commit back tests it. An event never replaces a verdict; only
**Re-run** on GitHub does (amendment 1).

An apid worker claims the record with a lease and reads the pull request again
through githubd. It starts the job only if the pull request is still open, not
a draft, from the same repository, and at the recorded commit. An event is only
a hint: the worker decides from that read, so a late or repeated delivery can't
start an old commit. GitHub can show the previous head for a moment after a
push, so a mismatch counts only once the record is a minute old.

**Forks never run.** A fork's code comes from someone without write access,
and would spend the account's compute and quota. The commit gets a Check with
conclusion `action_required` that says why. `skipped` and `neutral` satisfy a
required check, so using them would let an untested fork merge.

**The head commit runs, not a merge with the base branch.** The Check belongs
to the head commit. Testing the merge result is later work.

### 4. No secrets

A definition with `secrets` or `registry_credentials` can't have a trigger. If
a later revision adds them, runs stop with `action_required`. Anyone who can
push a branch can change the scripts a job runs, so a secret there would be
readable by every writer.

### 5. A new push replaces the old run

- One run per trigger and pull request is live at a time. A newer head commit
  cancels the older run and starts once its sandbox is gone. Closing the pull
  request cancels its run.
- A definition's `queue` group applies as written, because it protects a
  shared resource. For the other policies the pull request number is added to
  the group name. Otherwise one pull request would cancel or refuse another.
- When the account has no free session, the record waits and is retried with
  backoff for up to an hour, then fails with the limit's name.
- Runs use the plan's session limits, GB-hours and spend cap like any job.

### 6. The cache belongs to the pull request

A cache key includes the requested ref. With a commit SHA as the ref, every
push would miss. Pull request runs use `pull/<number>` as that part of the key
instead. The key marks it as a pull request, so a branch with that name
doesn't match. A second push reuses the first one's cache, and a pull request still
can't write a cache that a branch or another pull request reads. A first push
reads the base branch's cache (amendment 1).

### 7. One Check per definition

The Check is named `Gregale / <definition>`, so it can be a required check.

| Run | Check |
|---|---|
| Recorded, waiting or queued | `queued` |
| Running | `in_progress` |
| Succeeded, gates included | `success` |
| Command, gate or setup failed; out of capacity | `failure` |
| Ran out of time | `timed_out` |
| Replaced by a newer commit, cancelled, or pull request closed | `cancelled` |
| Fork, or the definition now has secrets | `action_required` |

- A failure caused by Gregale also shows `failure`, and the text says so. One
  infrastructure retry runs first, under the pipeline rule for commands that
  never started.
- The summary has the job ID, revision, each step's name, state, exit code and
  duration, JUnit totals, the command that shows the logs, and a link to the job's
  dashboard page, which only the owning account can read. It has **no log
  text and no output values**, because Checks on a public repository are
  public.
- apid owns the run record. githubd is the only writer to GitHub, and keeps
  the Check ID, lease and last delivered version in its own delivery table,
  `sandbox_job_pull_request_checks`.
- A draft, or a base branch the trigger doesn't match, gets no Check. If the
  pull request changes that way while its Check is already open, the Check ends
  as `cancelled`.
- A completed Check is never reopened. A commit that runs again, for example
  after the pull request is reopened, gets a new Check with the same name.
- A Check is updated at most every 5 seconds, and only when its text changes.
- While GitHub is down, githubd retries for about a day. When GitHub refuses
  the Check, it stops after 10 attempts, until the run changes.

### 8. Limits

These go in `pkg/api/limits.go`: triggers per account (32, and 0 on Free,
where jobs are refused), base branches per trigger (16) and waiting pull
request runs per account (100). At the last limit the Check fails and names
it. Finished records are kept as long as their job, and at least 7 days.

### 9. Switches

`FAAS_SANDBOX_JOB_PULL_REQUESTS=1` on apid allows triggers and runs, and on
githubd allows Checks. It defaults to off, on top of the `agents` capability.
Turning it off stops new runs; running jobs finish and their open Checks still
get a result.

It also needs `FAAS_GITHUBD_AUTOMATION_EVENTS=1`. That switch does more than
this feature: it publishes `gregale.github` events to every account with
`agents`, which can start workflows and agent subscriptions, and starts the
preview-database pull request handling. Turning it on is its own rollout step.

## Alternatives

- **Finish `pkg/ci`.** It needs a qualified runner image, storage and native
  acceptance, and would give customers a second pipeline format and fewer
  features.
- **Let a pipeline stage use the event's commit.** Useful later, but it makes
  the simplest case need an app, a stored workflow and a binding.
- **Read the plan from a file in the repository.** Familiar from GitHub
  Actions, but a pull request could then raise its own memory, network and
  time limits. It needs its own trust rules.
- **Tell customers to use GitHub Actions and the CLI.** Works today, and
  remains the answer for forks. It needs an API key in GitHub and uses two
  systems' compute.

## Build order

1. Trigger storage, API, Go client and MCP.
2. Run records from pull request events, the admission worker, replacement and
   the cache scope.
3. Checks from githubd.
4. CLI commands for definitions and triggers, the customer guide, a journey
   against a test repository, and the switch.

Each step is one PR, and all four ship switched off. Turning the feature on is
a rollout step: release, set both switches, pass
`TestSandboxJobPullRequests`, then add `docs/sandbox-job-pull-requests.md` to
`docs/customer-pages.json`, which publishes the guide.

## To verify

- A Check can be created on a fork's head commit in the base repository. If
  GitHub refuses it, a required check stays missing, which also blocks the
  merge, but without the explanation.

## Not included

Comments with results, merge
commits, matrix runs (added in amendment 4), and pipelines on a pull request's
commit.

## Amendment 1 (2026-12-24): Re-run, and the base branch's cache

**Re-run.** A test can fail for a reason outside the commit, and a new commit
was the only way to test again. GitHub's **Re-run** on a Check
(`check_run.rerequested`) now starts its run over, and re-running the whole
suite (`check_suite.rerequested`) starts every ended run of the commit over.

- GitHub sends both events to an App with `checks: write` without a
  subscription, and only to the App that owns the Check.
- A re-run may replace any result, a verdict included. It keeps the run's
  record, under a new generation, and gets a new Check. A live run is left alone.
- The worker's rules do not change. It reads the pull request first, so an old
  commit, a closed pull request or a fork gets a new Check that says why it did
  not run. The job uses the definition's active revision.
- The request names the Check's number, and only the run's latest number
  counts, so a repeated delivery starts nothing twice. A re-run over the
  waiting-run limit fails and names the limit.
- githubd passes the request to apid over `PublishGitHubEvent` with the type
  `check.rerequested`. apid does not publish it as an event, so no automation
  starts. An older apid refuses the type, and githubd drops the request.
- The request is not stored in githubd's inbox. When apid is away, githubd
  answers 503 and the delivery monitor asks GitHub to send it again.
- It needs only `FAAS_SANDBOX_JOB_PULL_REQUESTS`, on both daemons.
- A re-run works while the run's record is kept (§8).

**The base branch's cache.** When a pull request has no cache of its own, its
job reads the one a run of the base branch saved for the same definition key,
files and template. The base branch is the one GitHub names when the job
starts. The job saves only under the pull request's key, and after a hit saves
nothing, so a pull request still can't change what its base branch reads. The
base branch's cache comes from runs that name the branch as their ref, such as
`gregale sandbox job definition run ci --repo acme/api --ref main`.

## Amendment 2 (2026-12-25): branch pushes, and a neutral trigger name

A definition can also run on pushes to branches, so a team sees whether `main`
itself passes, and `main`'s dependency cache stays fresh for new pull requests.

**The trigger.** Its route is now `/v1/sandbox-job-definitions/{name}/trigger`,
and the MCP tools and Go methods drop "pull request" from their names. No
release had the old ones. Two fields are new:

- `push_branches`: exact branch names, at most 16. Without it, no push runs.
- `skip_pull_requests`: run only on pushes.

**Runs.** githubd hands every branch push to apid over `PublishGitHubEvent` as
`push`, which is not published as an event. A deleted branch and a tag are not
handed over. Push runs share the pull request runs' table, worker, limits,
Re-run and switch (`FAAS_SANDBOX_JOB_PULL_REQUESTS`). A record is unique per
trigger, branch and commit. The worker starts a commit only while it is the
branch's head.

- **A push does not stop a running job.** It waits, and replaces only pushes
  that have not started. Cancelling would leave a branch that gets pushes faster
  than its job runs without any result. So one job runs per trigger and branch,
  and some commits in a burst get a `cancelled` Check. The wait for the running
  job does not count against the hour a run may wait for capacity.
- **The cache** is the branch's own, as for a run started with that branch as
  its ref. Pull requests into the branch read it (amendment 1).
- **The Check** is named `Gregale / <definition> (push)`. The head of a pull
  request can be the same commit, and a push must not satisfy its required Check.
- **No secrets** here either, so one definition serves both.

The migration is a contract change: it replaces the runs' unique key.

## Amendment 3 (2026-12-25): schedules

A nightly run finds failures that no commit causes, such as a changed
dependency, and suits suites too slow for every pull request.

**The trigger** gets an optional `schedule`: `cron` (five fields), `timezone`
(an IANA name, UTC by default) and `branch`. A trigger has one schedule. It may
run at most once an hour (`SandboxJobScheduleRunsPerHourMax`). Reading the
trigger also returns `next_run_at` and `last_error`.

**Runs.** The trigger's row holds the next slot. An apid worker leases a due one,
reads the branch's head commit from GitHub, and in one transaction records a run
and moves the slot. The rest is the push runs' path: table, worker, limits, cache,
Re-run and switch.

- **The same commit runs again**, whatever its last result was: finding a change
  outside the commit is the point. It keeps the run's record under a new
  generation, with a new Check. If the last run of the commit is still going, the
  slot is skipped.
- **A push does not replace a scheduled run.** The run tests the commit it
  recorded, because nothing else would test the branch before the next slot.
- **A late slot runs once.** GitHub errors and the waiting-run limit are retried
  each minute. After an hour the slot is skipped, so older slots, from while apid
  was down or the switch was off, are never made up.
- **The plan is read at each slot**, since no GitHub event has checked it. An
  account without sandbox jobs skips its slots and keeps its trigger.
- **The Check** is named `Gregale / <definition> (schedule)`.
- **No secrets**, as for every trigger.

Not chosen: stored workflows' schedules, which need an app and a stored workflow
and give the commit no Check. This adds no notification for a failed run
(amendment 8 does).

## Amendment 4 (2026-12-25): matrix runs

One commit can need several jobs: a test suite split into parallel parts, or the
same tests on several runtime versions.

**The trigger** gets an optional `matrix`: environment variables with the values
each one takes. Every pull request, push and schedule run starts one job per
combination, with the values set as environment variables. At most 3 variables and
16 combinations (`SandboxJobMatrixRunsMax`).

- **One record, job and Check per combination.** Check names add the values, such as
  `Gregale / ci (push, NODE=22, SHARD=1)`, so each can be required and re-run alone.
  Values are therefore public and use a small character set.
- **The trigger holds the matrix, not the definition.** A saved job stays one job for
  `definition run`, pipelines and comparisons, whose callers expect one result.
- **Combinations of a commit never replace each other.** A newer commit replaces all of
  an older pull request commit's runs, and waits for a branch's running ones, as before.
- **A changed matrix** cancels waiting runs whose combination is gone. New combinations
  start with the next event.
- **Cache and concurrency group** are separate per combination, except a `queue` group,
  which protects a shared resource. Flaky test detection compares only equal
  combinations.
- **No fail-fast and no separate parallelism limit.** The plan's sessions bound how many
  run, and 100 runs may wait per account. A schedule starts all its combinations or
  waits.

Not chosen: one Check for the whole matrix. It would need a second record that
aggregates runs, and hides which part to re-run.

The migration is a contract change: it widens the runs' unique key.

## Amendment 5 (2026-12-25): pipelines

Stored workflows can chain up to 16 saved definitions (ADR-20261206154100), but only
app events, schedules and manual starts run them, on the branches that the definitions
name. A pull request could only run one job.

**The trigger** gets an optional `workflow`: the name of a stored workflow in the app of
the definition's `workflow` binding. The binding is the owner's existing consent for that
app to run the definition, so a trigger needs one that names the trigger's repository. A
trigger takes a workflow or a matrix, not both.

**Runs.** The run's record, limits, worker, Re-run and switch stay. Instead of a job, the
worker starts a workflow run through `workflowstart`, with the record's key as the
idempotency key, and follows it. A workflow with any step that is not a sandbox stage is
refused: a GitHub event must not call an app or run its code.

- **The commit comes from the record.** The planner finds the GitHub run by the workflow
  run's key and tests its commit in every stage that names a branch of that repository. The
  source is kept in the locked plan. The workflow's input repeats it for readers only. A
  workflow run whose GitHub run ended or started over fails, and never falls back to the
  branch.
- **One Check** for the pipeline, `Gregale / <definition> (pipeline <workflow>)`, with a
  table of stages. Stages are not separate Checks: one that is never reached would block a
  pull request that requires it.
- **`changes` filters** compare a pull request with its merge base, not with the last
  successful run. If all stages are filtered out, the Check passes with "Nothing to run".
- **Baselines.** A pull request's run is no baseline for filters, comparisons or regression
  gates. Its own gate compares with the branch's runs.
- **Replacing** a run cancels its workflow run. The next commit starts when the last
  stage's sandbox is gone, or after ten minutes. `supersession` does not apply.
- **Caches and concurrency groups** of the stages are scoped as for a job (§6, amendment 2).
- **No secrets** in any stage's definition, checked when the run is planned.
- **A quota on concurrent workflow runs** makes the run wait, like a full session limit.

Not chosen: building the chain into triggers. Pipelines already have handoffs, budgets,
gates and retries, and a second chain would need them all again.

A manual resume of an ended pipeline does not change its Check. Re-run does.

The migration is a contract change: a running record may now have a workflow run and no
job.

## Amendment 6 (2026-12-26): paths

In a repository with several projects, every job ran on every commit. GitHub Actions
users solve this with `paths`, but a workflow skipped that way never reports, and a
required check then blocks the pull request for good.

**The trigger** gets an optional `changes` with `include` and `exclude`, the grammar and
matcher that pipeline stages and CI already use. It does not go with a workflow, whose
stages filter themselves, nor with a trigger that only has a schedule.

**A commit that changes none of the paths** ends as a success without a job, with the
reason `paths_unchanged` and a Check that says "Nothing to test".

- **A pull request** is compared with the commit it left its base branch at.
- **A push** is compared with the branch's newest commit that passed the same job, matrix
  combination and definition revision. A skipped commit is no baseline, so changes add up
  until one matters, and a failure is tested again with the next push. GitHub's own
  "before" commit was not chosen: a docs commit would turn a broken branch green.
- **Any doubt runs the job:** no baseline, a rewritten branch, or a comparison that
  GitHub refuses or cuts short.
- **Re-run ignores the paths.** A person asked for that run. The record notes it.
- **The decision is made last,** when the runs it replaces are gone. A waiting run
  therefore reads GitHub's comparison once, and sees the result of the job it waited for.
- **A later event of the pull request** decides again, since its base branch may differ.

The migration only adds columns. An older apid ignores the paths and runs the job.

## Amendment 7 (2026-12-26): merge results

A job tests the head commit of a pull request. Two changes that pass alone can still
break the base branch together. GitHub Actions tests a trial merge for this reason.

**The trigger** gets an optional `merge_result`. The job then checks out the commit GitHub
makes when it tries the merge. It is opt-in: the head commit is what the author has
locally, and a trial merge changes under them.

- **Which commit.** githubd reports GitHub's `merge_commit_sha` only while `mergeable` is
  true for the open pull request. While GitHub still works it out the run waits, with
  `merge_unknown` as its reason, for at most the usual hour.
- **A conflict** fails the Check with `merge_conflict`. There is nothing to test, and a pass
  would be false. Resolving it gives a new head commit, which runs.
- **The Check stays on the head commit,** where GitHub's branch rules look. Its text names
  the commit the job tested.
- **A push to the base branch starts nothing.** It would run every open pull request again.
  GitHub's "require branches to be up to date" rule covers the gap.
- **Everything else follows the head commit:** replacing older runs, Re-run, forks, caches
  and the paths of amendment 6.
- **Not with a workflow.** The planner pins every stage to the head commit, and the merge
  would have to be stored so that all stages test the same one. That can come later.

Not chosen: merging in the sandbox. It needs both histories, git in every image and our own
conflict rules, and could differ from what GitHub merges.

githubd's reply gains two fields. An apid that gets a reply without them waits, so release
githubd with or before apid, or leave the option unused until both run.

## Amendment 8 (2026-12-27): failure emails

The author of a pull request looks at its Checks. Nobody watches the Checks of a
branch's last commit, so a broken nightly run can go unseen for weeks. The webhook
`sandbox.job.finished` only helps people who already expect this.

**One email when a branch starts to fail, one when it passes again.** A branch here is a
trigger's push branch, or its schedule. Pull requests send none.

- **The verdict** is that of the newest commit whose runs have all ended. One failed
  matrix combination fails it, and the email lists each. Replaced and cancelled runs and
  commits skipped by their paths say nothing. "Passes again" needs a run that ended after
  the failure was recorded.
- **A schedule that could not start** its last slot fails too: a deleted branch would
  otherwise stop the nightly run in silence. An account that may not run jobs is left out.
- **At most one failure email per branch every 6 hours.** A later one waits, and is dropped
  when the branch passes first.
- **Recipients:** the account's verified address, or the owners of its organization, as for
  failed secret syncs.
- **The text** names the job, branch, commit and reason and links to the logs. It holds no
  output. Each attempt sends the first one's text, because the mail service refuses a used
  key with other content.
- **On by default** per trigger, since the person who needs it does not know to ask.
  `skip_failure_email` turns it off.

`sandbox_job_branch_health` holds one row per branch that has failed; apid is its only
writer and compares it with the runs each minute. Deriving the change from the runs, and
not recording it where a run ends, covers runs that end without a job and loses nothing when
apid restarts.

The runtime setting `sandbox_job_failure_email_enabled` starts off, until the emails are
checked on production.

## Amendment 9 (2026-12-27): import from GitHub Actions

Most repositories that could use saved jobs already have a GitHub Actions workflow.
`gregale sandbox job definition import` converts one of its jobs.

- **It runs on the person's machine and sends nothing.** It writes a job file and prints
  the commands that save the job and set its trigger. A person decides after reading
  what did not carry over.
- **Nothing is dropped in silence.** Each step, event or setting that has no equal becomes a
  note. A step that needs a secret, or a value a sandbox does not have, is left out whole: a
  command that runs with an empty value can do harm.
- **Actions do not run.** Checkout is dropped, because a job starts with the tested commit. Cache
  and upload-artifact map to the job's own settings. Running other actions would need GitHub's
  runner in the sandbox.
- **Expressions become shell variables**, for the matrix and `env` only. GitHub pastes the value into
  the script, so the converter follows the script's quotes to keep the same result.
  Matrix variables start with `MATRIX_`, so a key such as `path` cannot replace `PATH`. A step
  that uses one stops when it has no value, because only a trigger sets it.
- **Pull requests test the merge result**, as they do on GitHub.

## Amendment 10 (2026-12-28): GitHub's variables and conditions

Most steps that the import left out had a condition on the event or the branch, or used a
value from an earlier step.

- **The platform sets `GITHUB_*`** for each job with a GitHub checkout: commit, repository,
  event, ref and base branch. Only the platform knows them. The job keeps its event beside the
  link to its run, outside the comparison of repeated requests, so a rerun has it too and a
  release in between changes nothing.
- **An unknown value is left out, never guessed.** A run by hand on `main` could mean a branch or
  a tag, so only a full `refs/...` sets `GITHUB_REF`. A pipeline does not pass its event on.
- **`GITHUB_ACTIONS` stays unset.** Tools take it as a promise of the whole runner, such as
  annotations and identity tokens.
- **The import does the rest in the step's script:** `GITHUB_ENV`, `GITHUB_OUTPUT` and
  `GITHUB_PATH` are files in the sandbox that later steps read, and a condition is a shell test at
  the start. The job API stays without an expression language.
- **A skipped step passes** and says so in its log, as a job's steps have no state for it.
  Comparisons ignore case, as GitHub's do. A condition on the job joins each step's.
- **A step stops when a value it needs is missing**, for a run by hand and for an older platform.

## Amendment 11 (2026-12-29): the event in pipelines

A deploy stage needs to know whether it runs for a push or a pull request, and an imported
condition could not work in a pipeline.

- **Every stage of a run that GitHub or a schedule started gets the event** of amendment 10. A
  later stage has no checkout, so it also gets the repository and commit from the event.
- **A stage whose files are not from the event's commit gets none:** another repository, another
  commit, a saved snapshot, or an artifact of such a stage. The branch and commit would not
  belong to its files. It keeps the variables of its own checkout, if it has one.
- **A stage with `reuse` gets none.** Its result may serve other runs, which can stand for
  another event. Adding the event to the comparison was rejected: a test stage would then run
  again for each commit that builds the same files, which is what reuse avoids. The store
  refuses to reuse a job that has an event.
- **A stage's link to a pull request no longer sets `GITHUB_REF`.** It names the stage's cache. By
  mistake it also set the ref and base branch, for stages with `reuse` too.
- **A pipeline started any other way has no event,** and the variables are left out.

## Amendment 12 (2026-12-29): secrets on named branches

No job that GitHub starts can use a secret (section 4), so a push to `main` can be tested but
not deployed. Section 4 stands for pull requests: whoever can push any branch can change the
scripts a job runs. A push to a branch the owner named is different, because the owner can
restrict who changes that branch.

### What the owner sets

- **A trigger gets `allow_secrets`** (CLI `--allow-secrets`), off by default. It needs
  `skip_pull_requests`. Its push branches and its schedule's branch are then the only ones
  whose runs get the definition's `secrets`.
- **Tests and deployment are two definitions.** The one for pull requests has no secrets; the
  one for `main` has them. One definition that drops its secrets on pull requests was rejected:
  it would fail there without a clear reason, and one wrong setting would leak them.
- **Setting such a trigger needs `secrets:read`**, as saving or running a definition with
  secrets already does. That credential's consent covers later runs and later revisions, since
  only a credential with the same right can save a revision that has secrets. The audit
  log records who gave it. Removing the trigger takes it back for runs that have not started.
- **Exact branch names only**, as today. A pattern such as `release/*` would let anyone create a
  branch that matches.
- **Branch protection is the owner's.** `trigger set` warns when GitHub reports a named branch as
  unprotected, or cannot say. It does not refuse, because GitHub does not offer protection to
  every private repository. Without protection, every writer of the repository can read the
  secrets, and the guide says so.
  The answer to setting the trigger lists `unprotected_branches` and `unchecked_branches`; a
  branch that does not exist yet is unchecked. GitHub's answer covers branch protection rules
  and rulesets, but not what they allow: a rule may still let every writer push.

### What the platform checks

Each time before a job gets its secrets, and again for a re-run:

1. The run is a push or a schedule, never a pull request or a merge result.
2. The trigger still has `allow_secrets` and still names the branch.
3. The commit is the head of that branch now. Pushes already work this way, also for a re-run.
   It is new for schedules, which otherwise test the commit they found when they were due.

A definition with secrets that fails the first check, or whose trigger does not allow secrets, ends
its Check as `action_required`. A branch that the trigger no longer names cancels the run, and so
does a newer commit. If a secret was revoked, the run fails and says so. If GitHub cannot be read, the run
waits and is tried again. The platform never starts the job without its secrets instead.

Everything else keeps its rule: secrets come from a sandbox job environment that is not
`production`, a job with secrets has no cache, JUnit report or output file, reading its logs
needs `secrets:read`, and its Check shows steps and exit codes only. The guide recommends
`broker`, which keeps the value out of the sandbox and limits the hosts it can go to.
`registry_credentials` stay refused: they are checked against the person who starts a run.

### Pipelines

A deploy stage after a build is the main use, but a definition with a `workflow` binding can have
no secrets, because any start of the workflow would then get them. That changes to:

- Such a definition may have `secrets`. Only a run that a trigger with `allow_secrets` started
  may start it. The trigger is read before the first stage, and the three checks above are made
  when the stage with secrets starts, because earlier stages take time. A newer commit then
  cancels the run, and its own pipeline deploys instead.
- Any other start of the workflow (by hand, an event, a webhook, its own schedule) fails before
  its first stage, so no half of a pipeline runs.
- **A stage with secrets checks out the event's commit itself.** It takes no artifact, snapshot
  or outputs of another stage. The first version of this amendment allowed files made from the
  commit. That is not safe: saving a definition without secrets, or the workflow, takes no
  `secrets:read`, so a credential without it could change the build stage and put its own script
  into the files that the deploy stage runs. A deploy stage therefore builds what it deploys, or
  fetches a build by commit from a registry. Passing files on would need the trigger to pin
  the whole pipeline.
- **No stage can use the files of a stage with secrets.** Its logs would show them to readers
  without `secrets:read`.
- It cannot set `reuse`, which already refuses secrets.
- Checking a workflow with such a stage needs `secrets:read`.

### Delivery

Behind `FAAS_SANDBOX_JOB_TRIGGER_SECRETS`, off until it is tested on production:

1. `allow_secrets` for single jobs: column, API, CLI, checks, audit event, guide.
2. Secrets in pipeline stages.
3. The import keeps a step that uses `${{ secrets.NAME }}` and lists the secrets to create. The
   workflow does not say where they are stored, so the person names the place with
   `--secrets PROJECT/ENVIRONMENT`. Without it the import leaves such steps out. In the job a
   secret is the variable `JOB_SECRET_NAME`, so one named `PATH` replaces nothing. The printed
   trigger has `--no-pull-requests --allow-secrets`. A step with GitHub's own `GITHUB_TOKEN` stays
   out, as only GitHub's runners get that token.

The column has a default, so an older release ignores it. The older one still refuses a
definition with secrets, so a mixed deployment fails closed.

## Amendment 13 (2027-01-01): tool versions in the import

The import left out `setup-python` always, and `setup-node` for any version except 22. Such a
job then tested the wrong version, or failed because Alpine's Python refuses `pip install`.

- **Both actions become a step that installs the version.** The actions themselves still do not
  run (amendment 9). The version may come from the matrix, `.nvmrc`, `.node-version`,
  `.python-version` or `pyproject.toml`.
- **The step uses only hosts that the `registries` network allows.** Python comes from uv's builds
  on GitHub, in a virtual environment. Node.js comes from `nodejs-wheel` on PyPI, a community
  package with builds for Alpine Linux, because nodejs.org is not in that list. The import's notes
  name the package, so that a person can decide against it.
- **Always the newest release** of a Node.js major or a Python minor version. Neither source has
  every exact release, and a job that stops for a missing patch release helps nobody.

Not chosen: opening `registries` to nodejs.org and its unofficial Alpine builds. That changes the
network of every sandbox for the sake of one step. A template stays the faster way, because it
installs the version once.

## Amendment 14 (2027-01-01): import a whole workflow

Importing jobs one by one lost their order: a deploy no longer waited for the tests.
`import --all` converts every job of a workflow.

- **Jobs connected by `needs` become one pipeline.** Pipelines are a chain (ADR-20261206154100),
  so the jobs run in one order that respects every `needs`. Jobs that GitHub runs side by side
  then run one after another. Jobs that nothing connects stay separate, each with its own
  trigger, matrix and Check, and still run side by side.
- **A matrix inside a pipeline becomes one stage per combination**, with its values fixed in
  the script, because a trigger takes a matrix or a pipeline and not both.
- **A job that cannot be converted takes the jobs that need it with it.** In a single import, an
  unsupported job condition only gives a note and the job always runs. In `--all` such a job
  is left out, because nobody reviews each of many jobs as closely and it may be a deploy.
- **A job takes over the conditions of all jobs before it in the chain**, unless its own uses
  `always()`. GitHub skips everything after a skipped job, also behind a job with `always()`
  that ran, and a skipped stage here counts as passed.
- **A `run` step that is lost in a pipeline becomes a step that fails.** A note alone would let a
  deploy follow half a test, in a later job or in the same one. Actions stay a note: most, such as an upload of
  coverage, decide nothing, and the converter cannot tell which do.
- **A pipeline tests a pull request's own commit**, because triggers with a workflow have no merge
  result (amendment 7). The notes say so.
- **It still changes nothing on the server.** It writes a directory of files and prints the
  commands. It asks the server only for the ID of the app that owns the pipeline.

Not chosen: stages that run side by side. This needs a change to pipelines themselves: their
budgets, handoffs and receipts assume one stage at a time.
