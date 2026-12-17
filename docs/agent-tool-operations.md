# Release and observe hosted agent tools

The hosted RAP endpoint advertises the tools a control-plane host offers.
The coding-agent MCP server has a separate catalog. Discovery requires
no credentials. Calling a hosted tool still requires a live thread and
the applicable authorization.

## Verify a candidate

1. Run `make agent-tools-readiness` from the repository root. This checks
   the [release inventory](../scripts/agent-tools/inventory.json) against
   actual handler responses with full and partial configuration. It checks
   dispatch routes, unique names, required arguments, and compatibility
   with jobs submitted without output contracts.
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
| MCP OAuth | Check the `mcp-oauth` group, account sealing, [guided authorization and human review](agent-mcp-actions.md), denial and single dispatch |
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
| Events, handoffs, human input, locks and memory | Agent store, callback delivery, thread revocation and cleanup |
| Queues and pools | PostgreSQL queue store, pull binding and configured worker endpoint |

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

An `answered` request received an immediate reply. A `deferred` request
returned before the reply. Neither proves successful business execution.
Queue outcomes include `invalid`, `blocked`, `stale`, `limited`, `waiting`,
`timeout` and `completed`. A delivery can be `published`, `gone`,
`conflict` or `error`. A conflict means the message ID already has a
different reply. Inspect repeated errors before retrying external work.
A scheduled sleep or subscription event uses a separate delivery path.
Request counts and byte counts are operational signals. They do not
measure tokens, compute time or charges.
