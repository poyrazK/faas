# ADR-20261211103408 · Jobs over a bucket prefix: one run per object set, with a run-scoped credential

- **Status:** proposed (owner 2026-12-11: feature chosen over read-only bucket
  mounts, keyless Postgres/Redis bindings and the bucket full-clone proof;
  full scope, preview)
- **Date:** 2026-12-11
- **Amends:** `docs/jobs.md` (one task per input, input manifests), the
  workload credential table of ADR-20261122191423 slice 2 (a credential may
  belong to a job task instead of an app instance), the key scope gate of
  ADR-20261106114500 (a separate write prefix).
- **Beta:** ADR-20261215090000 sets the gate (production journey, load run,
  listing and task-request metrics) for moving the capability to beta.

## Context

A batch job can already run one task per input. Inputs are inline
(`--input ID=REF`) or come from a manifest object in a bucket
(`input_manifest_uri`). This is how customers backfill thumbnails,
re-encode media, re-index documents or re-run a model over a dataset.

Three things stay manual:

1. **Building the list.** Gregale does not list a prefix. The customer
   lists it, filters it and uploads a manifest, then repeats this for every
   backfill.
2. **Size.** A run has at most `JobMaxTasksPerRun` tasks (Hobby 100, Pro
   1,000, Scale 5,000), one per input. A 40,000-object prefix doesn't fit.
3. **Access.** `GREGALE_INPUT_REF` is an opaque string. A job belongs to the
   account, not to an app, and its tasks have no workload identity. So a
   task can reach the bucket only with stored keys that the customer put in
   the job's environment.

Derived objects (ADR-20261207225454) render what a reader asks for, and
upload triggers handle new writes. Neither covers the objects already
there, so jobs over a prefix fill that gap.

## Decision

### 1. A run may name a prefix instead of inputs

`POST /v1/jobs/{name}/runs` accepts `input_prefix`, which can't be combined
with `inputs`, `input_manifest_uri` or `tasks`:

| Field | Meaning |
|---|---|
| `uri` | `obj://<app-id>/<bucket-id>/<prefix>`, the same form as input manifests; the prefix may be empty (whole bucket) |
| `include` | optional key globs, matched against the key relative to the prefix: `*` and `?` stay within one `/` segment, `**` crosses segments; an object is selected when any glob matches |
| `min_size`, `max_size` | optional byte bounds, inclusive |
| `modified_after` | optional RFC 3339 time; objects last modified at or before it are skipped |
| `skip_if_exists` | optional output key template; see §4 |
| `per_task` | objects per task, default 1, at most `api.JobPrefixMaxObjectsPerTask` (1,000) |
| `output_prefix` | optional key prefix in the same bucket that the run's credential may write; see §5 |
| `presign` | when true, the task's object list carries presigned GET URLs |

A job may also store an `input_prefix` (the same fields, plus `incremental`,
see §6). A run that names neither inputs nor a prefix, and whose job stores
one, uses the job's. This is how cron runs get it.

The caller needs `storage:read` (as for input manifests) and must be able to
read the bucket. The bucket must be `ready` and in the caller's account.

### 2. Listing happens after the run is accepted

A prefix run is accepted before anything is listed. Listing 100,000 objects
takes too long to hold an HTTP request open, and cron runs are created by
schedd, which has no object storage provider.

Acceptance writes a `job_prefix_listings` row, not a run. The row reserves
the run's ID and keeps the spec and the run request apid accepted. The
request returns at once: 201 and the run, with `aggregate_status: queued`
and `input_listing.status: listing`. `aggregate_status` keeps the values it
had: SDKs generated before this change reject a value they do not know, so
a new `listing` value would break every released client that lists the
job's runs. Run reads, run lists and cancel understand a run that is still
only a listing. A run list's first page merges such runs in by creation
time and stays at its page size; `next_offset` counts job runs only. The
`job_runs` table and its CHECKs are unchanged: a `listing` status there
would break the N-1 scheduler, and a run with zero tasks breaks
`tasks >= 1`.

