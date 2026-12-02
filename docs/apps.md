# Apps

An app is a named HTTP API with a current deployment, runtime profile, and
optional domains, secrets, environment variables, and triggers.

```bash
gregale app list
gregale app get my-api
gregale app scale my-api --min 1
gregale open my-api
gregale app list --q my-api
```

`gregale deploy` creates the app on first use and updates it on later runs.
Use `gregale app my-api --json` in automation; API errors include a stable
code, the observed value, the limit, and a next action.

Apps are isolated from one another. A parked app consumes no resident memory;
its next request wakes a snapshot or cold-boots from its immutable artifact.
See [scale-to-zero](cold-wake.md) and [plans](plans.md) for the limits that
control this lifecycle.

## App costs

Use the app detail page or inspect retained usage costs from the CLI:

```bash
gregale app costs my-api
gregale app costs my-api --month 2026-10 --json
```

The app dashboard lets you select a UTC month and shows compute and
interface-egress allocations attributed to that app ID. Closed months compare
as full months; the current month compares against the same elapsed part of the
previous month, capped at its end. Comparisons appear only when both periods
have complete, fresh, priced data. Per-meter source coverage and workload
drivers remain visible. Load the six month trend to compare complete monthly
compute and egress costs at a glance; selecting a month opens its breakdown.
Months with incomplete data show coverage warnings instead of zero bars.
Download the selected month as CSV to share meter totals, workload allocations,
and their source coverage with a spreadsheet or finance team.
The six month trend also has a CSV download containing each month's totals,
workload allocations, and coverage status; months whose retained data is
unavailable are identified in the export.
Use **App costs** in the dashboard to rank apps by a selected month and compare
compute and egress totals across the account.
Separately attributed jobs and account-level charges are excluded. The known
usage amount is not an invoice total, and app-level forecasts are unavailable.
The CLI accepts the same `--month YYYY-MM` selection. In `--json` output, `meters[].coverage` shows completeness, freshness, and reasons, while `missing_bill_components` lists unavailable bill inputs. Check these fields before interpreting `known_usage_millicents`; it is a retained usage subtotal, not an invoice total.

## Current health and recovery

```bash
gregale inspect my-api
gregale inspect my-api --json
```

The existing application summary now includes **Current operations**, also
shown at the top of the app dashboard. Both read the same
`GET /v1/apps/{slug}/operational-summary` contract with app-read authorization
and completed session MFA. The read leaves parked apps asleep and performs no
traffic changes, monitor-worker evaluations, or recovery actions.

Deployment smoke verification remains a launch-time result. Current production
route health comes from the [production route monitor](route-production-monitoring.md)
and includes its evaluation time and retained observation window. Monitoring
covers the default deployment scope and configured routes only. Low traffic,
missing observations, split traffic, or unavailable telemetry can leave health
unknown; disabled monitoring does not establish health.

Open incidents are shown separately from the current report. A read does not
close an incident or declare recovery. Customer identities and saved request
evidence remain on the existing authorized incident investigation surfaces.

Recovery progress lists pending checked rollbacks across the app's scopes and
pending or failed durable restart handoffs. Rollbacks show their target, scope,
status and stable blocker code. Restarts show attempts and sanitized failure
reasons; handoff status does not independently prove application health. Each
list shows at most ten records and explicitly reports truncation. Missing
status sources are unavailable, never an empty successful queue. Completed
rollbacks and delivered restart handoffs are omitted. Free-form rollback
reasons, blocker details and internal restart errors are not included.

`inspect --json` uses summary schema version 3 and adds `operational` while
preserving the existing fields. Its `runtime.health` still describes deployment
verification. Older servers without the endpoint remain usable; `operational`
is omitted and listed in `unavailable`. The API summary itself uses version 1
and is available through the Go, Node and Python clients.

## Preview app setting changes

Review an app configuration change before applying it:

