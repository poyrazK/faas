# Release and observe hosted agent tools

The hosted RAP endpoint advertises the tools a control-plane host offers.
The coding-agent MCP server has a separate catalog. Discovery requires
no credentials. Calling a hosted tool still requires a live thread and
the applicable authorization.

## Verify a candidate

1. Run `make agent-tools-readiness` from the repository root. This checks
   the [release inventory](../scripts/agent-tools/inventory.json) against
   actual handler responses with full and partial configuration. It checks
   dispatch routes, unique names, [required arguments](../scripts/agent-tools/required.json),
   [argument types](../scripts/agent-tools/types.json) and compatibility with
   jobs submitted without output contracts. An empty schema in the type
   inventory permits arbitrary JSON. Review contract changes against the
   tool handler before updating either inventory. Every listed input property
   must be present, including optional selectors. The three enqueue tools
   omit `required_artifacts` when publications are disabled.
2. Use a disposable PostgreSQL database and run
   `go test -count=1 ./pkg/apid/agents ./pkg/state/agents`. Start with an
   empty public schema. Run `make migration-lint` and
   `make version-skew-check` against the intended base. After integrating
   main, regenerate the schema snapshot and SQL clients before building
   the release. The [compatibility guide](release-compatibility.md) explains
   deployment order.
3. Apply the data migrations first. Verify the sandbox action check
   preserves all browser actions already present. Upgrade control-plane
   hosts and the affected sandbox workers before enabling new producers.
   Keep the previous worker configuration available through the canary.
4. Capture discovery from the **target** host. Supply its own HTTPS origin.
   The checker verifies the invocation URL so a staging response pointing
   to production fails the gate.

```sh
origin=https://api.gregale.dev
curl -fsS "$origin/v1/agent-tools/.well-known/rap-toolset" > manifest.json
python3 scripts/agent-tools/verify.py --origin "$origin" manifest.json
```

Without `--group` the check expects the full inventory. For a staged rollout
use repeated `--group` arguments to select exactly the enabled groups.
Core is always included. Use `--group core` for the original five tools.
Missing, unexpected, duplicate and malformed entries fail the check. Exit
status 1 means a mismatch. Exit status 2 means invalid input.