apid's prefix lister claims due listings under a 10-minute lease (`FOR
UPDATE SKIP LOCKED`; a lapsed lease is reclaimed). It renews the lease for
every page it lists and every 100,000 objects it writes, and the object
writes check the lease in the same statement, so a second lister never
writes a listing the first still holds. A listing claimed more than five
times fails with `input_listing_failed`. The lister then:

1. Lists the prefix page by page (the provider listing, or the version
   listing on a versioned bucket, §3), applying `include`, the size bounds,
   `modified_after` and the incremental checkpoint (§6). Each provider
   request is recorded like a customer's request. A listing reads at most
   `api.JobPrefixMaxScannedPerRun` (1,000,000) objects before filters.
2. Removes objects whose output already exists (§4).
3. Refuses a selection larger than `api.JobPrefixMaxObjectsPerRun` (Hobby
   1,000, Pro 25,000, Scale 100,000). The listing fails with
   `job_prefix_too_large`, the limit and the observed count. Nothing is
   truncated silently.
4. Writes the selection to `job_run_objects` in key order: `(run_id,
   ordinal, task_index, key, version_id, size, etag, last_modified)`. It
   first deletes what an interrupted attempt wrote.
5. Records the result on the listing: the counts (listed, selected, skipped
   as existing), `listed_at` (when this listing started), and the bucket
   name, endpoint and region a task's SDK uses.
6. Creates the run with `JobRunCreate` under the reserved ID with
   `ceil(n / per_task)` tasks. With `per_task: 1` each task gets the
   object as its input (§5). A run that already exists, from an attempt
   that stopped after this step, is kept.
7. Marks the listing `listed`. With nothing selected it marks the listing
   `empty`, and the run reads as `succeeded` with zero tasks; no run row is
   created. This is the common incremental case.

Every step is idempotent and every write is fenced by the lease, so a
lister that dies mid-way is replaced safely. Between steps 6 and 7 the run
exists but its listing is not yet `listed`. schedd's dispatch keeps such a
run's tasks queued until it is, so no task starts without its objects and
credential. If the listing fails or is cancelled after step 6, the run is
cancelled with it.

The task count still obeys `JobMaxTasksPerRun`: `per_task` must be large
enough, otherwise the listing fails with `job_prefix_too_many_tasks`, and
the error names the `per_task` that would fit. A listing that keeps failing
(provider errors, five attempts with backoff) fails with
`input_listing_failed`. A failed listing reads as a `failed` run with no
tasks. Cancelling a run while it lists marks the listing `cancelled`; the
lister stops at its next page, and if it created the run in the meantime it
cancels it.

A prefix run cannot be submitted as an exclusive (locked) operation. For
the same reason, a job whose schedule is bound to an exclusive operation
policy cannot store a prefix, and a job that stores one cannot be bound:
the policy submits one-task runs that cannot list. A prefix run's failed
inputs can be replayed (amendment 2); a run whose listing didn't finish
can't (`job_prefix_replay_unsupported`).

Listing is not billed. Tasks bill as job tasks do today.

### 3. Versioned buckets pin versions

On a bucket whose versioning is enabled, the lister records each selected
object's current version ID. The task's object list and its
`GREGALE_INPUT_REF` name that version. The run's credential reads it
whatever is current when the task starts. A retry reads the same bytes as
the first attempt. On an unversioned bucket, `version_id` is empty and
tasks read the current object. `docs/jobs.md` says that this object may
have changed since listing.

### 4. Skip objects that already have an output

`skip_if_exists` is a key template with placeholders for the object's key
relative to the prefix:

| Placeholder | For `photos/2024/cat.png` under `photos/` |
|---|---|
| `{key}` | `2024/cat.png` |
| `{dir}` | `2024/` |
| `{name}` | `cat.png` |
| `{stem}` | `cat` |
| `{ext}` | `.png` |

The template must start with a literal prefix of at least one character
before its first placeholder, for example `thumbs/{dir}{stem}.webp`. The
lister lists that literal prefix once and removes every object whose
rendered output key is in it. It doesn't make one HEAD request per object.
A re-run of an interrupted backfill therefore does only the remaining work.

### 5. Tasks read through a run-scoped credential

A job task gets no workload identity and no app binding. Instead, each task
of a prefix run fetches a short-lived S3 credential that covers only its
run:

- **Read:** objects under the run's prefix.
- **Write:** objects under `output_prefix`, and only when one is set.
  Without it the credential is read-only.
- **Bucket:** the run's bucket only.
- **Lifetime:** `api.WorkloadObjectCredentialTTL` (30 minutes). It resolves
  only while the task's attempt still holds its lease on the instance it was
  issued to. A cancelled, finished or reclaimed attempt loses access at the
  gateway's next resolution, without a revoke.

Delivery reuses the AWS container credentials protocol, so unchanged AWS
SDKs pick it up with no Gregale code. At dispatch, schedd adds to the task's
environment (the reserved `GREGALE_` keys cannot be overridden):

| Variable | Value |
|---|---|
| `AWS_CONTAINER_CREDENTIALS_FULL_URI` | `<GREGALE_API_URL>/v1/runtime/job-runs/{run}/tasks/{index}/object-credentials` (amendment 3: guest-init's loopback route, with this URL in `GREGALE_INPUT_CREDENTIALS_URL`) |
| `AWS_CONTAINER_AUTHORIZATION_TOKEN` | the attempt's capability (below) |
| `AWS_ENDPOINT_URL_S3`, `AWS_REGION` | the run's recorded endpoint and region |
| `GREGALE_INPUT_BUCKET` | the bucket's name |
| `GREGALE_INPUT_PREFIX` | the run's prefix |
| `GREGALE_OUTPUT_PREFIX` | the run's `output_prefix`, when set |
| `GREGALE_INPUT_OBJECTS_URL` | `<GREGALE_API_URL>/v1/runtime/job-runs/{run}/tasks/{index}/objects` |
| `GREGALE_INPUT_COUNT` | objects in this task |

With `per_task: 1`, the task also gets the existing `GREGALE_INPUT_ID` (the
object's ordinal) and `GREGALE_INPUT_REF` (`obj://<app>/<bucket>/<key>`,
plus `?versionId=` when pinned), and `GREGALE_INPUT_KEY`. A one-object task
then needs no extra call.

