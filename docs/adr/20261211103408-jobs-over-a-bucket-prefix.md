# ADR-20261211103408 · Jobs over a bucket prefix: one run per object set, with a run-scoped credential

- **Status:** proposed (owner 2026-12-11: feature chosen over read-only bucket
  mounts, keyless Postgres/Redis bindings and the bucket full-clone proof;
  full scope, preview)
- **Date:** 2026-12-11
- **Amends:** `docs/jobs.md` (one task per input, input manifests), the
  workload credential table of ADR-20261122191423 slice 2 (a credential may
  belong to a job task instead of an app instance), the key scope gate of
  ADR-20261106114500 (a separate write prefix).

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

A prefix run is created with status `listing` and no tasks. The request
returns at once (201, the run, `status: listing`). Listing 100,000 objects
takes too long to hold an HTTP request open, and cron runs are created by
schedd, which has no object storage provider.

apid's prefix-run lister claims `listing` runs under a lease (one at a time
per run, retried with backoff on provider errors) and then:

1. Lists the prefix page by page (`ObjectV2Lister`, or the version lister
   on a versioned bucket, §3), applying `include`, the size bounds,
   `modified_after` and the incremental checkpoint (§6).
2. Removes objects whose output already exists (§4).
3. Refuses a selection larger than `api.JobPrefixMaxObjectsPerRun` (Hobby
   1,000, Pro 25,000, Scale 100,000). The run fails with
   `job_prefix_too_large`, the limit and the observed count. Nothing is
   truncated silently.
4. In one transaction:
   - writes the selection to `job_run_objects`, in key order, `(run_id,
     ordinal, task_index, key, version_id, size, etag, last_modified)`;
   - creates `ceil(n / per_task)` tasks;
   - records `input_listed_at`, the counts (listed, selected, skipped as
     existing) and the endpoint and region a task's SDK uses;
   - moves the run to `queued`.

   With nothing selected, the run moves straight to `succeeded` with zero
   tasks, which is the common incremental case.

The task count still obeys `JobMaxTasksPerRun`: `per_task` must be large
enough, otherwise the run fails with `job_prefix_too_many_tasks`, and the
error names the `per_task` that would fit. A failed listing fails the run
(`input_listing_failed`) with no tasks. Cancelling a run while it is
`listing` stops the lister at its next page.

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
| `AWS_CONTAINER_CREDENTIALS_FULL_URI` | `<GREGALE_API_URL>/v1/runtime/job-runs/{run}/tasks/{index}/object-credentials` |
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
job operations (`operationJobCapability`). It is computed over a new tag,
the run, the task index, the instance and the attempt's lease token. apid
recomputes it and checks the task row: `claimed`, on that instance, lease
unexpired, run not cancelled. AWS SDKs send it in the `Authorization`
header.

`GET .../objects` returns the task's objects in order: key, version ID,
size, ETag and last modified. With `presign`, it also returns a presigned
GET URL valid until the attempt's lease expires, and for at most an hour.

The credential is a row in `object_storage_workload_credentials` with
`job_run_id` and `task_index` set and no `caller_app_id`. A CHECK requires
exactly one of the two callers. Its access key keeps the `GRGW` prefix, so
the gateway's resolution routing is unchanged. The resolve query gains the
job branch described above. A new `write_key_prefix` column carries
`output_prefix`.

### 6. Incremental cron jobs

A job's stored `input_prefix` may set `incremental: true`. Its runs, cron or
manual, then select only objects last modified at or after the job's
checkpoint. The checkpoint is the `input_listed_at` of the most recent
prefix run of that job that finished `succeeded`. It moves only on success,
so a failed run's objects are offered again. Delivery is at least once: an
object written in the same instant as a listing may be processed twice. A
job without a checkpoint processes the whole prefix on its first run.

`gregale job update --reset-checkpoint` clears the checkpoint.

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
- **CLI:** `gregale job run <job> --prefix obj://… [--include G]…
  [--min-size N] [--max-size N] [--modified-after T] [--skip-if-exists T]
  [--per-task N] [--output-prefix P] [--presign]`. `--bucket NAME [--app
  APP] --prefix P` resolves the URI. `gregale job create|update` takes the
  same flags plus `--incremental` and `--reset-checkpoint`.
- **gregale.yaml:** a job's `input_prefix:` block, with the same fields.
- **Docs:** `docs/jobs.md` gets a "Jobs over a bucket prefix" section.
- **Journey:** `TestJobOverBucketPrefix` uploads objects, runs a
  thumbnail-style job with `skip_if_exists`, checks the outputs, re-runs and
  checks that nothing is redone.

Replaying a prefix run's failed inputs is refused at first
(`job_prefix_replay_unsupported`). It is a follow-up.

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
- schedd's cron path writes runs in `listing` status. A run stays in
  `listing` until apid lists it, so apid being down delays cron prefix runs
  but doesn't lose them.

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
