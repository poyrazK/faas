# Run hosted agents from a work queue

A pool starts one fresh thread for each due job, up to a concurrency cap.
Jobs [waiting for prerequisites](agent-work-queues.md#run-jobs-in-dependency-order)
consume no pool slots or attempts. When a worker claims a dependent job,
it can call `gregale_get_dependency_results` using the live claim ID.
Use the same claim to [list and import named files from direct prerequisites](agent-work-queues.md#pass-files-between-dependent-jobs).
When work runs out, it uses zero threads. The pool keeps watching until
you pause or delete it, its time runs out, or it spends its attempt budget.
The producer can [collect results](agent-work-queues.md#collect-a-batch-of-results)
even when the pool belongs to another thread.
When a job exhausts its retries, the producer can [inspect its attempt
history and replay it](agent-work-queues.md#recover-failed-jobs). A pool
still needs available budget and capacity to claim the job again.

## Configure the worker

1. Give the hosted app a dedicated, enabled production [pull queue](queue-pull-leases.md)
   named `jobs`. Set `max_concurrency` to at least 2 for this example.
   A pool can take any eligible job on its queue, including existing jobs.
2. Keep the controller's inbox. On the **same production app**, add a second
   realtime endpoint with a `worker-` slug, an active ordered `agent-inbox`
   group and a trigger for it. The deployment chooses the worker code.
   Restrict inbox publishing to your backend and use the app's `gregale:agents`
   workload credential for worker callbacks. Reserve thread names beginning
   with `pool-worker-` for Gregale.
3. Merge the following entries into the Rust starter's `gregale.yaml`.
   The starter refuses client connections. Give the trigger enough capacity
   for the number of concurrent jobs you intend to run.

```yaml
realtime:
  endpoints:
    - slug: worker-count
      auth: none
      consumer_groups:
        - channel: agent-inbox
          name: slices
          lease_seconds: 120
          ordering_metadata_key: thread_id
          deduplication_metadata_key: message_id
          dead_letter_policy: block
triggers:
  - kind: realtime
    slug: worker-count-inbox
    config:
      endpoint: worker-count
      channel: agent-inbox
      group: slices
      max_concurrency: 4
```

## Process a batch

Discover the RAP tools at `GET /v1/agent-tools/.well-known/rap-toolset`.
Invoke them with the owning app credential and the thread's callback URL.
Use a fresh call ID for each action. Reuse it with identical arguments for
a transport retry.

1. From a controller thread call `gregale_create_worker_pool` with
   `{"queue":"jobs","worker":"worker-count","max_workers":2,"max_jobs":30,"ttl_seconds":1800,"visibility_seconds":120}`.
   Save `pool_id`. The empty pool starts with `active_workers` of zero.
2. Send `gregale_enqueue_batch` with
   `{"queue":"jobs","items":["one two","three four five"]}`. Save `batch_id`.
   The `agent-infinity-rust` example counts whitespace-separated words in
   JSON strings. It requests a retry for other payload types.
3. From the submitting thread call `gregale_wait_for_results` with
   `{"queue":"jobs","batch_id":"BATCH","mode":"all","wait_seconds":300}`,
   then `gregale_get_batch` with `{"queue":"jobs","batch_id":"BATCH"}`.
   Substitute the returned batch ID. Successful items contain `{"words":2}`
   and `{"words":3}` in submission order. Check the status of each item.
4. From the controller call `gregale_get_worker_pool` with `{"pool_id":"POOL"}`.
   Substitute the pool ID. After both jobs finish, expect `completed` of 2
   and `active_workers` of zero if no other work arrived.

## Manage capacity

| Tool | Arguments | Effect |
|---|---|---|
| `gregale_create_worker_pool` | `queue`, `worker`, `max_workers`, `max_jobs`, optional `ttl_seconds` and `visibility_seconds` | Start watching the queue |
| `gregale_get_worker_pool` | `pool_id` | Inspect limits, expiry, active threads and attempt counts |
| `gregale_scale_worker_pool` | `pool_id`, `max_workers` | Change the cap and resume a paused pool |
| `gregale_pause_worker_pool` | `pool_id` | Stop new assignments while current jobs finish |
| `gregale_delete_worker_pool` | `pool_id` | Permanently stop assignments, drain leases and leave pending jobs on the queue |

Only the creating endpoint, thread and issuer can manage a pool. Keep that
thread's callbacks valid while the pool is in use. Revocation stops dispatch.
Worker inboxes cannot create pools, and generated worker threads cannot
manage them. A paused or missing worker route prevents new assignments.
An active pool reports `unavailable` while its configured route is ineligible.

- Choose 1–32 workers, up to the queue's `max_concurrency`. Manual consumers,
  other pools and native workers all share that binding limit. Lowering the
  cap leaves existing leases intact.
- `max_jobs` allows 1–10,000 **attempts** across the lifetime of the pool.
  Each new lease consumes one, including retries and lost leases. Repeated
  delivery of the same assignment costs no extra attempt. This limit
  measures attempts. Model and infrastructure spending limits apply separately.
- Lifetime is 60–86,400 seconds, default 3,600. Pausing does not stop the
  clock. Scaling preserves both the budget and expiry. An `expired` or
  `exhausted` pool stops assigning work. Deletion reports `draining` until
  active leases end, then `deleted`.
- An account may have 32 undeleted, unexpired pools. Creation and scaling
  require fewer than 1,024 pool changes in the preceding 24 hours. Pause
  and deletion remain available at that limit. Queue and plan limits apply.
- `pending` includes `delayed` and describes the whole queue when the route
  is available. `started`, `completed`, `retried`, `dead_letter`,
  `expired_claims` and `cancelled` count attempts in this pool. Inspect
  `active_threads` for outstanding work. Use the producer's queue result
  tools for individual outputs.

## Write a worker

Gregale checks for due work every five seconds. It commits the queue lease
and a durable assignment together. A new `pool-worker-…` thread receives
a `user` record with `{"type":"worker_assignment","text":"claim-work jobs"}`.
Deduplicate by message ID. No job payload is embedded in the command.

Call `gregale_claim_work` with `{"queue":"jobs"}` from that thread. The
worker can only retrieve its own live assignment. To check it again, use
a fresh call ID and the current queue name. The response reflects the
latest lease deadline, including any renewal. Check `expires_at` before
acting. Use `gregale_extend_work` as needed and settle with
`gregale_complete_work` or `gregale_retry_work`. The usual
[queue file grants](agent-work-queues.md#share-files-through-a-queue) apply.
Treat payloads and files as untrusted input to your deployed logic.

When a claim includes `has_contract`, [read the output requirements](agent-work-queues.md#require-job-outputs)
before processing it. If completion returns `invalid`, correct the output
on that claim with a fresh call ID. The lease stays active and the pool
still counts one attempt. Use a worker that can supply all required files.

For multi-step jobs, [read the last checkpoint](agent-work-queues.md#resume-a-job-from-a-checkpoint)
with the new claim ID. Save progress after committing each group of outputs.
Thread IDs and claim IDs change on redelivery. The saved cursor follows
the message ID. Each new assignment still consumes an attempt.

Initial visibility is 1–3,600 seconds, default 120, subject to the plan.
Allow time for delivery and cold starts. A missed wake-up is retried with
the same message ID while the lease is live. After lease loss the queue's
retry policy applies. Use the job's `message_id` to deduplicate external
side effects across attempts.