The capability is an HMAC under the scheduler's credential family, as for
job operations. It is computed over its own tag
(`job_prefix_runs.task_capability`), the run, the task index, the instance
and the attempt's lease token. apid
recomputes it and checks the task row: `claimed`, on that instance, lease
unexpired, run not cancelled. AWS SDKs send it as the raw `Authorization`
header; `Bearer` is accepted too. Both runtime routes answer `no-store`.

`GET .../objects` returns the task's objects in order: key, version ID,
size, ETag and last modified. With `presign`, it also returns a presigned
GET URL for each object. apid signs it with a fresh run-scoped credential
of the task, path-style against the public S3 endpoint, so the gateway
meters it and refuses it once the attempt ends. It is valid until that
credential expires (the lease, at most 30 minutes) and never longer than
`api.JobPrefixPresignMaxTTL` (one hour).

A task attempt holds at most `api.JobPrefixMaxLiveTaskCredentials` (64)
live credentials for its bucket, more than an app instance's 8: every AWS
SDK client in a task fetches its own credential, and each presigned object
list signs with a new one. Over the cap the endpoint answers 429
`workload_credential_limit`.

The credential is a row in `object_storage_workload_credentials` with
`job_run_id` and `task_index` set and no `caller_app_id`. A CHECK requires
exactly one of the two callers (added `NOT VALID`, validated by the next
migration). It acts for the bucket's own app (`ManagedAppID`), so it never
reaches bucket settings. Its access key keeps the `GRGW` prefix, so
the gateway's resolution routing is unchanged. The resolve query gains the
job branch described above. A new `write_key_prefix` column carries
`output_prefix`.

### 6. Incremental cron jobs

