# Share a work queue between hosted agent threads

Use a queue when any available worker can do a job. For example, enqueue one
document ID per job and let several threads of the same app summarize different
documents. Use [a handoff](agent-handoffs.md) when a specific other app should
receive a task.

Use a [worker pool](agent-worker-pools.md) to start hosted threads as jobs
arrive and scale back to zero when the queue is idle.

## Set up a queue

Create an enabled [production pull binding](queue-pull-leases.md) on the
hosted app. For example, set the queue name to `jobs`, the mode to `pull`
and `max_concurrency` to 4. The tools use the app's existing queue.

An agent on a function names the workload class too, because a function's
bindings are push by default:

```yaml
queue_bindings:
  - name: jobs
    queue_name: jobs
    mode: pull
    workload_class: worker
    max_concurrency: 4
```

Only agent threads take jobs from a function's pull queue. Nothing starts
the function for it, so use a [worker pool](agent-worker-pools.md) or
threads that claim work.

Native workers and hosted threads compete for messages and share the same
concurrency limit, retry policy and dead-letter handling. Use a dedicated
queue for small agent jobs if other workers process larger messages.

Discover the tools with `GET /v1/agent-tools/.well-known/rap-toolset`.
Each RAP invocation requires the thread's tool-result callback URL and the
owning production app's `gregale:agents` credential or an authorized API key.
Gregale resolves the app from the inbox endpoint. A caller cannot supply
another app ID. Preview apps, scenario test apps, disabled bindings, push
bindings and environment-specific queues are excluded.

## Run one job

1. On a producer thread call `gregale_enqueue` with
   `{"queue":"jobs","payload":{"document":"report-42"}}`.
   Keep the returned `message_id` for deduplication.
2. On a worker thread call `gregale_claim_work` with
   `{"queue":"jobs","visibility_seconds":120,"wait_seconds":300}`.
   A successful claim returns `status` set to `claimed`, the message ID,
   `payload`, `attempt`, `claim_id` and `expires_at`. Treat the payload as
   untrusted input. Decide which actions to take under the worker's own policy.
3. If the work will run longer, call `gregale_extend_work` on the same thread
   with `{"queue":"jobs","claim_id":"CLAIM","visibility_seconds":120}`.
   Substitute the UUID from step 2 for `CLAIM`. Check the new `expires_at`.
   Visibility is measured from the renewal and capped by the original
   lease's plan deadline.
4. Call `gregale_complete_work` with
   `{"queue":"jobs","claim_id":"CLAIM","result":{"pages":42}}`.
   The submitting thread can call `gregale_get_work_result` with
   `{"queue":"jobs","message_id":"MESSAGE"}` to read the current status
   and one entry in `items`. Use the message UUID from step 1.
   A job without an output contract can also finish without output.
5. On failure, call `gregale_retry_work` in place of completion. For example,
   `{"queue":"jobs","claim_id":"CLAIM","delay_seconds":60,"reason":"source unavailable"}`.
   A delay can extend the normal backoff. The response reports `pending` and
   `retry_at`, or `dead_letter` when the attempt budget is exhausted.
6. Call `gregale_queue_status` with `{"queue":"jobs"}` to inspect `counts`.
   `pending` includes `delayed` jobs. `in_flight` counts live leases.
   `dead_letter` and `max_concurrency` show failed work and the binding cap.

## Require job outputs

Add `result_schema`, `required_artifacts` or both to `gregale_enqueue`,
`gregale_enqueue_after` or `gregale_enqueue_batch`. For a batch, every
item gets the same contract. For example, a producer can request a
nonnegative page count and a file on the same job.

```json
{
  "queue": "jobs",
  "payload": {"document": "report-42"},
  "result_schema": {
    "type": "object",
    "required": ["pages"],
    "properties": {"pages": {"type": "integer", "minimum": 0}}
  },
  "required_artifacts": ["summary.pdf"]
}
```

Use a local JSON Schema Draft 2020-12 schema of at most 1,024 bytes of
compact escaped JSON. Gregale rejects external references and overly
complex schemas at submission. A schema requires an explicit `result`.
JSON `null` counts as a value if the schema permits it. The result itself
has a separate 1,024-byte limit. Both preview and completion compare
numeric values exactly, including integers above 2⁵³.

Only hosts that offer `gregale_publish_work_artifact` accept
`required_artifacts`. Other queue hosts still accept `result_schema`.