| Group | What to verify on the target |
| --- | --- |
| Core | Callback signing, inbox delivery, sleep scheduler, browser and run services |
| Task and pipeline | Execution API, V2 and task switches, plus pipelines for pipeline calls |
| MCP | Task switches and catalog, upgraded outboundd, a [published connection](agent-mcp-connections.md) and its Runs integration grant |
| MCP OAuth | Apply the [database migration](../migrations/20261221072427100_agent_mcp_actions.sql), configure the account seal domain, and enable `FAAS_MCP_PRIVATE_TOOL_INVOCATION=1` and `FAAS_AGENT_MCP_OAUTH=1` on apid. Check the `mcp-oauth` group, [guided authorization and human review](agent-mcp-actions.md), denial and single dispatch. |
| Diagnostics | Enable `FAAS_AGENT_OBSERVABILITY=1` and check `observability`. The separate `log-search` group also needs `FAAS_LOG_SEARCH_ENABLED=1`. |
| Infrastructure | Add `FAAS_AGENT_INFRASTRUCTURE=1` for `infrastructure`. Check [project visibility, pagination and resource metadata](agent-infrastructure.md). |
| Object storage | Add `FAAS_AGENT_STORAGE=1` to observability for `storage`. Use [a dedicated bucket and agent grant](agent-storage.md) to check visibility and revocation. |
| Object imports | Expect `storage-object-imports` when storage reads and artifacts are available. Upgrade agentd before enabling imports on the API host. Verify a binary file can reach an offline sandbox in its own thread. |
| Object import batches | Expect `storage-batch-imports` with the same capabilities as single imports. [Submit a batch](agent-storage.md#import-a-batch-into-a-sandbox) with a missing object and verify that the other entries can finish and that receipt replay adds no actions. |
| Download links | Enable `FAAS_AGENT_STORAGE_LINKS=1` for `storage-links`. Check expiry and version selection using a disposable object in a private thread. |
| Storage writes | Enable `FAAS_AGENT_STORAGE_WRITES=1` for `storage-writes`. Check denial, a create-only conflict, grant revocation and an exact version deletion with receipt replay. |
| Artifact uploads | Expect `storage-artifact-uploads` when both `storage-writes` and `artifacts` are available. [Copy a saved file](agent-storage.md#upload-a-saved-artifact) and verify that an expired or shared source is refused. |
| PostgreSQL | Add `FAAS_AGENT_POSTGRES=1` to observability for `postgres`. Verify [binding and data scope checks](agent-postgres.md) on a disposable database. |
| PostgreSQL exports | Enable `FAAS_AGENT_POSTGRES_EXPORTS=1` with PostgreSQL reads and artifacts for `postgres-exports`. [Export a bounded query](agent-postgres.md#export-a-query-to-csv), then verify the CSV, truncation flag and receipt replay. |
| Jobs | Set `FAAS_AGENT_JOB_GRANTS` for the `jobs` group. A `run` grant enables `job-runs` when owner approvals are available. Verify [job visibility, approval and receipt replay](agent-jobs.md). |
| Stored workflows | Set `FAAS_AGENT_STORED_WORKFLOWS=1` for `stored-workflows` and add `FAAS_AGENT_WORKFLOW_RESUME=1` for `workflow-resume`. Verify [inbox app boundaries, owner review and continuation receipts](agent-stored-workflows.md). |
| Approval inbox | Apply the inbox migration and set `FAAS_AGENT_APPROVAL_INBOX=1` for `approval-inbox`. Verify [thread isolation and decision delivery](agent-approval-inbox.md). |
| PostgreSQL migrations | Enable `FAAS_AGENT_POSTGRES_MIGRATIONS=1` and interactive schema runs for `postgres-migrations`. Check owner denial, changed schema and one-time execution. |
| Costs | Add `FAAS_AGENT_COSTS=1` to observability for `costs`. Check usage access and compare [a scaling estimate](agent-infrastructure.md) with the native preview. Confirm the key's spend stays unchanged. |
| Release recovery | Add `FAAS_AGENT_CHECKED_ROLLBACK=1` and check `release-recovery`. Test [planning, owner review, resume and serving health](agent-incident-response.md) on a disposable app. |
| App changes | Enable observability and `FAAS_AGENT_APP_CHANGES=1` for `app-changes`. Set `FAAS_AGENT_PUBLIC_ENV_KEYS` for `env-changes`. Verify [owner approval, stale plans and receipt recovery](agent-app-changes.md). |
| Releases | Add `FAAS_AGENT_RELEASES=1` to app changes for `releases`. Test [deployment inspection, a GET and approved promotion](agent-release-tools.md) on a disposable app with a serving predecessor. |
| Desktop and sandbox | Respective session openers and compatible worker versions |
| Artifacts and publications | Exec sessions, browser session store and object storage. Publications also require queues |
| Schedules | Retained history and schedule delivery |
| Missions, mission channel and directory | Upgrade every apid, then expect `missions`, `mission-channel` and `directory`. Discovery lists these tools on every host; the platform flags `agent_missions`, `agent_mission_channel` and `agent_directory` decide which accounts can use them. Verify a refusal with the flag off, then start and cancel a mission with it on. |
| Events, handoffs, human input, locks and memory | Agent store, callback delivery, thread revocation and cleanup |
| Marketplace | Expect `market` once any service was ever listed on the platform; an apid host notices within one sweep. The platform flag `service_marketplace` decides which accounts can use the tools. Verify a call to a service that is not enabled is refused, then a paid call, its receipt replay and its charge. |
| Queues and pools | PostgreSQL queue store, pull binding and configured worker endpoint |

## Deliver private inbox messages

Upgrade the agent runtime before enabling the new tools. The bundled Rust
and Node starters accept both ordinary callbacks and private references.
Custom consumers must resolve references before handing data to the RAP
bridge. Keep resolution available throughout a rollback until outstanding
messages have drained.

Apply migrations through `20261217122042340_agent_queue_reply_delivery.sql`
before upgrading API replicas. Once all writers are upgraded, deferred
calls and immediate changes such as memory writes reserve their result
message ID before dispatch. Queue and worker pool writes check the same ID
before committing. A conflicting call returns HTTP 409. A conflicting
batch fails as a whole.

For a transport retry, reuse the original tool call ID, provider call ID,
operation, arguments and issuer. New inbox reservations and queue receipts
ignore JSON object key order and preserve array order. For calls made on
older hosts, resend the original argument encoding. During a rolling
upgrade, route retries to upgraded hosts. An invalid ID returns HTTP 400
before reservation, so you can correct it and retry.

If the call has a pending callback or an answer, the API acknowledges
the retry without starting work again. If another request is still
dispatching the call, the API returns HTTP 503. Retry with backoff.
Dispatch has a two-minute timeout. After a crash the lease expires within
135 seconds. The lease only covers dispatch, so a longer run can still
complete normally.

Reservations retain a request fingerprint and the original grant for at
least 32 days. They contain neither callback URLs nor arguments. A pending
callback keeps its reservation until delivery settles. The inbox records
the answer in the same transaction as publication. A worker that loses
its delivery acknowledgment can settle the call after history expires
without publishing a second result. A delayed answer keeps its record for
at least 48 hours after publication.

Human questions and lock requests become eligible for follow-up events
when their subscription receipt commits. Retry an interrupted registration
from an older host with the same call to restore it without a second receipt.

Queue and worker pool receipts record delivery with the inbox append.
Upgrade every writer and delivery worker to enforce this check. An older
host can leave a delivery unmarked. If its message has already expired
from history, a retry can still publish it again.

Delivery and private resolution check the original issuer's membership.
Upgrade every schedule worker to enforce this check for one-shot sleeps.
A revoked grant cancels the pending wake. A temporary lookup failure uses
the schedule's retry policy.

The upgrade protects pending callbacks and one-shot sleeps from competing
inbox posts. Retrying a GitHub subscription from an older host preserves
its original issue time even when the registration reply has expired.
Legacy callbacks without a reservation can drain for up to 32 days from
issuance. For legacy sleeps the window starts at schedule creation.
Drain them before relying on issuer revalidation, since the upgrade cannot
reconstruct issuer details that were never saved.

For a private tool result or event, the decoded inbox data contains only
`{"gregale_inbox_payload":"<uuid>"}`. The consumer group and trigger
ledger carry that reference. The control plane seals the original body
with the account key in the same transaction as the inbox append. A retry
reuses the same message sequence and reference.

Send a `POST` to `/v1/agent-tools/inbox/resolve` on your configured Gregale API
origin with the app's `gregale:agents` workload token. Copy the endpoint
from the trigger record and the other routing fields from its metadata.

```json
{
  "gregale_inbox_payload": "<uuid>",
  "endpoint_id": "<endpoint uuid>",
  "thread_id": "triage",
  "message_id": "<message id>",
  "kind": "tool_result"
}
```

Use the returned JSON as the original callback. The same request accepts
`kind` set to `event` for subscriptions. Retry temporary failures before
acknowledging delivery. A missing, revoked, mismatched or expired reference
returns HTTP 404 with the header `Gregale-Inbox-Status: gone`. Acknowledge
that response. Retry an unmarked 404 because an older API replica may
still be serving traffic. References expire 48 hours after publication. A consumer
that stores the resolved text in its own conversation history is responsible
for protecting that copy. The migration applies to new deliveries and leaves
existing history unchanged.

## Canary a job before rollout

Discovery proves which tools are offered. Verify execution separately with
a private test app and dedicated pull queue. Use a canary account that
has the agents capability. Do not post tokens or tool arguments in the
release record.

1. Use [the output contract example](agent-work-queues.md#require-job-outputs)
   and submit a dependent job. Claim the first job from a worker thread.
2. Omit a required field or file at completion. Expect `invalid`, a usable
   claim and a blocked child. Repeat the same call ID and arguments to
   verify the original reply survives retries.
3. Submit a corrected result with a fresh call ID on the same claim.
   Verify one completed attempt, an accessible named output and an eligible
   child. Verify that another thread cannot read the old claim.
4. Repeat with [a worker pool](agent-worker-pools.md), then complete a job
   without a contract. Check the thread trace and control-plane metrics.
   Record the release revision, selected groups, pass/fail and timestamps.

Hold rollout if any host fails discovery, a callback cannot be delivered,
a bad result releases a child, or a worker cannot settle ordinary work.
Pause new producers and pools, drain or cancel contracted jobs, and keep
compatible consumers running for outstanding leases. Roll binaries back
with the expanded schema in place. Dropping the contract table cancels
unfinished contracted jobs. See the [contract decision](adr/20261215160800-agent-work-contracts.md).

## Diagnose a call

For an individual thread, open the authenticated
[Rust starter trace](../cmd/gregale/templates/agent-infinity-rust/README.md#inspect-tool-calls).
Inspect the oldest waiting calls and the latest failed validation. A long
sleep or an intentional wait for human input may be healthy.

On the control plane, find the structured `agent tool` log entry. Search
for its `call_key` to follow the same invocation through retries and
background replies across replicas. The key is a digest scoped to the
account, endpoint, thread and result message. It is a correlation aid,
never a credential. Spans named `agent.tool.invoke` and
`agent.tool.deliver` carry the same key, operation and outcome. They
record byte counts without arguments, result content or callback URLs.

The metrics below use the daemon's configured prefix. Labels use known
tool names or `unknown`. The call key stays out of metric labels.

| Metric suffix | Interpretation |
| --- | --- |
| `agent_tool_requests_total` | Attempts reaching dispatch after callback verification, by tool and outcome. A repeated request counts again |
| `agent_tool_dispatch_seconds` | Histogram of admission and dispatch time by tool. A deferred operation's later wait is excluded |
| `agent_tool_in_flight` | Dispatches currently running on this replica |
| `agent_tool_deliveries_total` | Attempts to publish delayed run, task, pipeline, browse, browser, desktop, sandbox and queue replies |

An `answered` request published a reply or acknowledged an existing answer.
A `deferred` request returned while the reply was pending. Neither outcome
proves successful business execution.
Queue outcomes include `invalid`, `blocked`, `stale`, `limited`, `waiting`,
`timeout` and `completed`. A delivery can be `published`, `duplicate`, `gone`,
`conflict` or `error`. A duplicate means a queue receipt confirmed an
earlier delivery and the worker skipped the append. A conflict means the
message ID already has a different reply. Inspect repeated errors before
retrying external work.
A scheduled sleep or subscription event uses a separate delivery path.
Request counts and byte counts are operational signals. They do not
measure tokens, compute time or charges.