A job's stored `input_prefix` may set `incremental: true`. Its runs, cron or
manual, then select only objects last modified at or after the job's
checkpoint. The checkpoint is the latest `listed_at` among the listings of
the job's stored prefix (listings with exactly its spec) that ended
`empty`, or `listed` with a run that `succeeded`, after the job's last
checkpoint reset. One-off runs over another prefix do not move it, and
changing the stored prefix resets it. It moves only on success,
so a failed run's objects are offered again. Delivery is at least once: an
object written in the same instant as a listing may be processed twice. A
job without a checkpoint processes the whole prefix on its first run.

`gregale job update --reset-checkpoint` clears the checkpoint.

Cron occurrences of a prefix job follow the job's schedule policy like any
scheduled run. A missed start deadline is recorded as `missed_deadline`.
Under `overlap: skip`, an occurrence is recorded as `skipped_overlap` while
an earlier scheduled run is still listing, queued or running. Under
`overlap: replace`, earlier runs are stopped and earlier listings
cancelled.

### 7. The key scope gate learns a write prefix

`ObjectS3Credential` gains `WriteKeyPrefix`, which only job-task workload
credentials set. When it is set, the gate in `pkg/s3gateway/key_scope.go`
splits by operation:

- **Reads and listings:** GET and HEAD of a key, listings, and a copy's
  source must be under the key prefix or the write prefix.
- **Writes and deletes:** PUT, POST and DELETE of a key, multipart
  operations, a copy's destination, and every key of a bulk delete must be
  under the write prefix.

Credentials without a write prefix are unchanged.

### 8. Surfaces and gating

- **Capability:** `job-object-prefix-runs`, preview, Hobby, Pro and Scale
  (jobs are not on Free). Without it, `input_prefix` is refused with
  `job_prefix_unavailable`.
- **Limits:** `api.JobPrefixMaxObjectsPerRun = [4]int{0, 1000, 25000,
  100000}` and `api.JobPrefixMaxObjectsPerTask = 1000` in
  `pkg/api/limits.go`.
- **API:** `input_prefix` on run creation and on jobs. Runs report
  `input_listing` (status, listed, selected, skipped_existing, listed_at,
  error). Two runtime routes serve objects and credentials.
- **CLI:** `gregale job run <job> --prefix APP/BUCKET/PREFIX [--match G]…
  [--min-size N] [--max-size N] [--modified-after T] [--skip-if-exists T]
  [--per-task N] [--output-prefix P] [--presign]`. App and bucket may be
  names or IDs, or the whole reference an `obj://` URI. (`--match`, because
  `job run --include` already filters collected artifacts.) `gregale job
  update` takes the same flags with `--input-prefix`, plus `--incremental`,
  `--clear-input-prefix` and `--reset-checkpoint`. `job run` without a task
  selection runs over the job's stored prefix.
- **Environment definitions:** a scheduled workload's `schedule.input_prefix`
  (amendment 1).
- **Docs:** `docs/jobs.md` gets a "Jobs over a bucket prefix" section.
- **Journey:** `TestJobOverBucketPrefix` uploads objects, runs a
  job with `skip_if_exists` and an output prefix, checks the outputs and
  that the run's credential cannot write outside the output prefix, re-runs
  and checks that nothing is redone.

Replaying a prefix run's failed inputs was refused at first
(`job_prefix_replay_unsupported`); amendment 2 adds it.

## Consequences

- A backfill is one command. The customer builds no manifest and puts no
  stored key in the job.
- A prefix run can hold up to 100,000 objects on Scale, in up to 5,000
  tasks.
- The new credential path is narrow: one bucket, the run's prefixes, and
  only the live attempt. A leaked token or key stops working when the
  attempt ends.
- `object_storage_workload_credentials.caller_app_id` becomes nullable. An
  N-1 gateway's resolve query requires an app, so it refuses job
  credentials (fails closed) until the control plane is upgraded. Deploy
  order is data, then control plane.