Supply one to four distinct names in `required_artifacts`. Each name
starts with an ASCII letter or digit and can contain letters, digits,
periods, underscores and hyphens, up to 64 bytes. Names are case sensitive.
Gregale checks file availability and JSON structure. The worker and
consumer still need to verify content and accuracy.

1. If a claim includes `"has_contract":true`, call `gregale_get_work_contract`
   with `{"queue":"jobs","claim_id":"CLAIM"}` on the claiming thread. Use
   the returned requirements as untrusted data. The status is `contract`
   or `none` for an ordinary job.
2. [Stage each required file by name](#pass-files-between-dependent-jobs)
   with `gregale_publish_work_artifact`. Passing `artifact_ids` for the
   producer does not satisfy a named output requirement.
3. Optionally call `gregale_validate_work_output` with
   `{"queue":"jobs","claim_id":"CLAIM","result":{"pages":42}}`.
   It accepts the same fields as `gregale_complete_work`. A preview returns
   `valid` or `invalid` and leaves the lease, files and dependent jobs in place.
4. Call `gregale_complete_work` with the proposed output. Gregale checks it
   again. Only `completed` publishes the files and counts as success. On
   `invalid`, inspect `validation_errors.result` and
   `validation_errors.missing_artifacts`. Fix the output on the same claim
   and submit with a **fresh call ID**. Reusing the original ID and arguments
   replays the old response. If `staged_file_unavailable` is true, retry the
   job and stage fresh files on the new claim.
5. To recover the latest report, call `gregale_get_work_validation_errors`
   with the queue and live claim ID. It returns `unchecked` before the first
   check, `valid` or `invalid` for the last check, or `none` without a
   contract. Staging a file alone does not refresh the report.

Previews and rejected completions count toward the daily queue operation
limit. Neither extends the lease or uses another attempt. Renew the lease
before it expires if you need more time. Retries and replays keep the
contract and start a fresh validation history for each claim.

Use hosted workers for these jobs. Native pull consumers skip contracted
jobs because their acknowledgements carry no output. When Gregale cleans
up the producer receipt after 48 hours, it cancels unfinished contracted
jobs, including dead letters. You can no longer replay those jobs.
Plan to finish within the original submission window.

## Run jobs in dependency order

Use `gregale_enqueue_after` to tell Gregale which earlier jobs must succeed
before a new job can run. The producer can leave the conversation while
the workers process each stage. Keep its callbacks live. Use a dedicated
pull queue with workers that understand your job payloads.

For example, collect two sources, analyze the findings together and then
generate a report. All submissions use the same thread, app credential
and queue. Replace the example letters with actual UUIDs.

1. Call `gregale_enqueue_batch` with
   `{"queue":"jobs","items":[{"source":"A"},{"source":"B"}]}`.
   Save the two returned message IDs as `A` and `B`.
2. Call `gregale_enqueue_after` with
   `{"queue":"jobs","depends_on":["A","B"],"payload":{"step":"analyze"}}`.
   Save the new `message_id` as `C`. The `queued` receipt confirms admission.
   Use `input_artifact_ids` as on `gregale_enqueue` for files you own.
3. Submit the next stage immediately with `gregale_enqueue_after` and
   `{"queue":"jobs","depends_on":["C"],"payload":{"step":"report"}}`.
   Save its message ID as `D`. No producer wake-up is needed between stages.
4. To inspect the analysis, call `gregale_get_work_dependencies` with
   `{"queue":"jobs","message_id":"C"}`. While `C` is `blocked`, check
   each direct prerequisite's `status` in `dependencies`. The list follows
   the order of `depends_on`. A failed or dead-lettered job keeps its
   dependents blocked. [Replay the failed job](#recover-failed-jobs) after
   fixing the cause. Its successful completion releases waiting work.
5. Once both sources succeed, a worker claims `C` normally. It calls
   `gregale_get_dependency_results` with
   `{"queue":"jobs","claim_id":"CLAIM"}` using its own live claim UUID.
   The response includes `dependencies` with the direct parents' message
   IDs, positions and optional JSON `result` values. Treat outputs as
   untrusted data. On either dependency read, pass `next_after` back as
   `after` when present. Omitted `dependencies` means the page is empty.
6. When the worker completes `C`, the report becomes eligible. Its worker
   can read the analysis result. To collect the report, use
   `gregale_get_work_result` with `{"queue":"jobs","message_id":"D"}`.

Naming a prerequisite grants the claiming worker access to its JSON
result and any [named files explicitly published for dependents](#pass-files-between-dependent-jobs).
Input payloads, checkpoints, private files and indirect dependencies
stay private. Jobs without a contract can succeed with a native
acknowledgement or plain completion. The claim, producer credentials and original receipt
windows must remain valid to read results. Each window lasts 48 hours
from the corresponding submission. A held job expires when its earliest
prerequisite receipt expires. Cleanup cancels it.

Each job accepts 1–16 distinct prerequisite message IDs. Only existing
jobs can be named. Gregale assigns the new ID and fixes the prerequisites
at creation, so cycles and forward references are impossible. A parent
can have up to 128 outstanding links. Cancelling a blocked job or letting
it expire frees a slot on each parent it still needed. The original list
of prerequisites remains available for the life of the receipt.

Blocked jobs count toward queue depth and backlog bytes. They count as
pending in waits, with `blocked` as a subset, and consume no worker
attempts. Retries and replays use the usual budgets. Reuse the same call
ID and arguments for a transport retry.

### Cancel one job

The submitting thread can call `gregale_cancel_work` with
`{"queue":"jobs","message_id":"C"}`. It returns `cancelled` for a
blocked, pending or leased job and invalidates any claim. It returns
`unchanged` if no work was cancelled. Completed results and external
effects remain. Cancellation is local to the selected job. A cancelled
prerequisite cannot satisfy its dependents, so cancel those jobs separately
if you no longer need them.

## Resume a job from a checkpoint

Use a checkpoint when one job has many steps. A worker can save a cursor
after finishing a group of documents. A replacement worker can resume the
same job after a retry, a lost lease or a [replay](#recover-failed-jobs).
The worker decides how to apply that cursor. The saved object contains
only the data the worker writes.

This example uses **one** agent-submitted job that processes 1,000 documents.
Replace `CLAIM` with the current worker's `claim_id` and `MESSAGE` with
the producer's original `message_id`.

1. After claiming the job, call `gregale_get_work_checkpoint` with
   `{"queue":"jobs","claim_id":"CLAIM"}`. The first read returns `empty`
   with `progress.version` set to 0. A `restored` response includes
   `checkpoint` and `progress`. Validate the checkpoint against the job
   before using it, since another worker may have written it.
2. After committing the outputs for documents 1 through 847, call
   `gregale_checkpoint_work` with the version you read.

   ```json
   {
     "queue": "jobs",
     "claim_id": "CLAIM",
     "if_version": 0,
     "completed": 847,
     "total": 1000,
     "checkpoint": {"next_document": 848}
   }
   ```

   A `checkpointed` response returns the new `progress.version`. Use that
   version for the next save. On a conflict, read again before deciding
   whether to update. Saving leaves the lease deadline unchanged.
3. The submitting thread can call `gregale_get_work_progress` with
   `{"queue":"jobs","message_id":"MESSAGE"}`. It receives the job status,
   attempt and `progress` with `version`, `completed`, `total` and, after
   a write, `updated_at`. The response excludes the worker's JSON.
   Counts describe the last save and can be older than the current attempt.
4. If the lease expires, a new worker calls `gregale_get_work_checkpoint`
   with its **own** claim ID. It can start at document 848. Deduplicate
   external effects by message ID and document ID in case work finished
   just before a crash without a corresponding checkpoint.
5. To restart from scratch, the current worker can call
   `gregale_clear_work_checkpoint` with
   `{"queue":"jobs","claim_id":"CLAIM","if_version":1}`. Substitute
   the latest version. `cleared` removes the data, zeros the counts and
   advances the version. Use the returned version for the next save.

Each job holds one JSON object up to 1,024 compact escaped bytes. Use
integer counts with `0 <= completed <= total` and `1 <= total <= 2147483647`.
Zero total in a response means there is no saved progress. Completion or
cancellation removes the checkpoint. Check the job status to determine
whether it finished. Access expires 48 hours after enqueue and cleanup
runs with the producer receipt. Keep secrets out of checkpoints. Clearing
does not erase prior tool results in a conversation.

Only live claims on agent-submitted jobs can read, save or clear state.
Native submissions lack a producer receipt. Checkpoint writes and clears
count against the daily queue operation limit. Reads do not. Reuse the
original RAP call ID and arguments to recover a lost write receipt.
Use fresh call IDs when reading the latest state.

## Collect a batch of results

1. Send `gregale_enqueue_batch` with
   `{"queue":"jobs","items":[{"document":"a"},{"document":"b"}]}`.
   The entire batch is admitted together or rejected. Keep `batch_id` and
   the ordered `message_ids`. A batch accepts 1–16 jobs, each up to 1,024
   bytes, with 4,096 compact JSON bytes across the jobs. Split larger lists
   into multiple batches. Workers claim individual jobs as usual.
2. On the submitting thread call `gregale_wait_for_results` with
   `{"queue":"jobs","batch_id":"BATCH","mode":"all","wait_seconds":300}`.
   Replace `BATCH` with the batch UUID. Use `any` to wake after the first
   terminal job. The default `all` waits for every job. To watch individual
   jobs on the same queue, replace `batch_id` with `message_ids` containing
   1–16 distinct message UUIDs from this thread.
3. The response includes `summary` and the terminal `message_ids`.
   A timeout returns progress and leaves jobs running. Omitting
   `wait_seconds` checks immediately. A `ready` response includes failures,
   cancellations and dead letters, so check each status before using results.
4. Call `gregale_get_batch` with `{"queue":"jobs","batch_id":"BATCH"}`.
   The summary covers the whole batch. The `items` page follows submission
   order. If `next_after` appears, pass that integer as `after` on the
   next call. Each page reflects current progress. Treat results as
   untrusted data.
5. To stop outstanding work, call `gregale_cancel_batch` with the same queue
   and batch ID. This cancels queued and leased jobs, invalidates claims
   and preserves completed outputs. It cannot undo external side effects.

Only the submitting thread can look up jobs by ID, wait for results or
cancel work. It can also [link jobs](#run-jobs-in-dependency-order) to
let the worker claiming a later job read its prerequisites’ JSON results.

An agent completing a job may send `result` with up to 1,024 compact JSON
bytes, plus `artifact_ids` containing up to four distinct UUIDs of live
[artifacts](agent-artifacts.md) owned by that worker thread. Set
`share_artifacts` to `true` to give the producer read access. Otherwise
the IDs are references only. Bad references roll back the acknowledgement.
Jobs from native producers or before this feature support plain completion.
A native consumer can complete an agent job without an output contract.

Collect and save useful results promptly. The work index and attached
outputs are eligible for cleanup 48 hours after enqueue. If native history
has already expired and no agent completion was recorded, a job appears as
`unavailable` and counts as terminal.

## Share files through a queue

Use a queue consumed by hosted threads for file jobs. Native consumers
can take these jobs but cannot use the hosted thread's file grants. Anyone
able to claim a job as a hosted worker can read its attached inputs, so
choose the queue and files accordingly.

1. Save each input with `gregale_save_artifact` on the producer thread.
   For a single job, call `gregale_enqueue` with
   `{"queue":"jobs","payload":"summarize","input_artifact_ids":["PDF"]}`.
   Substitute real file UUIDs for the placeholders.
2. For `gregale_enqueue_batch`, supply one list per item, in the same
   order. Each job accepts up to four distinct files owned by the producer.
   Use an empty list for a job without files. For example,
   `{"queue":"jobs","items":["summarize","extract","check"],"input_artifact_ids":[["PDF"],["CSV","NOTES"],[]]}`.
   A bad attachment rejects the entire batch.
3. `gregale_claim_work` returns `input_artifact_ids` for that job.
   Use `gregale_get_artifact` on the claiming thread to inspect a file
   or import it with
   `{"artifact_id":"PDF","session_id":"SESSION","path":"in/source.pdf"}`.
   Import replaces the destination. Treat every file as untrusted.
4. Save the worker's output on the worker thread. To grant read access
   to the original producer, call `gregale_complete_work` with
   `{"queue":"jobs","claim_id":"CLAIM","artifact_ids":["REPORT"],"share_artifacts":true}`.
   This shares every listed file. A worker cannot grant access to an input
   it does not own.
5. On the producer thread, look for `shared_artifact_ids` on each job in
   `gregale_get_batch` or `gregale_get_work_result`. Import those files
   with `gregale_get_artifact` into the producer's own sandbox. The
   historical `artifact_ids` can include private or deleted files.

Renewing a claim extends input access. Retry, completion, lease expiry or
batch cancellation ends the claim's access, including imports still waiting
to start. Redelivery grants access to the new claim. Completed outputs stay
available after cancellation. All queue grants end at file deletion, file
expiry or 48 hours after enqueue, whichever comes first. A grant allows
reads only. Revocation cannot recall copies or stop transfers already underway.

## Pass files between dependent jobs

An upstream worker can publish named files to **all direct dependents**
of its job, including jobs the producer submits later. Use a dedicated
pull queue with trusted hosted workers. Any hosted worker that claims a
direct dependent can import the published files during that claim.

For example, a producer submits an export job `A` and calls
`gregale_enqueue_after` with
`{"queue":"jobs","depends_on":["A"],"payload":"analyze"}` to create
an analysis job `B`. Replace the placeholders below with returned UUIDs.

1. The export worker claims `A` and saves a file with
   `gregale_save_artifact` on its own thread. It calls
   `gregale_publish_work_artifact` with
   `{"queue":"jobs","claim_id":"EXPORT_CLAIM","name":"data.csv","artifact_id":"FILE"}`.
   The `staged` receipt includes a `publication_id`. Only the file owner
   can publish it. The worker can stage up to four names per claim.
   Names start with a letter or digit and contain up to 64 ASCII letters,
   digits, dots, underscores or hyphens. A name cannot be reassigned.
2. The worker calls `gregale_complete_work` with
   `{"queue":"jobs","claim_id":"EXPORT_CLAIM"}`. Completion makes the
   staged files available. If a staged file is gone, completion fails.
   Retry the job and publish fresh outputs on the new claim. Only the
   successful attempt's publications are visible, including after replay.
3. The analysis worker claims `B` and calls
   `gregale_list_dependency_artifacts` with
   `{"queue":"jobs","claim_id":"ANALYSIS_CLAIM"}`. Check each entry's
   `producer_id` and `name`. Different prerequisites can publish the same
   name. Use `publication_id` to identify the exact output. Each entry
   includes a `receipt` with byte count and SHA-256 digest, and an
   `expires_at` value.
4. On the analysis thread call `gregale_import_dependency_artifact` with
   `{"queue":"jobs","claim_id":"ANALYSIS_CLAIM","publication_id":"PUBLICATION","session_id":"SESSION","path":"in/data.csv"}`.
   This replaces that file under `/workspace`. Wait for the
   `import_dependency_artifact` result with the expected `publication_id`
   and check for an `error` before using the file. Treat its contents as
   untrusted.
5. The submitting thread can call `gregale_get_artifact_lineage` with
   `{"queue":"jobs","message_id":"A"}`. Add `"artifact_id":"FILE"` to
   filter by file. Each published output lists one row per job that
   successfully imported it, with `consumer_id` and the first `imported_at`.
   Unused outputs have no consumer. Failed transfers and metadata reads
   do not count. A historical entry can remain after the file is deleted.

For either list, use a fresh call ID and pass `next_after` as `after` to
continue. Omitted `artifacts` means the page is empty. When retrying a
write after a lost response, reuse the original call ID and arguments.
Changing the claim, publication, queue, session or destination on a
retried import returns HTTP 409. The original import keeps its callback.

Publishing references an existing artifact and consumes a queue operation.
The usual file storage and sandbox action limits apply. A grant ends at
claim loss, cancellation, file deletion or expiry, callback revocation,
or the earliest prerequisite receipt expiry. Gregale checks again before
dispatch. Files already copied into a sandbox remain there. To feed the
next stage, save and publish a new output. Native consumers receive no
file grants. To let the producer read the file, separately use
[`share_artifacts` on completion](#share-files-through-a-queue).

## Recover failed jobs

Use the submitting thread and its original app credential. Manual workers
and [worker pools](agent-worker-pools.md) share the same recovery flow.
The producer can inspect failures for 48 hours from enqueue while its
callback authority and original production queue binding remain valid.
Keep callbacks live for the receipt window. Revocation ends access.

| Tool | Required arguments | Optional arguments |
|---|---|---|
| `gregale_list_failed_work` | `queue` | `batch_id`, `before_message_id` |
| `gregale_get_work_failure` | `queue`, `message_id` | `before_attempt_id` |
| `gregale_replay_work` | `queue`, `message_id`, `replay_generation` | None |
| `gregale_replay_failed_batch` | `queue`, `batch_id` | None |

1. Call `gregale_list_failed_work` with `{"queue":"jobs","batch_id":"BATCH"}`.
   Replace `BATCH` with the returned batch UUID, or omit the field to
   search your submissions on that queue. Read `failures`, which is omitted
   when empty. Pass `next_before_message_id` back as `before_message_id`
   for another page. Results follow descending message UUID order.
2. Inspect a job with `gregale_get_work_failure` and
   `{"queue":"jobs","message_id":"MESSAGE"}`. Substitute its UUID.
   The failure reports its status, attempt count, `reason`, `replay_generation`,
   `replayable` and any `blocked` reason. The newest failed attempts appear
   first in `history`. Pass `next_before_attempt_id` as `before_attempt_id`
   for older attempts. Both lists return up to six entries per page.
   History starts when tracking is enabled. Categories such as `timeout`,
   `rate_limited` and `upstream_unavailable` describe likely causes.
   Responses omit raw error strings, payloads, credentials and headers.
3. Resolve the cause before replaying. For one eligible job call
   `gregale_replay_work` with
   `{"queue":"jobs","message_id":"MESSAGE","replay_generation":0}`.
   Use the exact generation you inspected. A stale generation is rejected.
   To retry all currently eligible failures from one batch instead, call
   `gregale_replay_failed_batch` with `{"queue":"jobs","batch_id":"BATCH"}`.
4. A `replayed` response contains `message_ids` for the requeued jobs.
   `skipped` counts blocked failures when present. `nothing_to_replay`
   means no eligible jobs were found in that batch. Live, successful and
   cancelled jobs stay unchanged. Follow the original IDs with
   `gregale_wait_for_results` or `gregale_get_batch` using a fresh call ID.

Reuse the same RAP call ID and identical arguments after a connection
failure. The stored receipt returns the original selection. A fresh batch
request can include jobs that failed since the earlier request. A conflict
during replay or a queue capacity refusal rolls back the selection.

Each replay starts the queue's normal attempt policy again. Agents can
replay a job up to three times, counting previous native replays. The
original message ID stays stable, so use it to deduplicate external effects.
A replay does not reset the producer window, refill an exhausted pool or
extend file access. Missing inputs, expired deadlines, uncertain outcomes
and missing dead-letter entries can block recovery. A new claim still
consumes a worker-pool attempt.

## Waiting, limits and recovery

- A claim takes one due job. Without `wait_seconds` it returns `empty`
  immediately when no job or slot is available. Set `wait_seconds` to an
  integer up to 3,600 to allow the thread to park. A claim or result wait
  that can finish immediately still succeeds when all 128 waiting slots
  are in use. A parked claim returns a job when one becomes available or
  `timeout` when the wait expires.
  A background worker checks periodically, so wake-ups can take a few
  seconds. No model polling is needed. A claim handles one job. Make a new
  claim to get the next one.
- After a queue rename, use the new name to settle existing claims, read
  results and start new dependency file imports. A live hosted lease still
  counts against the original queue’s concurrency limit, even for an older
  message addressed only by name.
- To recover a lost reply for an accepted enqueue, completion, cancellation,
  replay or import, retry with the original call ID and arguments, including
  the old name. This also works for a claim or result wait that finished
  immediately with `wait_seconds` set. The original binding must still be
  enabled and a claimed job must still have a live lease.
- If the old name disappears or points to another binding, parked claims
  and result waits receive an unavailable response. Start a new call with
  the new name.
- Visibility defaults to 30 seconds. Only the claiming thread can extend,
  complete or retry its live claim. If the worker stops, native queue
  recovery can redeliver the job under a new claim ID. Delivery is at least
  once. Make external actions idempotent using the stable `message_id`.
- Use a fresh RAP call ID per operation. For a transport retry, reuse the
  original call ID and arguments. Object key order can change on new
  receipts. Preserve array order. For calls made before the upgrade, use
  the original JSON encoding. Mutation receipts are eligible for cleanup
  after 48 hours. Repeating a claim never leases a second job under the same
  retained call ID. A stale claim cannot settle a later attempt.
- The account limit is 128 parked claims and result waits combined, plus
  16,384 recorded operations in a rolling day. Status and result reads are
  free of this count. A worker can still
  complete or retry an existing claim at the limit.
- Use JSONB-compatible payloads up to 1,024 bytes of compact escaped JSON.
  Keep credentials out of payloads, results and retry reasons. If a native producer
  sends a larger message, a native worker must handle it. Hosted claims and
  worker pools skip these messages without consuming attempts and continue
  looking for eligible work in queue order. For large files, enqueue a
  reference the worker can already access.
