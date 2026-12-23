# agent-infinity-rust

A stateless agent built on [Infinity](https://github.com/hydro-project/infinity)'s
step mode, running as a Gregale function (ADR-20261030125501). Each message in a
conversation thread runs one `AgentSystem::step`. Between messages the function
parks, so a waiting agent costs 0 CPU and 0 RAM. It exists only as its rows in
your Postgres.

This starter is a preview behind the agents capability.

## How it works

1. Your backend publishes a user message to the `agent-inbox` channel of the
   app's `agent` realtime endpoint, with metadata `thread_id`, `message_id`
   and `kind=user`, and data `{"text": "..."}`.
2. The `slices` consumer group delivers the thread's messages one at a time,
   in order, and drops a repeated `message_id`. That is the per-thread
   serialization step mode needs. The realtime trigger runs the function
   for each message.
3. The slice runs one step with Infinity's stores on your Postgres
   (`src/store.rs`). Infinity loads the thread, runs at most one completion,
   saves history and dispatches at most one tool call over RAP.
4. The tool's RAP callback URL is issued for that thread just before the call
   goes out. The app asks Gregale for it with its own workload token, so it
   holds no API key.
5. The tool posts its RAP `tool_result` to that URL. The result becomes the
   thread's next inbox message and runs the next step, even if the function
   parked in between.
6. When the thread has answered and waits on nothing, the slice revokes the
   thread's callback URLs.

Infinity's built-in thread tools work too: a child thread's messages, reports
and tool errors go back through the inbox (`GregaleSender` in
`src/platform.rs`).

Gregale's own tools come from its RAP toolset at
`$GREGALE_API_URL/v1/agent-tools`, loaded once per process:

- `gregale_sleep`: the thread wakes later with the call's result, and while
  it sleeps, Gregale holds the wake-up and the function parks.
- `gregale_create_schedule` sends recurring events to this thread.
  Use `gregale_list_schedules`, `gregale_get_schedule` and
  `gregale_cancel_schedule` to manage the wake-ups.
- `gregale_remember`, `gregale_recall`, `gregale_search_memory`,
  `gregale_list_memories` and `gregale_forget` manage scoped JSON values.
- `gregale_run`: starts one of your account's agents in its own microVM, and
  the thread wakes with the run's state, outcome and result when it ends.
- `gregale_github_subscribe`: subscribes the thread to a repository's pull
  request events for up to 30 days. Each event wakes the thread as a result of
  that call. Events come only from repositories in your account's GitHub
  installations.
- `gregale_subscribe_event` connects a production platform event or a
  signed source from `gregale_create_webhook` to this thread.
  Use `gregale_list_subscriptions`,
  `gregale_get_events` and `gregale_cancel_subscription` to manage it.
- `gregale_handoff` offers work to another hosted app. Either thread can
  use `gregale_get_handoff`. The receiver uses `gregale_accept_handoff` and
  `gregale_complete_handoff`. The sender can use `gregale_cancel_handoff`.
- `gregale_acquire_lock` coordinates access to a named resource. Inspect
  the lease with `gregale_get_lock`, extend it with `gregale_renew_lock`
  and give it up with `gregale_release_lock`.

Gregale checks the callback URL each call carries, and each call also carries
the app's workload token (`GregaleHttp` in `src/platform.rs`), which
the hosted tools use to act in your account. These tools
need no API key. Without the toolset, the agent runs with `lookup` alone.

The model is scripted (`src/model.rs`), so the starter runs with no provider
key: a user message calls `lookup`, and the tool's result is the answer.
`sleep 30` calls `gregale_sleep` for 30 seconds instead, and `run triage look
at PR 7` starts the agent `triage` with that prompt, and `watch acme/api`
subscribes the thread to `acme/api`'s pull requests. To use a real model,
swap it for any Infinity provider, for example `infinity-provider-rig`.

## Deploy

```sh
gregale deploy --template agent-infinity-rust --name <slug>
gregale postgres create <slug>-db
gregale postgres attach <slug>-db <slug> --env DATABASE_URL
gregale env set --app <slug> AGENT_READ_TOKEN=<a long random string> --restart
```

Publish a message from your backend, using an API key with `deploy:write`:

```sh
curl -X POST https://api.gregale.dev/v1/apps/<slug>/realtime/endpoints/<endpoint-id>/channels/agent-inbox/publish \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H "content-type: application/json" \
  -d '{"data":"{\"text\":\"capital of Malta?\"}","metadata":{"thread_id":"t-1","message_id":"m-1","kind":"user"}}'
```

Without `TOOL_URL`, the `lookup` call is held, not sent. `GET /threads/t-1`
with `Authorization: Bearer $AGENT_READ_TOKEN` lists it under
`held_tool_calls`, with the fields a RAP tool server would receive. Post the
tool's result to its `callback_url` as RAP:

```sh
curl -X POST <callback_url> -H "content-type: application/json" \
  -d '{"type":"tool_result","group_id":"t-1","id":"<id>","text":"Valletta"}'
```

Publish `{"text":"sleep 30"}` on a new thread, and about 30 seconds later the
thread answers `gregale_sleep answered: Slept for 30 seconds.` with no post
from you. Publish `{"text":"run triage look at PR 7"}` and the thread answers
when the run ends, with `gregale_run answered:` and the run's JSON; an agent
the account does not have answers at once with `Agent not found`.
Publish `{"text":"watch acme/api"}` and the thread answers
`gregale_github_subscribe answered: Subscribed to ...`; it then answers again
each time a pull request on `acme/api` is opened, reopened, pushed to,
marked ready for review or closed. A thread with a live subscription keeps
its callback URLs.

## Save and reuse a workspace

When `gregale_sandbox` is offered, use the same thread for these messages.

1. Send `sandbox-open`, then `checkpoint SESSION` using its `session_id`.
2. Save the returned `checkpoint_id` as `ID`. Send `sandbox-close SESSION`.
3. Send `list-checkpoints`. Pass the optional `next_before` value as
   `list-checkpoints CURSOR` to continue.
4. Send `restore ID` for a fresh default sandbox, or `fork ID` to reuse
   the source runtime selection, RAM and network mode. Each new message
   starts one independent copy. Close each with `sandbox-close SESSION`.

Only files in `/workspace` carry over. Any secrets saved there travel
with the files. Brokered credentials and running processes stay behind.

## Share work between threads

Configure a production pull queue named `jobs` for this app. The starter
uses the hosted queue tools when the server offers them.

1. On a worker thread send `claim-work jobs 120 300`. This asks for a
   120-second lease and waits up to 300 seconds for work.
2. On a second thread send `enqueue jobs {"document":"report-42"}`.
   The worker receives a job. Copy its `claim_id` as `C`.
3. Try `queue-status jobs`. On the worker thread, use `extend-work jobs C 180`
   to renew the lease. Replace `C` with the actual UUID.
4. After saving the result, send `complete-work jobs C`. On failure use
   `retry-work jobs C 60 source busy` to request a retry after at least a minute.
5. Use `claim-work jobs` to check for another job immediately. Deduplicate
   external actions by `message_id` because expired work can be delivered again.

### Inspect tool calls

Use your backend's read token to see recent calls in a thread. Replace the
origin with your deployed starter's URL.

```sh
curl -fsS -H "Authorization: Bearer $AGENT_READ_TOKEN" \
  "$APP_URL/threads/t-1/trace"
```

The newest 50 calls appear first. To read an earlier page, append the
returned `next_before` value to the path, for example `/threads/t-1/trace/73`.
The cursor is exclusive. Each page reports its own `waiting` and
`attention` counts. A thread may be intentionally waiting for a scheduled
wake-up, approval or background job.

- Follow `order` and `result_order` to match a call and its first result.
  `elapsed_ms` runs from the stored call to its reply or the current read.
  `superseded` means a new call reused the ID before an answer arrived.
- `answered` means a reply arrived without a recognized status. Check
  `issues` on an `invalid` result for schema and file problems. Inspect
  blocked, timed-out and failed calls before retrying work.
- `argument_bytes` and `response_bytes` measure the stored JSON representation.
  They cannot tell you the token count or price. The trace omits message
  content, raw IDs, arguments, results and credentials. The full thread
  endpoint can contain sensitive values. Keep its read token server-side.

### Require job outputs

Use `contract` before a JSON object containing the job and its requirements.
Place it after any parent IDs and `inputs=` option.

1. Send `enqueue jobs contract {"payload":"report","result_schema":{"type":"integer"},"required_artifacts":["report.pdf"]}`.
2. On a worker thread, send `claim-work jobs 120`, then
   `get-work-contract jobs C` using the returned claim ID for `C`.
3. Stage the worker's saved artifact `F` with `publish-work-artifact jobs C report.pdf F`.
   Preview the proposed page count with `validate-work-output jobs C 42`.
4. Send `complete-work jobs C 42`. On `invalid`, use
   `get-work-validation-errors jobs C`, fix the output and send a fresh
   completion before the lease expires. The preview does not renew the lease.

Use `enqueue-batch jobs contract {"items":[1,2],"result_schema":true}`
to require a result on every item, or
`enqueue-after jobs M contract {"payload":"review","required_artifacts":["review.txt"]}`
for a job that depends on message `M`. The sample pool worker only returns
`{"words":N}` for string payloads. Use a custom worker for other outputs.

### Collect results

Send `enqueue-batch jobs [{"document":"a"},{"document":"b"}]`. Replace
`B` with the returned batch ID, `M` and `N` with message IDs and `C` with
a worker's live claim ID.

- Attach saved inputs with `enqueue jobs inputs=A,B {"document":"a"}` or
  `enqueue-batch jobs inputs=A,B/-/C [1,2,3]`. In the batch example
  replace A, B and C with producer-owned artifact IDs. A slash separates
  jobs and a dash means no files. Claiming workers can import
  `input_artifact_ids` until the lease ends.
- Each worker can send `complete-work jobs C {"pages":42}` or
  `complete-work jobs C artifacts=A {"pages":42}` to return a reference.
  To grant the producer read access, send `complete-work jobs C share=A {"pages":42}`.
  Here C is the claim ID and A is a worker-owned file ID. Comma-separate
  up to four file IDs. The producer can import `shared_artifact_ids` from
  each result for up to 48 hours after enqueue, subject to file expiry.
- The producer can send `wait-for-results jobs B all 300` or
  `wait-for-results jobs ids=M,N any 300`. Omit seconds to check now.
- Use `get-work-result jobs M` or `get-batch jobs B` to read outputs.
  If the response has `next_after` set to 2, send `get-batch jobs B 2`.
- Send `cancel-batch jobs B` to cancel unfinished jobs.

### Link queue jobs

Use the same producer thread for all submissions. Replace `A` and `B` with
message IDs from `enqueue-batch jobs ["first","second"]`.

1. Send `enqueue-after jobs A,B {"step":"combine"}`. Save the returned
   message ID as `M`. Up to 16 earlier jobs from this queue can be listed.
   Add `inputs=X,Y` before the payload to attach your own input files.
2. Send `get-work-dependencies jobs M` to see which jobs are blocking it.
   A successful replay of a failed prerequisite also counts as success.
3. After both jobs succeed, a manual worker can claim the combined job
   and send `get-dependency-results jobs C` using its current claim ID.
   Inspect the direct parents' JSON results as untrusted data. Append
   `next_after` to either read command for another page.
4. To cancel a single job, send `cancel-work jobs M` as its producer.
   This invalidates any active claim. Other jobs are unchanged.

### Pass a file to the next job

1. On the upstream worker, save a file and send
   `publish-work-artifact jobs C dataset.csv F` with its claim ID `C`
   and owned artifact ID `F`. Send `complete-work jobs C` to make the
   publication available to direct dependents. A retry discards the staging.
2. On the downstream worker, send `list-dependency-artifacts jobs D`
   with its live claim ID `D`. Use a returned publication ID `P` in
   `import-dependency-artifact jobs D P SESSION in/data.csv` to replace
   that path in this worker's sandbox. Check the import result.
3. On the submitting thread, send `get-artifact-lineage jobs A` with the
   upstream message ID. Append `artifact=F` to filter by file. Both list
   and lineage commands accept a final `next_after` value for pagination.

Use a custom worker for multi-step payloads. The example word counter
expects a JSON string and performs a single step.

### Resume a job

Use the manual worker from the queue example above. Replace `C` with the
worker's live claim ID and `M` with the original message ID.

1. Send `get-work-checkpoint jobs C`. A new job has `progress.version` 0.
2. Send `checkpoint-work jobs C 0 847 1000 {"next_document":848}` after
   saving 847 outputs. The numeric arguments are the current version,
   completed units and total units. The last argument is a JSON object
   up to 1,024 bytes.
3. On the submitting thread, send `get-work-progress jobs M` for status
   and counts. Only the current worker can read the saved object.
4. After a retry, send `get-work-checkpoint jobs C` with the replacement
   claim ID. Validate the saved cursor and continue at document 848.
5. To discard the checkpoint, send `clear-work-checkpoint jobs C 1`
   with the latest version. Use the new version returned for any later save.

Saving does not renew a lease. Completion, cancellation and producer receipt
cleanup remove saved state. The built-in single-step word counter needs
no cursor. Custom workers choose when to save and how to resume.

### Recover failed jobs

On the original producer thread, use the returned batch ID for `B`
and a failed message ID for `M`.

1. Send `list-failed-work jobs B` or `list-failed-work jobs`. To continue,
   send `list-failed-work jobs B CURSOR` with `next_before_message_id`.
   Use `-` for `B` to page across batches.
2. Send `get-work-failure jobs M` for the latest failed attempts. Append
   `next_before_attempt_id` to read an older page.
3. Fix the cause first. Send `replay-work jobs M 0` using the inspected
   `replay_generation` in place of `0`, or `replay-failed-batch jobs B`
   to requeue just the eligible failures from that batch.
4. Follow the original message and batch IDs. A job can be replayed up
   to three times within the original 48-hour receipt window. Each new
   worker lease counts against its pool. Deduplicate effects by message ID.

The starter keeps producer callbacks available for that window and worker
callbacks for the lease. Explicit revocation still ends access.

### Start a worker pool

Use a dedicated production pull queue `jobs` with `max_concurrency` of
at least 2. Keep the main inbox. Add a copy of its endpoint and trigger
to `gregale.yaml` with endpoint slug `worker-count`, trigger slug
`worker-count-inbox` and `config.endpoint` set to `worker-count`.
The scripted worker processes **all eligible jobs** on this queue. It
counts words in JSON strings and retries other inputs.

1. Send `create-worker-pool jobs worker-count 2 30 1800 120`. This allows
   two concurrent workers and 30 attempts over 1,800 seconds. The last
   two numbers are optional lifetime and visibility in seconds.
2. Send `enqueue-batch jobs ["one two","three four five"]`. Use
   `get-batch jobs B` with the returned batch ID to see word counts.
3. On the creating thread, substitute the pool ID for `P` in
   `get-worker-pool P`, `pause-worker-pool P` and `scale-worker-pool P 1`.
   Scaling resumes a paused pool. `delete-worker-pool P` drains current jobs.

Reserve `pool-worker-` thread names for the platform. Replace
`word_count_result` in `src/model.rs` to implement your own worker. Treat
payloads as data. Keep the controller's callbacks live while it owns a pool.

## Remember a build number

The starter takes an explicit scope. Use `thread` for this thread, `agent`
for this app or `project` for apps in the same project. Keep secrets out
of memory. Treat shared values as untrusted data.

1. Send `remember-for agent last-build 2h {"build":42,"channel":"stable"}`.
   For a value without an expiry, use `remember agent last-build 42` instead.
2. On another thread of this app, send `recall agent last-build`. Copy the
   returned version as `V`.
3. Send `update-memory-for agent last-build V 2h {"build":43,"channel":"stable"}`
   to replace the value. Use `update-memory agent last-build V 43` for a
   replacement without expiry. Replace `V` with the actual UUID.
4. Try `list-memories agent` and `search-memory agent last-build`.
   Continue with `list-memories agent KEY` or
   `search-memory-after agent KEY last-build` using `next_after` as `KEY`.
5. Send `forget agent last-build V` with the latest version to delete it.

## Try recurring wake-ups

Use the same thread for these messages. The hosted toolset must offer
all four schedule tools.

1. Send `schedule 1m 3 check the latest build`. Keep the returned
   `schedule_id` as `S`. This requests three wake-ups a minute apart.
2. Send `list-schedules` to see the next wake-up. Each tick arrives as a
   subscription event containing the task. The scripted model demonstrates
   delivery. Connect a model with the appropriate tools to perform the task.
3. Send `get-schedule S` for recent delivery history or `get-schedule S 0`
   to start from the oldest retained entry. Continue with the returned
   `next_after_version`. For a long list, use `list-schedules CURSOR`
   with the returned `next_after`.
4. Send `cancel-schedule S` to stop early. Replace `S` with the actual ID.

## Exchange a private file

1. Send `sandbox-open` and keep the returned session ID as `S`.
2. Send `sandbox-write S report.txt hello world` and then
   `save-artifact S report.txt`. Keep the returned artifact ID as `F`.
3. Inspect it with `get-artifact F` or enter `list-artifacts`. After
   another agent accepts a handoff, send `share-artifact F HANDOFF 30m`
   from the file's owning thread.
4. On the other thread, use `list-artifacts`, then `sandbox-open`.
   Send `get-artifact F DEST copy.txt` with its new session ID as `DEST`.
   This replaces `copy.txt` if it exists.
5. The owner can send `delete-artifact F` to stop new reads. Use
   `sandbox-close SESSION` for each sandbox from its own thread.

Replace the placeholders with actual IDs. Each command needs the
corresponding tool in the hosted agent's offered toolset.

## Share a staging environment

1. Send `acquire-lock staging 15m` on one thread. Save its `lock_id` as `ID`.
2. Send `acquire-lock staging 5m 30m` on another thread. It waits up to
   30 minutes for a five-minute lease. Use `0s` for an immediate busy result.
3. On the first thread, send `lock-status ID`, then `renew-lock ID 5m`.
   Send `release-lock ID` when finished. The waiting thread receives its
   own grant automatically. A queued thread can withdraw with its own ID.

Replace `ID` with the returned UUID. Use `lock-holder staging` on either
thread to inspect the resource. Only work while your lease is held and
unexpired. Locks coordinate participants that honor them. They grant no
permissions and cannot stop other writers.

## Ask a person

Send `ask-human Which logs should I inspect? | staging | production` to a
thread. For free text, send `ask-human What changed before the incident?`.
The reply includes an `input_id`. A person can answer on the dashboard's
Agents page or through the CLI.

```sh
gregale agent input list
gregale agent input respond INPUT_ID --text staging
```

Replace `INPUT_ID` with the UUID. The answer wakes the original thread.
Use `input-status INPUT_ID` or `cancel-input INPUT_ID` there. Questions
expire after 24 hours by default. Replies provide information only. Keep
credentials out of questions and answers.

## Try an agent handoff

Deploy two starter apps with independent stores in the same account and
organization. For the receiving app, set the realtime endpoint slug and
the trigger's `config.endpoint` to `handoffs` in `gregale.yaml` before
deploying. Keep the `agent-inbox` channel and its ordered consumer group.

1. On the sending thread, send `handoff triage Check the deployment`.
   Replace `triage` with the receiving app slug. Save the returned
   `handoff_id` as `ID`.
2. The receiver inspects the offer in a new `handoff-ID` thread. Review
   the task there. To claim it, send `accept-handoff ID` on that thread.
3. After doing the work, send `complete-handoff ID Checks passed` on the
   receiving thread. The original thread receives the result.

Use `handoff-status ID` on either thread or `cancel-handoff ID` on the
sender. Replace `ID` throughout with the UUID. Use a fresh message ID
for each command. The scripted model only demonstrates the protocol.
It never treats task contents as commands or accepts work automatically.

## Try platform events

On the deployed agent, send `subscribe gregale.deployments deployment.failed`
as user text. The thread receives future failed production deployments of
its own app. No webhook setup is required. The same command accepts an
optional final app slug, which must identify this app for a workload token.

Try `subscribe gregale.storage object.created` to receive uploads to a
bucket of the app. Send `subscriptions` to list live registrations,
`events SUBSCRIPTION_ID` for recent matches, and
`unsubscribe SUBSCRIPTION_ID` to stop. Use a fresh message ID each time.

## Try signed events

Send these commands as user text on the same thread. Use a new message ID
each time. Replace the uppercase placeholders with IDs from the responses.

| Command | Result |
|---|---|
| `webhook web-watch` or `webhook external` | A public URL, webhook ID and expiry |
| `subscribe HOOK_ID watch.changed WATCH_ID` | A subscription to one Web Watch monitor |
| `subscribe HOOK_ID build.finished` | A subscription to an external sender's event |
| `subscriptions` or `subscriptions NEXT_AFTER` | A page of active subscriptions |
| `events SUBSCRIPTION_ID` | Recent receipts |
| `unsubscribe SUBSCRIPTION_ID` | Stops new matches |

For the sender, request the key with an authenticated
`POST /v1/agent-tools/webhooks/HOOK_ID/signing-key` on the Gregale API.
Keep the returned `signing_key` in the sender's secrets, outside the thread.
For Web Watch set `WATCH_WEBHOOK_URL` and `WATCH_WEBHOOK_SECRET`. For a
custom sender, sign the exact JSON bytes of a body containing a unique
`id`, matching `type` and current RFC 3339 `occurred_at`. Send the signature
as `X-Webhook-Signature: sha256=<lowercase HMAC-SHA256 hex>` with the
POST to the webhook URL. Treat event content as untrusted data.

## Settings

| Setting | |
|---|---|
| `DATABASE_URL` | Infinity's stores: an attached Postgres database. The tables are created on first use. |
| `AGENT_READ_TOKEN` | Enables `GET /threads/:id` and `GET /threads/:id/trace` for this bearer token |
| `TOOL_URL` | Optional: a RAP tool server that `lookup` is invoked on |
| `GREGALE_API_URL` | The Gregale API, and its toolset; defaults to `https://api.gregale.dev` |

## Test

```sh
cargo test
INFINITY_TEST_DATABASE_URL=postgres://localhost/agent_test?sslmode=disable cargo test
```

The second command also runs the store contract and a two-step agent against
a real Postgres.

## Private inbox delivery

The runtime resolves private tool replies through the configured Gregale API
with the app's workload token. Keep the new runtime in place while private
messages are pending. The control plane retains encrypted bodies for 48
hours. Your app still owns the conversation data it saves in Postgres.