- schedd's cron path writes a listing, not a run, for a job with a stored
  prefix, as it already writes scheduled runs. The listing's ID is derived
  from the occurrence, so a tick retried before the cursor advanced finds
  the same listing. A run stays a listing until apid lists it, so apid
  being down delays cron prefix runs but doesn't lose them. Scheduled
  prefix runs do not carry the occurrence metadata that ordinary scheduled
  runs record (`scheduled_for`); amendment 1 adds it.
- A task needs `GREGALE_API_URL`; a scheduler without one refuses to start
  a prefix run's tasks (`job_prefix_context_unavailable`).

## Alternatives considered

- **Use the app's binding.** Rejected, because job tasks have no app and no
  workload identity. Only GitOps jobs carry bound secrets, and those are
  stored keys.
- **Presigned URLs only.** Kept as `presign`, but tasks could not list or
  write, so it can't be the only path.
- **Synchronous listing in the request.** Rejected: 100 provider pages for a
  large prefix, and schedd can't list for cron runs.
- **One HEAD per object for `skip_if_exists`.** Rejected, because a listing
  of the output prefix is one request per 1,000 keys.

## Amendment 1 (2026-12-12) · A GitOps schedule may name a prefix

Owner, 2026-12-12: declarative prefixes go in the GitOps environment
definition, not in an app's `gregale.yaml`. Apps don't declare jobs; the
only declarative job is a scheduled workload of an environment definition
(ADR-20261017190802).

1. **Shape.** `EnvironmentJobSchedule` gains `input_prefix`:

   | Field | Meaning |
   |---|---|
   | `bucket` | the bucket's name (required) |
   | `workload` | the workload whose app owns the bucket, declared in the same definition; default, the scheduled workload itself |
   | `scope` | the bucket's scope in that app; default the environment's slug, the scope gregale.yaml gives an environment deploy's buckets |
   | `prefix` | key prefix; empty lists the whole bucket |
   | `include`, `min_size`, `max_size`, `modified_after`, `skip_if_exists`, `per_task`, `output_prefix`, `presign`, `incremental` | as in §1 and §6 |

   The definition compiler validates it with the same rules as the API.
   It belongs to `schedule`, so it freezes with the schedule in the
   workload intent and changes in the same plan field.

2. **Resolution.** A bucket is unique per owning app, scope and name.
   When the controller creates or updates the managed Job, it resolves
   `workload` through the environment's workload identities and the bucket
   by (app, scope, name), then upserts the Job's stored prefix in the same
   transaction. A missing workload or bucket, or a bucket in another
   account or not `ready`, doesn't fail the apply: the bucket is often
   created by the deploy that follows it (a new workload's app is created in
   the apply itself), and failing would roll that app back. The Job then
   has no stored prefix. Graph activation, which runs after the
   candidates deployed, resolves the prefix again in its transaction; the
   graph doesn't activate until it resolves and the stored prefix equals
   the intent. Removing `input_prefix` deletes the stored prefix. The preview capability is
   checked when a listing runs (§8): without it, scheduled listings fail
   with `job_prefix_unavailable`.

3. **Scheduled prefix runs record their occurrence.** A scheduled listing
   keeps the occurrence's `scheduled_for` and schedule revision. Before
   the lister marks the listing `listed` it records a `schedule_occurrences`
   row linked to the run, so the existing trigger moves the occurrence with
   the run; schedd doesn't dispatch a prefix run's tasks before its listing
   is `listed` (§2), so the occurrence exists before the run can start. The
   linked occurrence starts at the run's current status, because a run
   cancelled before the link never changes status again. An `empty`
   listing records a `succeeded` occurrence without a run, after the
   listing commits as empty (a listing that fails to finish may be retried
   and find objects); a failed or cancelled one records `failed` or
   `cancelled`. Scheduled listings
   carry the Job's environment overrides as the run's, as ordinary
   scheduled runs do.

4. **GitOps checks accept a prefix run.** A managed Job whose intent has
   `input_prefix` is ready only if its stored prefix equals the resolved
   intent. Dispatch (§6 of ADR-20261017190802) and the scheduled-run
   serving proof (`environment_workload_scheduled_job_acks`) accept, for
   that Job only, a run with one or more tasks and an input digest,
   provided the run is the `listed` listing of the Job's current stored
   prefix. Input manifests stay refused. Every other condition is
   unchanged.