```bash
gregale app scale my-api --plan --ram 512 --min 1
gregale app scale my-api --plan --ram 512 --out scale-change.json
gregale app scale my-api --apply scale-change.json --confirm
gregale app scale my-api --plan --env staging --size medium
```

The preview reads current app settings and the account plan, then shows the
changed values, relevant resource limits, plan-gated settings and known
compatibility issues. `--environment` previews the desired settings of that
environment. The command changes no settings. Rerun with just the setting flags
to apply immediately, or use `--out` to save a reusable plan and `--apply` with
`--confirm` to apply the reviewed settings without retyping them. The saved plan
records the app's scale-settings fingerprint or the environment's workload
revision; applying it is refused if the settings changed since the preview.
Gregale's API checks permissions and validates the request when applied, so a
preview does not reserve capacity.

When you raise the replica limit, the scale preview can estimate the extra
connection demand on managed PostgreSQL databases in that environment.

```bash
gregale app scale checkout --env staging --plan --max-concurrency 10 --json
```

For a managed Data API pool, the preview uses cached reports when the serving
replicas agree on the cap for the exact database binding. JSON includes the
source, deployment, binding, and pool evidence expiry. When those reports
are missing, expired, or conflicting, the pool cap remains `unknown`.

`--postgres-pool-max` supplies an explicit assumption from 1 to 1000. Use the
total connection cap per replica for each database. If the cap differs by database,
use the [standalone capacity preview](postgres.md#preview-rollout-connection-capacity)
for each one. The preview multiplies the replica increase by the pool cap. It
compares that demand with the current database-wide budget and reports
`within_budget`, `over_budget`, or `unknown`. The estimate of additional
connections can be available while the database-wide budget is `unknown`.
The check leaves sleeping databases idle and is advisory. Saved
plans and their `--out --json` output omit the advisory findings.

When the current or proposed settings keep instances warm, the preview estimates
their 30-day GB-hour usage before and after the change. This covers only the
always-resident portion;
request-driven compute, egress, included plan usage, and the total bill depend on
usage and are not predicted here. `--json` returns a version 1 preview object
with raw current/proposed values, plan checks, warnings and any resident usage
estimate. If the account plan cannot be read, the preview still shows settings
and clearly omits plan and usage estimates.

## Watch application changes

Keep one read-only inspection open after deploying or requesting recovery:

```bash
gregale inspect my-api --follow
gregale inspect my-api --follow --interval 5s --timeout 10m
gregale inspect my-api --follow --timeout 10m --json
```

The watch prints the full summary first, then only changed sections with an
observation timestamp. Deployment, restart and rollback progress, incidents,
current route health, recommendations and unavailable sources are followed
together. Unchanged polls are quiet; updated evaluation/window timestamps alone
do not produce an update. The next emitted summary retains the actual source
timestamps. Current health remains limited to observed traffic, and deployment
verification or the disappearance of a pending operation does not prove recovery.

Reads run one at a time, with a thirty-second deadline per poll. The interval
defaults to five seconds after each read and accepts one second through one hour.
A failed app read emits an unavailable observation without reusing a successful
summary as current health. Temporary failures are retried; a successful read
prints a fresh full summary. Missing optional sources remain explicitly
unavailable. Authorization failures and a missing app stop the watch.

`--json` emits one compact JSON object per line. Watch event schema version 1
includes `type` (`snapshot`, `change` or `unavailable`), `observed_at` and
`app_slug`. Snapshot/change events contain the existing version 3 `summary`;
changes also list their changed section names. Unavailable events contain a
message and omit the summary. Errors and timeout notices go to stderr.

The default duration is unlimited (`--timeout 0`). Ctrl+C exits with code 130;
an elapsed positive timeout exits with code 124 and leaves printed observations
intact. These exit codes describe the watch, not application health. `--interval`
and `--timeout` require `--watch`, which cannot be combined with `--upstreams`,
`--errors` or `--scope`. A linked project may supply the app when the slug is
omitted, just as with a single inspection.

## Follow a restart

To apply current runtime configuration and follow processing:

```bash
gregale app restart my-api --fresh --wait --timeout 5m
```

The command submits one fresh restart and follows its accepted `wake_id` with
status reads. It explains queued, running and retrying states, including waiting
for active requests or a quiet period. Processing completion does not establish
application health; check `gregale inspect my-api` afterwards.

To follow an already accepted fresh restart, use the ID printed by the request:

```bash
gregale app restart status my-api --wake-id "$WAKE_ID" --wait --timeout 5m
gregale app restart status my-api --wake-id "$WAKE_ID" --json
```

Status commands never submit another restart. A client timeout or interrupt
does not cancel accepted work and prints the command to resume following it.
`--json` writes the last observed status receipt to stdout; progress and errors
go to stderr. If a newly submitted restart's status cannot be read before the
first observation, stdout retains its accepted `wake_id` receipt. Failure,
timeout and unavailable status return a nonzero exit code; interruption returns
130. Omit `--wait` to read status once. The default timeout is ten minutes and
the default poll interval is two seconds, configurable with `--poll-interval`.

Durable tracking covers fresh runtime-configuration restarts. The existing
`gregale app restart my-api` snapshot restart retains its behavior; `--wait`
requires `--fresh`. A snapshot restart ID is not a fresh restart status ID.

In the dashboard, select **view progress** on a restart in Current operations.
The page shows the same status and explanations as the CLI, links to logs,
instances and current health, and refreshes every five seconds while processing
is pending. Refresh stops on completion, failure or an unavailable status read.
Refreshing the page only reads the accepted request.

## Settings in a project environment

Read and edit the desired workload configuration of a registered environment:

```bash
gregale app my-api --env staging
gregale app my-api --env staging --ram 512
gregale app scale my-api --env staging --request-timeout 17
```

Deploy to that environment to test the saved configuration. A deployment pins
its settings revision: subsequent desired settings edits take effect on the next
deployment. Changes in staging leave the production app settings unchanged.
The CLI uses the observed revision to reject concurrent edits instead of
silently replacing a newer nested scaling policy. Reload and reapply an edit
when the API returns a revision conflict.

Environment cloning materializes workload settings into an independent revision.
Protected environments require an approved project plan or promotion for edits.
A protected environment other than production also takes its releases that way:
a direct `gregale deploy --env` into it is refused unless it stages the
release with no traffic, and a staged release there takes traffic only through
an approved plan or promotion. Production keeps direct deploys,
which its freezes, approval policies and default rollout hold. The same goes
for configuration: setting an env var, a secret value or the project
environment configuration in a protected environment other than production is
refused; deleting or rotating a secret stays open for incident response.
With active source and target release graphs, environment promotion with
`--sync-config` now carries the source deployment's tested workload settings
alongside project configuration. Configuration-only changes are included even
when the artifact is unchanged. Preparation leaves production settings in place;
cutover activates the graph and desired settings atomically, and rollback restores
both. Target physical placement and managed data bindings remain in the target.
Concurrent target settings edits stop publication or rollback.

These settings operations do not copy active deployments together with a
coordinated database and object-storage capture, and they do not isolate every
related resource and runtime control.

## Retained deleted apps

`GET /v1/deleted-apps?limit=25` lists only the caller's retained deleted apps.
The page is bounded to 1–50 records; pass its opaque `next_cursor` unchanged
for the next page. Cursors belong to the account and deletion order. An
invalid cursor requires restarting the inventory, not guessing a new cutoff.

`GET /v1/deleted-apps/{id}` refreshes one owned retained identity. The returned
`deleted_at`, `delete_grace_until`, and `evaluated_at` are authoritative
lifecycle metadata. Missing legacy timestamps remain null. `restore_eligible`
does not reserve quota/capacity; `grace_expired`, `purge_started`, or
`metadata_unavailable` explains why the lifecycle review is blocked.

After review, `POST /v1/deleted-apps/{id}/restore` accepts an empty body
(or `{}`) and rechecks that exact app, its deadline, purge claim, quota, and
capacity. It requires deploy-write/MFA and trusted browser origin for cookie
authentication. A reused slug cannot redirect restoration to another app.
Acceptance restores control-plane state; it does not prove workload execution.

Restore has no durable idempotent replay receipt. After a timeout or lost
response, inspect the deleted record and current app by exact ID before any
new deliberate action. Never automatically retry or fall back to slug restore.
Older servers reject the dedicated route. The legacy slug route remains
bodyless-compatible; its optional `expected_app_id` fence is not a substitute
for the dedicated route in a mixed-version fleet.

### Purge a deleted app to reuse its name

A deleted app keeps its slug for its seven-day restore window, so a redeploy
under the same names (for example the same `docker-compose.yml` under a new
project after `gregale app delete`) is refused. Restoring helps only when the
app was a member of the project you deploy to; an app from a deleted or
other project comes back outside it and still collides. To free the name now:

```bash
gregale app purge api --yes
```

`POST /v1/deleted-apps/{id}/purge` (empty body, deploy-write/MFA) ends that
exact app's restore window and removes it and its stored artifacts at once.
It cannot be undone. `200` with `purged: true` means the slug is free for
your account; it stays reserved against other accounts for 90 days. A purge
still held by something else answers `202` with `pending_reason`: the window
is closed and the grace sweep finishes the purge once the reason clears. An
app with live object storage buckets is refused with `409 app_not_purgeable`
before anything changes; restore it and delete its buckets first.

### When the name you ask for is taken

App names are unique across Gregale. When `gregale deploy` asks for a name
another account holds, or one the platform does not offer (brand and
look-alike login names), it creates your app under the name with a short
suffix instead, such as `shop-x7k2q`, and says so:

```text
Note: the name shop belongs to another account, so this app is shop-x7k2q (https://shop-x7k2q.gregale.app). Pass --name to choose a different name.
```

The suffix depends only on your account (or organization) and the name, so
the next deploy of the same name updates the same app. If you deleted that
app, its name stays held for the restore window and the deploy takes the
next suffix instead; restore the app (`gregale app restore`) to keep using
the old one. Pass `--name` to pick another name. A deploy whose `gregale.yaml` names the app keeps failing
instead, because its routes and bindings would point at the wrong app.

The API and `gregale app rename` do not add a suffix: creating or renaming
to a name another account holds answers `409` (`app_rename_failed` for a
rename), and a name the platform does not offer answers `409
app_name_unavailable`.

## Open a shell in a fresh app VM

`gregale app exec` runs a one-off command in a fresh VM built from the app's
live deployment, with the deployment's files, environment, secrets and
bindings. Add `-it` to attach your terminal to it, like `docker exec -it`:

```sh
gregale app exec my-api -it              # /bin/sh
gregale app exec my-api -it -- bash -l
echo 'select 1;' | gregale app exec my-api -i -- psql "$DATABASE_URL"
```

For an app in a project, the command runs on the deployment serving
production. Add `--environment staging` (or `--env staging`) to run it where
another environment serves instead.

The VM is never routed, parked or snapshotted and is destroyed when the
process exits, so the shell cannot affect serving traffic. `-i` streams
stdin; `-t` allocates a terminal with your window size and follows resizes.
The session ends when the process exits, after `--timeout-seconds` (default
3600), or when the CLI disconnects; the CLI exits with the remote exit code.
Gregale stores who started the session, the command and the exit code, never
the terminal output.

Interactive sessions are in preview and may not be enabled for your account.
They are listed separately from app tasks as `interactive-app-sessions`, and
`gregale feature list` shows whether they are available. `app exec -i`/`-t`,
`app cp`, `app port-forward` and `postgres connect` need them; plain
`app exec -- <command>` needs only `app-tasks`, so while sessions are
unavailable `app exec -it` is refused with a pointer to the plain form.
A deployment whose guest predates interactive sessions reports
`interactive_unsupported`;
redeploy it and retry. Attaching to an already-running serving instance is not
supported yet.

### Copy files out and forward ports

The same fresh-VM sessions power two more commands:

```sh
gregale app cp my-api /app/dist ./dist          # directory or file
gregale app cp my-api config/app.yaml -         # tar to stdout
gregale app port-forward my-api 5432:db.svc.gregale:5432
gregale app port-forward my-api 0:billing.svc.gregale:8080   # pick a free port
```

`cp` reads the path as the app's configured user, so it sees exactly what the
app can read; relative paths start at the app's working directory. Copying
into a VM is not offered because the VM is discarded when the session ends.
`port-forward` listens on 127.0.0.1 and dials `HOST:PORT` from inside the
app's network, with its egress policy, private networks and service names, so
you can reach internal services and managed databases from your laptop. All
local connections share one session; stop it with Ctrl-C.

### Run one command as several tasks

`--count N` submits the command as N tasks (2 to 100), each in its own VM.
`{index}` (0 to N-1) and `{count}` in the command are replaced per task, so
each one can take its own shard:

```sh
gregale app exec my-api --count 4 -- bin/backfill --shard {index}/{count}
gregale app exec my-api --count 4 --detach -- bin/backfill --shard {index}/{count}
```

The CLI waits for all of them, prints each task's output under an `[index]`
header, and exits 0 only when every task succeeded, otherwise with the first
failing task's exit code. Ctrl-C cancels the unfinished ones. Each task counts
toward the account's task limits (see the end of [Task history](#task-history)):
tasks past the number that may run at once wait queued and start as earlier
ones finish. If a submission also finds the queue full, the CLI stops, lists
the tasks it already started and exits non-zero, so choose a `--count` that
fits your plan.

### Task history

Every `app exec`, release command and command cron leaves a task record with
its status, exit code and the tail of its output. Read them back, for example
after `app exec --detach`:

```sh
gregale app tasks my-api                         # newest first
gregale app tasks my-api --offset 20             # older page
gregale app tasks show my-api <task-id>          # status, exit code, output tail
gregale app tasks show my-api <task-id> --follow # wait for a detached task, then print its result
gregale app tasks cancel my-api <task-id>        # stop a queued or running task
gregale app tasks retry my-api <task-id>         # run a finished task's command again
```

`retry` submits the same command, shell mode, timeout and output limit as a
new task on the app's current live deployment, so it picks up the latest
release and configuration. It works on finished `app exec` tasks; start an
interactive session again with `app exec -it`.

`--follow` reports each status change and, once the task finishes, prints
its output and exits with the task's exit code, like an attached
`app exec`. The output arrives when the command ends, not line by line.
Ctrl-C stops following; the task keeps running.

The app's dashboard page links to the same history under **View task
history**. Only the tail of the output is kept, up to the task's
`--max-output-bytes`; interactive sessions record the command and exit code,
never the terminal output.

Finished `app exec` and command-cron tasks are deleted, with their output,
after 7 days on Free, 30 on Hobby, 90 on Pro and 180 on Scale. Release
commands and `bindings verify` results are kept, since a deployment's
history refers to them.

Each task runs in its own VM of the app's size, so an account can run only
so many at once: 2 on Free, 4 on Hobby, 10 on Pro and 25 on Scale, counted
across all its apps. `app exec`, interactive sessions, `app cp` and
`app port-forward` count; release commands, command crons and
`bindings verify` probes do not.

Past that number, a batch `app exec` (without `-i`/`-t`) waits with status
`queued` and starts by itself when one of the account's running tasks
finishes, oldest first. A queued task holds no VM and is not billed until it
starts. Up to 10 more can wait on Free, 25 on Hobby, 100 on Pro and 250 on
Scale. Interactive sessions, `app cp` and `app port-forward` never wait:
someone is attached to them, so at the limit they are refused instead.

A task over its limit is refused with `429 plan_limit_app_tasks`, which names
the limit and how many tasks are running or queued; wait for one to finish or
cancel one with `gregale app tasks cancel`.
