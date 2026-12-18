# Jobs

For multi-step work that waits for time or events between steps, use durable
workflows: [code-first](code-workflows.md) (ordinary async functions) or
[declarative](event-driven.md#durable-workflow-waits) (steps in
`gregale.yaml`).

## How jobs run

Jobs are bounded run-to-completion workloads. Create a job from an OCI image
reference, then dispatch one or more tasks; each run retains task status and
logs ([log retention](#log-retention)). A newly created or image-updated job is `pending` until Gregale has
pulled and prepared its image. Tasks stay queued until the image is `ready`;
pull and build failures show as `image_materialization_status=failed` with an
actionable error. A terminal image failure marks any queued tasks failed and
settles their runs; new runs are rejected until `image_ref` is updated and the
image prepares successfully. Gregale retries bounded pull and build failures.

`ram_mb` is the memory each task's VM gets. Omit it (or send 0) for the
256 MB default; an explicit value must be at least 64 MB (the smallest guest
that boots) and at most your plan's Job limit (Hobby 512 MB, Pro 2048 MB,
Scale 4096 MB).

Image pulls may use account-owned private-registry credentials configured with
`gregale job registry`; passwords are sealed at rest and never returned by
the API.

A job task has the same outbound network as an app: it resolves names
through Gregale's resolver and connects to what it resolved on ports 80 and
443, under your account's egress
allowlist and the platform denylist. Connections to a bare IP address that
was never resolved are refused, as for apps.

Cancelling a task while its job VM is still starting also cancels that boot; a
late boot result cannot start a runnable VM after cancellation.

The first execution on a host can take longer while the image fills that
host's cache. Job tasks use their own timeout during this phase, not the
shorter app cold-boot limit.

## Common commands

Each command is explained in the sections below.

```bash
# Create a job, then run it as 10 tasks, 3 at a time
gregale job create nightly --image registry.example/nightly@sha256:DIGEST --timeout 900 --retries 2
gregale job run nightly --tasks 10 --parallelism 3

# Replace the command's arguments for one run
gregale job run nightly --tasks 10 --parallelism 3 --arg=--dataset --arg=2026-09

# One task per input, inline or from a manifest in object storage
gregale job run nightly --parallelism 2 --input=shard-a=s3://my-bucket/a --input=shard-b=s3://my-bucket/b
gregale job run nightly --parallelism 2 --input-manifest-uri=obj://APP_ID/BUCKET_ID/inputs.json --input-manifest-sha256=sha256:DIGEST

# Start any time inside a window, when capacity is free
gregale job run nightly --tasks 20 --flexible --eligible-at=2026-10-01T00:00:00Z --latest-start-at=2026-10-01T04:00:00Z

# Run on a schedule, change it, or stop scheduling
gregale job create nightly-export --image registry.example/exporter:v1 --schedule "0 3 * * *" --timezone Europe/Istanbul
gregale job update nightly-export --schedule "30 3 * * *"
gregale job update nightly-export --unschedule

# Inspect runs, tasks and attempts
gregale job runs nightly
gregale job tasks nightly RUN_ID
gregale job attempts nightly RUN_ID 0

# Retry one failed task, or rerun every failed input as a new run
gregale job retry nightly RUN_ID 0
gregale job replay nightly RUN_ID

# Get a task's artifact and output
gregale job artifact get nightly RUN_ID 0 result
gregale job logs nightly RUN_ID 0 [--max-bytes N]
```

## Schedules

`--schedule` makes a job recurring: Gregale creates one single-task run at
each matching cron boundary, using UTC unless `--timezone` names an IANA
timezone. A scheduled run snapshots the job's image, command, environment,
retry/resource settings, and failure rules when it fires. Pausing a job stops
new scheduled runs without cancelling existing runs. Editing the schedule or
schedule policy starts a new schedule revision.
`--unschedule` returns the job to batch-only operation.

Use `--schedule-policy` to set the per-schedule overlap, first-start deadline,
and recovery behavior for recurring Jobs and deployment-command Crons. For
example:

```bash
gregale job create customer-sync --image registry.example/sync:v1 \
  --schedule '*/5 * * * *' --timezone UTC \
  --schedule-policy '{"version":1,"overlap":"skip","start_deadline_seconds":120,"missed_runs":"skip"}'
```

### Overlap, start deadline and missed runs

`overlap` is scoped to occurrences from this job. `allow` admits another run,
`skip` durably records the nominal time and skips it while an earlier scheduled
run is queued or running, and `replace` asks Gregale to stop the prior run
before admitting its replacement. A replacement is admitted only after the
prior VM stop is confirmed. `start_deadline_seconds` limits how late the first
task may start; the deadline no longer applies after any partition has started.
On scheduler recovery, `missed_runs=coalesce_latest` records older due times
as coalesced and considers the newest due time, while `skip` records stale due
times without creating runs. These decisions retain their policy snapshot and
reason and can be inspected with `gregale job occurrences <name>` or
`GET /v1/jobs/{name}/occurrences`. Command Crons expose the same occurrence
history with `gregale cron occurrences <id>` and
`GET /v1/crons/{id}/occurrences`. HTTP request Crons also accept schedule
policies and explicit failure rules. An HTTP handler can return a bounded
business outcome code in `X-Gregale-Outcome-Code`; Gregale applies only the
configured code mapping and does not infer business retry safety from HTTP
status. A missing completion receipt follows `uncertain_outcome`, and an
explicit retry uses the account plan's finite durable invocation retry budget.
Occurrence history includes the last `outcome_code` and `work_decision`.

## Failure rules and outcome codes

Failure rules classify how a task or Cron occurrence ended (a failed exit, or a mapped outcome code even when the command exits zero) and decide whether to retry it, fail it for good, or hold it when the outcome is unknown. They apply to Jobs, command Crons and HTTP request Crons.

### HTTP request Crons

For example, retry an explicitly reported transient result, stop on invalid
customer data, and hold a request whose completion receipt was lost:

```json
{
  "version": 1,
  "rules": [
    {"outcome_codes": ["upstream_unavailable"], "action": "retry"},
    {"outcome_codes": ["invalid_record"], "action": "fail_partition"}
  ],
  "unmatched_failure": "fail_partition",
  "uncertain_outcome": "hold"
}
```

Return the corresponding code from the scheduled HTTP handler:

```http
HTTP/1.1 200 OK
X-Gregale-Outcome-Code: upstream_unavailable
```

Configure these rules with `gregale cron create --failure-rules JSON` or
`gregale cron update --failure-rules JSON`. Exit-code matchers remain
specific to command Crons and Jobs.

### Command Crons

Command Crons use one task per occurrence and select the app's live deployment
when the occurrence is admitted. Their result manifest can also carry a
structured `outcome_code`, which is evaluated with the same explicit failure
rules as a job task:

```bash
gregale cron create --app customer-api --schedule '*/5 * * * *' \
  --command /app/bin/synchronize --schedule-policy \
  '{"version":1,"overlap":"replace","start_deadline_seconds":120,"missed_runs":"coalesce_latest"}'
gregale cron occurrences CRON_ID
```

Cron overlap is scoped to that Cron. `replace` first requests cancellation of
the previous command task and waits for its worker to confirm teardown before
admitting the new occurrence. A queued task is cancelled immediately; a task
that is restoring or running remains active until its lease owner acknowledges
the stop. Exit-code failure rules apply to command Crons; their bounded retry
budget is per occurrence. Set the retry budget and classifier on the Cron:

```bash
gregale cron update CRON_ID --retry-max 3 --failure-rules \
  '{"version":1,"rules":[{"exit_codes":[65],"action":"fail_partition"}],"unmatched_failure":"retry","uncertain_outcome":"hold"}'
```

### Job failure rules

Retry classification can be explicit and run-scoped. Define exit-code
mappings or structured application outcome codes, plus the action for
unmatched confirmed failures:

```bash
gregale job update customer-sync --failure-rules \
  '{"version":1,"rules":[{"exit_codes":[65],"action":"fail_partition"},{"outcome_codes":["invalid_record"],"action":"fail_partition"},{"outcome_codes":["upstream_unavailable"],"action":"retry"}],"unmatched_failure":"retry","uncertain_outcome":"hold"}'
```

`retry` leaves the partition eligible for its remaining attempts;
`fail_partition` retains its outcome and excludes it from automatic retries.
When a Job partition classified `retry` has no attempt left, its final
attempt records `dead_letter` (reason `retry_budget_exhausted`) and the run's
dead-letter count rises. A retry Gregale cannot run, because the run is
interactive or owned by an operation, or the Job's image changed since the
run started, records `dead_letter` (reason `retry_refused`) the same way.
Either way the partition has failed permanently, so `--fail-fast` stops the
run. `gregale job retry` refuses a partition past its
retry budget; re-run its input with `gregale job replay JOB RUN_ID`.
For a command Cron, the bounded retry budget is per occurrence; for a Job, it
is per partition. `gregale cron runs CRON_ID --run TASK_ID` shows the reported
outcome code and saved work decision.
Outcome codes use lowercase letters, digits, `_`, `-`, or `.` and are limited
to 64 bytes. A mapped outcome code is authoritative even if the command exits
zero, so the application can report a permanent record rejection or a
retryable upstream failure without overloading process exit codes. To report
one, write it in the result manifest before the job or command-Cron command
exits:

```bash
tmp="${GREGALE_OUTPUT_MANIFEST_PATH}.tmp"
printf '%s\n' '{"version":1,"artifacts":[],"outcome_code":"invalid_record"}' > "$tmp"
mv "$tmp" "$GREGALE_OUTPUT_MANIFEST_PATH"
```

### Unmapped and uncertain outcomes

An unmapped outcome code does not change a successful exit; on a failed exit,
the exit-code rule or `unmatched_failure` decides. HTTP status matchers are not
available on the scheduled-work execution path.
`uncertain_outcome=hold` preserves a missing completion receipt for
reconciliation; `retry` consumes the remaining bounded retry budget and may
repeat the command, so use it only when the workload is safe to execute again.
For Jobs, the uncertain decision is retained in that partition's attempt
history. For command Crons, it is retained on the occurrence task and an opted-in
retry stays within the same occurrence. A run may override its definition's
failure rules with `jobs run <name> --failure-rules JSON`. Gregale preserves the
stable input identity and confirmed task outcome, so `jobs replay-failed`
creates work only for unsuccessful partitions. Tasks still need idempotent
side effects because a lost completion receipt cannot establish whether the
external operation committed.

## Tasks and parallelism

`--tasks` is the total queued batch size; it may exceed `--parallelism` and
the account live-job limit. Only claimed tasks create VMs. Each claim checks
the run parallelism and account live limit atomically across scheduler replicas;
remaining tasks stay queued until capacity opens.

### Arguments and task environment

`--arg` may be repeated to replace the job command's arguments for one run.
The executable stays the same. The API accepts `arguments: []` to remove all
trailing arguments. Each new run captures its effective command, image
reference and digest, artifact key, RAM, merged environment, retry budget,
and task timeout, so those values remain stable in run history. A run created
while its image is pending binds the matching artifact when it becomes ready.
A task receives `GREGALE_RUN_ID`, `GREGALE_TASK_INDEX` (zero-based),
`GREGALE_TASK_ATTEMPT` (one-based), and `GREGALE_TASK_COUNT` in its environment.
`GREGALE_PARTITION_INDEX` and `GREGALE_PARTITION_COUNT` expose the same stable
partition identity to images that use those names.
Gregale sets these values after job and run environment overrides are merged.
Run environment overrides must use valid customer variable names and fit the
account plan's variable count and value size limits; the `GREGALE_` prefix is
reserved for platform identity.

### One task per input

An ordered `inputs` array in `POST /v1/jobs/{name}/runs`, or repeated CLI
`--input ID=REF`, creates one task per entry. The stable zero-based task index
and unique `input_id` are retained on the task record across retries.
The run records manifest version `1` and a SHA-256 digest of the ordered input
array; numeric fan-out runs use version `0`.
`GREGALE_INPUT_ID` and `GREGALE_INPUT_REF` identify the assigned input inside
the guest. Gregale treats the reference as an opaque string; the image must
have its own access to the referenced data. Numeric `--tasks` runs remain
available when input binding is unnecessary.

### Input manifests

For larger input sets, the runs API accepts `input_manifest_uri` and
`input_manifest_sha256` instead of an inline `inputs` array. The URI must be
an account-readable `obj://<app-id>/<bucket-id>/<key>` object containing the
same JSON array of input bindings. Gregale verifies the exact object bytes
against the supplied SHA-256 and enforces a 16 MiB manifest limit and the
plan's task limit. The run retains the source URI, source checksum, and the
canonical digest of its validated inputs. Entry order determines task index.
For the CLI digest, use `sha256:` followed by the lowercase hex SHA-256 of the
manifest file's exact bytes. `--input-manifest-uri` and
`--input-manifest-sha256` must be supplied together and cannot be combined
with `--tasks` or inline `--input` values.

## Jobs over a bucket prefix

> Preview (`job-object-prefix-runs`), on Hobby, Pro and Scale.

A run can process every object under a bucket prefix. You don't build a
list, and you don't put storage keys in the job:

```sh
gregale job run thumbnails --prefix my-app/uploads/images/ \
  --match '**/*.jpg' --skip-if-exists 'thumbs/{dir}{stem}.webp' \
  --output-prefix thumbs/
```

`--prefix` takes `APP/BUCKET/PREFIX`, where the app and bucket may be
names or IDs, or an `obj://<app-id>/<bucket-id>/<prefix>` URI. The prefix
may be empty, which selects the whole bucket. The run is accepted at once
as `queued`, with `input_listing.status` `listing`, and has no tasks yet.
Gregale then lists the prefix and creates one task
per object. Use `--per-task N` (at most 1,000) to group objects into fewer
tasks. `gregale job runs` shows what the listing selected.

| Flag | Selects |
|---|---|
| `--match GLOB` | keys matching any glob, relative to the prefix: `*` and `?` stay within one `/` segment, `**` crosses segments |
| `--min-size N`, `--max-size N` | objects within these byte bounds |
| `--modified-after T` | objects last modified after this RFC 3339 time |
| `--skip-if-exists TEMPLATE` | objects whose output key doesn't exist yet |

A skip template names an object's output. It uses the object's key relative
to the prefix: `{key}` (`2024/cat.png`), `{dir}` (`2024/`), `{name}`
(`cat.png`), `{stem}` (`cat`) and `{ext}` (`.png`). It must start with a
literal prefix, such as `thumbs/`. Re-running an interrupted backfill then
does only the work that remains.

A run selects at most 1,000 objects on Hobby, 25,000 on Pro and 100,000 on
Scale. Its tasks must also fit the plan's tasks per run. A larger selection
fails the run with the limit and the count it saw, and nothing is truncated.
If too many tasks is the problem, the error names the `--per-task` that
fits. `gregale job replay` reruns a prefix run's failed tasks over the
objects the run selected; it doesn't list the prefix again. To pick up new
objects, run the prefix again with `--skip-if-exists`.

### Reading and writing the objects

Each task gets a short-lived S3 credential that covers only its run. It
reads objects under the prefix, and it writes only under `--output-prefix`;
without an output prefix it is read-only. It stops working when the task's
attempt ends, whether the attempt finished, was cancelled or was retried.
AWS SDKs and the AWS CLI pick the credential up with no code:

| Variable | Value |
|---|---|
| `AWS_CONTAINER_CREDENTIALS_FULL_URI`, `AWS_CONTAINER_AUTHORIZATION_TOKEN` | where the SDK fetches the credential, and the token for this attempt |
| `GREGALE_INPUT_CREDENTIALS_URL` | the public credential URL behind the SDK's loopback one (`http://127.0.0.1:2773/...`), for clients that are not AWS SDKs |
| `AWS_ENDPOINT_URL_S3`, `AWS_REGION` | the Gregale S3 endpoint |
| `GREGALE_INPUT_BUCKET`, `GREGALE_INPUT_PREFIX` | the bucket name and prefix |
| `GREGALE_OUTPUT_PREFIX` | the output prefix, when set |
| `GREGALE_INPUT_OBJECTS_URL` | this task's objects (send the token as the `Authorization` header) |
| `GREGALE_INPUT_COUNT` | how many objects this task has |

With one object per task, `GREGALE_INPUT_KEY` is its key, and
`GREGALE_INPUT_ID` and `GREGALE_INPUT_REF` name it as for other inputs:

```sh
aws s3 cp "s3://$GREGALE_INPUT_BUCKET/$GREGALE_INPUT_KEY" in.jpg
convert in.jpg -resize 256x256 out.webp
aws s3 cp out.webp "s3://$GREGALE_INPUT_BUCKET/thumbs/$(basename "${GREGALE_INPUT_KEY%.*}").webp"
```

`GREGALE_INPUT_OBJECTS_URL` returns the task's objects in key order: key,
version ID, size, ETag and last modified. With `--presign`, each object also
has a presigned GET URL. It lasts as long as the task's credential, and
never more than an hour.

On a bucket with versioning enabled, the listing records each object's
version. The task's objects name that version, so a retry reads the same
bytes as the first attempt. On an unversioned bucket a task reads the
current object, which may have changed since the listing.

### A job that keeps a prefix

A job can store its prefix, so `gregale job run NAME` and its schedule run
over it:

```sh
gregale job update ingest --input-prefix my-app/drops/incoming/ --match '*.csv' --incremental
```

With `--incremental`, a run selects only objects modified since the job's
last successful run over its stored prefix. A run that fails or is
cancelled doesn't move that checkpoint, so its objects are offered again;
neither does a one-off `--prefix` run over another prefix. Changing the
stored prefix starts a new checkpoint. An object written in the same
instant as a listing may be processed twice. `--reset-checkpoint` makes
the next run list the whole prefix, and `--clear-input-prefix` removes the
stored prefix.

Scheduled runs of such a job follow its schedule policy: with
`overlap: skip`, an occurrence is skipped while an earlier scheduled run
is still listing or running. A job whose schedule is bound to an exclusive
operation policy cannot store a prefix. Each scheduled occurrence appears
in the schedule's history: an occurrence with nothing to process is
recorded as succeeded without a run.

### A prefix in an environment definition

A scheduled workload of a GitOps environment definition can name the
prefix under `schedule.input_prefix`, by bucket name rather than by ID:

```yaml
workloads:
  thumbs:
    runtime: { execution_mode: job }
    schedule:
      cron: "*/15 * * * *"
      input_prefix:
        workload: web        # the workload whose app owns the bucket; default: this one
        bucket: uploads
        prefix: incoming/
        include: ["**/*.jpg"]
        skip_if_exists: thumbs/{key}
        output_prefix: thumbs/
        incremental: true
```

It takes the same fields as `--prefix` and the stored prefix, plus
`workload` and `scope` (the bucket's scope, the environment's slug
unless set: that is the scope gregale.yaml creates an environment's
buckets in). `workload` must name a workload of the definition.
Gregale resolves the bucket when the environment's workloads have
deployed. The release doesn't activate until the bucket resolves. It
reports serving after a scheduled prefix run succeeds, so a schedule
whose bucket stays empty doesn't reach serving. See
[environment GitOps](environment-gitops.md).

## Flexible start windows

`--flexible` accepts a start window of at most 24 hours. `--eligible-at`
defaults to the time the run is accepted; `--latest-start-at` is required.
Standard queued tasks have dispatch priority. Flexible tasks become eligible
within their window when capacity is available. Each compute node reserves
capacity for one 512 MB, one-vCPU app wake before admitting flexible work.
Gregale cancels each task
that has not started by the latest-start time and retains its task record with
an expiry message; running tasks keep their normal timeout. The latest-start
time is an admission limit, not a completion deadline. Flexible runs currently
use the same pricing as standard runs. Scheduler metrics record starts,
deferrals, expiry, and queue duration; usage minutes retain run ID and
execution class so billing can be reviewed before any rate change.

## Continue or fail fast

Runs use `continue` failure policy by default: other eligible tasks continue
after one task exhausts its retries. `--fail-fast` cancels tasks that have not
started once a task fails permanently; tasks already running may finish. The
run and task records retain each successful or failed input outcome.

## Results and artifacts

For structured results, the task writes a JSON manifest to the path in
`GREGALE_OUTPUT_MANIFEST_PATH` before exiting:

```json
{"version":1,"artifacts":[{"name":"result","uri":"s3://my-results/shard-a.parquet","size_bytes":1234,"sha256":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}],"outcome_code":"processed"}
```

Gregale validates the bounded manifest and retains it on the task record;
`GET /v1/jobs/{name}/runs/{id}/tasks` returns `output_manifest` for successful
tasks. The optional `outcome_code` is retained for both successful and failed
attempts and is visible in task and attempt inspection. Failed tasks may report
an outcome code but cannot publish artifacts. Artifact bytes stay in the object
store chosen by the image. The image must upload them and provide the checksum
before writing the manifest. An invalid manifest causes the task attempt to
fail, so it follows the configured retry policy. For an `obj://` artifact, call
`GET /v1/jobs/{name}/runs/{id}/tasks/{index}/artifacts/{artifact}/download`.
Gregale verifies the current object's size and SHA-256, then returns a
five-minute signed URL. The caller needs job and storage read access. Check
the downloaded checksum too, because an object can change after verification.
`gregale job artifact get` prints the signed URL and expected digest; add
the global JSON output option to retrieve the full signed request, including
headers and expiry.
Missing objects return 404; an object whose current bytes disagree with the
manifest returns 422.
External `s3://` and `gs://` artifacts remain customer-managed references.

## Editing a job during a run

Job definitions cannot be edited or deleted while a run has queued or claimed
tasks. This prevents customer edits from changing the image reference, command,
environment, resource limits, or retry policy mid-run. Cancel the run or wait
for it to finish before updating the job.

## Retries and replay

Keep tasks idempotent and write checkpoints outside the VM if a retry must
resume work. Set a timeout and retry budget that match the downstream service,
and use the job run id as the correlation id in application logs. Failed runs
remain inspectable; `jobs retry` re-queues one failed task while its retry
budget remains, preserving the run history and applying capped backoff.
`GET /v1/jobs/{name}/runs/{id}/tasks/{index}/attempts` lists the immutable
outcome of each completed attempt; its output follows the
[log retention](#log-retention) below. To rerun failed, timed-out, OOM, or cancelled
inputs from a terminal run, call
`POST /v1/jobs/{name}/runs/{id}/replay-failed`. This creates a linked standard
run with a fresh attempt budget. Each replay task includes `source_task_index`
so its original input can be traced. A prefix run's replay reruns the
objects its failed tasks had. Replay runs the source run's captured command and settings, not
the job's current ones: after `gregale job update --command` fixes a failing
command, start a new run with `gregale job run`. `gregale job replay --dry-run`
shows the command a replay runs. Replay requires the current ready job
image to match the source image reference and resolved digest. A legacy run
without a captured digest cannot be replayed. Cancel a run
when its work is no longer useful.

### Boot failures and expired leases

A VM boot failure before your command starts also consumes one configured
retry. The next attempt waits for the same capped backoff; when retries are
exhausted, the task records an `infra` error explaining that the image
artifact or VM boot path needs attention. A task with `--retries 0` therefore
fails after its first unsuccessful boot instead of creating VMs indefinitely.
An expired task lease follows the same bounded retry policy and becomes a
dead-lettered timeout if no attempts remain; it is never counted as a
customer cancellation.

## Waiting from scripts

For scripts, `gregale --json job wait JOB RUN_ID` and `job run JOB --tasks 1
--wait` preserve their run receipts on stdout and report local wait failures as
structured Problems on stderr. Timeout (`124`) and Ctrl-C (`130`) leave the run
unchanged. Use `recovery.inspect_command` or `recovery.resume_command` to inspect
or continue waiting for that exact run; a `latest` selection is pinned to its
UUID. See [Job wait recovery](cli-config.md#job-wait-recovery) for fields and
polling-error exit codes.

Image preparation has the same structured diagnostics for `job get JOB
--wait-ready` and `job run JOB --tasks 1 --wait-ready`. Its recovery identifies
the image-wait phase and reports `submitted: false`; following its commands
only reads readiness and never submits the deferred run. Compare the recorded
image selection with the current Job before starting a fresh readiness wait.
See [image-readiness recovery](cli-config.md#job-image-readiness-recovery).

## Task output

`jobs logs` returns a 64 KiB tail by default. Pass `--max-bytes N` (up to
1 MiB) to retrieve a larger tail when the response is truncated. Pass
`--follow` (`-f`) to stream a task's output while it runs: the stream waits
while the task is queued, follows each retry attempt in turn, and ends when
the task finishes.

If the live stream disconnects, the CLI reconnects up to three times, waiting
1, 2 and 4 seconds. This also applies to live output from `gregale run --image`.
Already printed lines are suppressed, and stdout/stderr routing is preserved.
Reconnecting does not submit or retry the Job. Ctrl+C stops following and any
pending reconnect immediately, with exit code 130.

If the task changed attempts while disconnected, the retained window lost
unseen lines, or the resumed stream cannot identify its attempt, the CLI warns
that output may be incomplete and prints the stored-output recovery command.
Older streams without VM/sequence metadata keep their existing behavior and
are not replayed after printing output. A missing live-stream endpoint still
uses the existing stored-output fallback for image runs.

## Log retention

Gregale keeps a task's output, the last 1 MiB of its combined stdout and
stderr for each attempt, for your plan's log retention after the run
finishes: 1 day on Free, 7 days on Hobby, 30 on Pro, 90 on Scale, the same
window as an app's [archived logs](logs.md#retention). Then the output is
deleted. The run, its tasks and their attempts stay, with statuses, exit
codes, errors, timings and output artifacts; their `log_content` is empty
and `truncated` (`log_truncated` on attempts) is true, which tells deleted
output apart from a task that wrote nothing. A retried task that reopens a
run starts its window again when the run finishes again. Write output you
need for longer to object storage from the task itself.