5. **Consequences.** A release whose scheduled prefix Job has nothing to
   process can't prove serving until a scheduled run selects at least one
   object, because the proof needs a run. Customers with an empty bucket
   should drop `incremental` or seed an object for the first run.

## Amendment 2 (2026-12-13) · Replaying a prefix run's failed inputs

`POST /v1/jobs/{name}/runs/{id}/replay-failed` (`gregale job replay`) now
accepts a prefix run. It replays what the source run selected, not what the
prefix holds now:

1. **The replay reuses the source's listing.** In the transaction that
   creates the replay run and its tasks (failed, timed-out, OOM-killed and
   cancelled ones, as for any replay), the store copies the source's listing
   to the replay: same spec, bucket, endpoint, region and versioning,
   `trigger_kind` `manual`, no occurrence, finished as `listed` with the
   source's `listed_at`. It copies the objects of the replayed tasks,
   with their version IDs, under the replay's task indexes. The lister never
   sees the replay, and dispatch, task objects and task credentials read it
   like any listed run. Objects aren't listed again, and `skip_if_exists`
   isn't checked again; a task that must not redo finished work checks its
   own output.
2. **Checkpoint.** The replay's listing keeps the source's `listed_at`, so
   when the replay succeeds an incremental job's checkpoint (§4) moves to
   the time the source listed, which is where the source would have moved
   it had it succeeded. A replay never moves it past objects the source
   didn't see.
3. **Refusals.** The replay needs the preview to be enabled for the account and the
   caller's key to reach the listing's bucket, as a new prefix run does. A
   run whose listing didn't finish `listed` (it failed, was cancelled, or
   found nothing) has no inputs to replay and is refused with
   `job_prefix_replay_unsupported`. Every other replay rule (terminal source,
   same ready image, plan limits) is unchanged.
4. **No schema change.** The replay is a listing row and object rows of the
   existing tables.

## Amendment 3 (2026-12-18) · The credential is served on loopback

The prod beta journey (2026-12-18) failed its first task: the AWS CLI
refused `AWS_CONTAINER_CREDENTIALS_FULL_URI` with "Unsupported host
'api.gregale.dev'. Can only retrieve metadata from a loopback address or one
of these hosts: 169.254.170.2, 169.254.170.23, fd00:ec2::23, localhost".
botocore (Python SDK and AWS CLI) accepts only loopback or AWS's own hosts
for container credentials, whatever the scheme; the Go and JavaScript SDKs
accept any https host, which is why the unit and integration tests passed.

1. **Env.** schedd now sets `AWS_CONTAINER_CREDENTIALS_FULL_URI` to
   `http://127.0.0.1:2773/v1/credentials/job-task` and puts the public
   `.../object-credentials` URL in `GREGALE_INPUT_CREDENTIALS_URL` (reserved,
   like every `GREGALE_INPUT_` key). `AWS_CONTAINER_AUTHORIZATION_TOKEN` is
   unchanged.
2. **Guest-init.** A job VM whose environment names
   `GREGALE_INPUT_CREDENTIALS_URL` (https only) starts a loopback listener on
   `127.0.0.1:2773`, the address keyless bindings use in app VMs, serving
   that one route. It forwards the request's `Authorization` header to the
   public URL and relays apid's status and body; it holds no secret, caches
   nothing and adds no identity, so the task can do nothing through it that
   it could not do with the token it already has. Other jobs start no
   listener. A listener that cannot start fails the attempt as `infra`
   (retried).
3. **Release order.** The env change ships with schedd (control plane) and
   the listener with guest-init (runtime), which deploys last; until the
   runtime converges a prefix task gets a refused connection on loopback.
   The capability stays off (one internal account) until the release that
   carries both has converged and the journey has passed.
4. **No apid or schema change.** The public route, its capability check and
   its metrics are unchanged.
