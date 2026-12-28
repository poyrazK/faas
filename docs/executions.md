# Disposable isolated runs

Gregale Runs executes caller-supplied Node.js or Python source in a fresh
Firecracker microVM. Code runs are in beta on every plan;
Free includes plain runs only (see [Limits](#limits)). The runtimes are `node22`, `node24`, `python312` and
`python313`. The VM receives loopback-only networking, bounded CPU,
memory, scratch space, and output limits, then is destroyed before the result
becomes terminal. Runs never expose a customer-mounted disk or preserve guest
state between requests. A run may include a bounded multi-file source bundle;
the files are sealed with the request and materialized only in the guest's
ephemeral scratch filesystem.

See the [customer examples](../examples/gregale-run/README.md) for runnable CSV
reports, structured invoice checks, parallel task reports, failed-branch recovery
and an Agent report tool.

## Run or sandbox?

Use a run for one piece of code. Use a [sandbox session](sandbox-beta.md) for
ongoing work.

| Your agent needs | Use |
| --- | --- |
| Exact arithmetic, parsing, transforming data, checking an algorithm | A run |
| Many independent snippets at once, each isolated from the others | Runs |
| Packages, a shell, files or variables that survive between calls | A sandbox |
| A network, a browser, or a server it can open | A sandbox |
| The Free plan | Either: Free includes one of each at a time |

A run has nothing to create, close or clean up. An agent can have both tools:
say in each description when to pick it.

## Give an agent a `run_code` tool

Each call to this tool runs the model's code in a new microVM and hands back the
result and stderr, so the model can fix its own mistakes. Install the SDK with
`npm install @gregale/sdk-node zod`, and create a key that can only use runs with
`gregale key create my-agent --scopes runs:write`.

```js
import { createClient } from '@gregale/sdk-node/preview';
import { z } from 'zod';

const gregale = createClient('https://api.gregale.dev', { token: process.env.GREGALE_API_KEY });

const description = `Run one piece of Python or Node.js code in a fresh isolated microVM.
Python defines main(input, context); Node.js default-exports a function (input, context). The return value must be JSON.
The code has no network and only the standard library, and nothing is kept between calls.`;

const parameters = z.object({ runtime: z.enum(['python313', 'node24']), source: z.string() });

async function runCode({ runtime, source }) {
  const run = await gregale.runExecution({ runtime, source, limits: { timeout_ms: 10_000 } });
  const { status, result, stdout, stderr, failure } = run;
  return JSON.stringify({ status, result, stdout, stderr, failure });
}
```

Then register it with your agent SDK:

```js
// Claude, Anthropic SDK: pass to client.beta.messages.toolRunner({ tools: [claudeTool], ... })
import { betaZodTool } from '@anthropic-ai/sdk/helpers/beta/zod';
const claudeTool = betaZodTool({ name: 'run_code', description, inputSchema: parameters, run: runCode });
```

```js
// OpenAI Agents SDK: pass to new Agent({ tools: [openaiTool], ... })
import { tool } from '@openai/agents';
const openaiTool = tool({ name: 'run_code', description, parameters, execute: runCode });
```

```js
// Vercel AI SDK: pass to new ToolLoopAgent({ tools: { run_code: aiTool }, ... })
import { tool } from 'ai';
const aiTool = tool({ description, inputSchema: parameters, execute: runCode });
```

The [complete examples](../examples/run-code-tool/README.md) add cancellation and
tests. An agent that connects to Gregale over [MCP](mcp.md) needs none of this:
it already has `gregale_run_code`.

Leave `memory_mb` out unless the code needs more: the default 128 MB is the size
Gregale keeps ready to start fastest. Treat the output as untrusted data.

## CLI

```sh
gregale run --runtime node22 --file handler.js --input '{"url":"https://example.invalid"}' --wait
gregale run --runtime node22 --file handler.js --follow
gregale run --runtime node22 --file handler.js --follow --json
gregale run --runtime node22 --dir . --entrypoint src/index.mjs --wait
gregale run --runtime node24 --file handler.ts --wait
gregale sandbox list --status running --json
gregale sandbox list --workflow-id incident-42 --json
gregale sandbox workflow incident-42 --json
gregale sandbox workflow run --manifest incident.json --json
gregale sandbox workflow run --manifest incident.json --managed
gregale sandbox workflow run --manifest incident.json --dry-run --json
gregale sandbox capabilities --json
gregale sandbox status <execution-id>
gregale sandbox cancel <execution-id>
```

`--watch` implies `--wait` and follows the resumable execution event stream,
printing stdout/stderr as they arrive. If the connection drops, the CLI
reconnects from the last event ID without duplicating output. Combine it with
`--json` to emit one NDJSON object per event (`type`, `id`, and `data`); the
terminal event also includes the complete `receipt` for agent consumers.

`--input` accepts inline JSON, `@path.json`, or `-` for stdin. `--file` accepts
only a regular, non-symlink file. `--dir` walks regular files below the
directory (skipping `.git`), rejects symlinks and special files, and enforces a
256-file / 1 MiB source cap before upload. `--entrypoint` must be a normalized
relative path present in the bundle. Repeat `--artifact-input
RUN_ID:ARTIFACT_NAME=DESTINATION_PATH` with `--dir` to stage successful
same-account run artifacts in that bundle. Use `--json` for a machine-readable
receipt.

### TypeScript

`node22` and `node24` run TypeScript without a build step:

```ts
// handler.ts
export default async (input: { value: number }): Promise<number> => input.value + 1;
```

```sh
gregale run --runtime node24 --file handler.ts --input '{"value":41}' --wait
gregale run --runtime node24 --dir . --entrypoint src/main.ts --wait
```

Node removes the types and runs what is left:

- Types are not checked. Run `tsc --noEmit` first if you need that.
- `enum`, namespaces with code, parameter properties and `.tsx` files are not
  supported.
- Imports name the file with its extension, as in `import { add } from
  './lib.ts'`, and import types with `import type` or `type`.

`--source` and the API's `source` field are always JavaScript. Over the API, send
TypeScript as `files` with an `entrypoint` that ends in `.ts`. An older CLI also
sends `--file` as JavaScript; use `--dir` there.

### Retry a source Run submission

Give a logical submission a stable key when it may need to be retried:

```sh
gregale run --runtime python313 --file analyze.py --input @input.json \
  --idempotency-key customer-42-report-1 --wait --json
```

Reuse the key with the same source, input, dependency profile, limits and artifact
references, on the same API origin and account and with the same API-key family.
Keys contain 1–255 printable ASCII characters without spaces. On a fully
upgraded control plane, the API commits the key and Run atomically and retains
the binding for 24 hours from admission. A retry returns the same Run's current
receipt with `Idempotent-Replayed: true`, even after it finishes, quota fills,
or an artifact grant is consumed. Concurrent retries wait for the admission
transaction. Changing the request while reusing a live key returns
`422 idempotency_key_reused`.
Choose a new key for a new logical task. Without this flag, each CLI invocation
gets a new SDK-generated key, even when the source is identical.

If submission ends without a readable receipt, retry the same request and key
within that window to recover its receipt. Keep the source, input and artifact
references unchanged. After expiry, the same key can create another Run.
Requests admitted before atomic admission may return `409` for a legacy key;
inspect `gregale sandbox list` for their existing receipt before submitting new
work. An empty list does not establish that the original request failed.
Idempotent admission does not guarantee exactly-once execution or external
side effects. This option applies to source Runs; image runs have a separate
submission and interactive-attachment contract.

With `--wait` or `--follow`, a failed, timed-out, out-of-memory or cancelled Run
returns a nonzero CLI exit code, including with `--json`. A queued receipt from
a command without either waiting option confirms admission only.

Agents can call `gregale sandbox capabilities --json` before submitting work. The
response reports the account's Runs entitlement, accepted runtimes and
profiles, network mode, plan limits, and fixed request caps. It lets an agent
reject or resize work locally before upload.

## API

The API requires a Bearer API key. A key granted only `runs:read` and/or
`runs:write` sees runs created by that key family. Separate agent keys in the
same account therefore have independent receipts, event streams, cancellation
rights, and artifact handoff. Existing broad keys with `admin`, `apps:read`, or
`deploy:write` retain account-wide access; dashboard sessions remain account
wide as well.

* `POST /v1/executions` — admit a run and return a queued receipt; requires `runs:write`, `deploy:write`, or `admin`.
* `GET /v1/executions/capabilities` — read the account's Runs admission contract and request limits; requires `runs:read`, `runs:write`, `apps:read`, or `admin`.
* `GET /v1/executions` — list receipts visible to the caller with `limit`, `offset`, and optional `status` filters; requires `runs:read`, `runs:write`, `apps:read`, or `admin`.
* `GET /v1/executions?workflow_id=...` — list receipts in one workflow, with the same visibility and pagination rules.
* `POST /v1/execution-workflows` — store an encrypted sequential plan and continue admitting Runs after the client disconnects; requires `runs:write`, `deploy:write`, or `admin`.
* `GET /v1/execution-workflows/{workflow_id}` — aggregate lifecycle counts and terminal-run usage, plus server-managed continuation status when present.
* `GET /v1/executions/{id}` — read the current or terminal receipt; requires `runs:read`, `runs:write`, `apps:read`, or `admin`.
* `GET /v1/executions/{id}/events` — stream ordered status/output events over SSE; reconnect with `after` or `Last-Event-ID`; requires `runs:read`, `runs:write`, `apps:read`, or `admin`.
* `DELETE /v1/executions/{id}` — request idempotent cancellation; requires `runs:write`, `deploy:write`, or `admin`.

`runs:write` includes Reads, so an agent can create work and inspect its
receipt and event stream using one narrow key. The stable owner identity belongs
to the API-key family and survives key rotation. Runs created before ownership
tracking have no agent owner; only broad account principals can see them.
Creating a new API key creates a new agent boundary, even when it receives the
same Runs scopes as another key.

Once a Run is running its receipt carries `start_path`: `template` when its
VM was restored from one captured for the Run's runtime, memory and ephemeral
disk, `cold_boot` when a new VM was booted. Both run the same program in the
same isolation; a template only starts sooner. The field is absent while the
Run is queued or restoring and on a Run that never started. It explains start
time and is not a guarantee: any Run may cold boot.

An orchestrator can set `workflow_id` and an optional `step_label` on each
`POST /v1/executions` request. The workflow ID is a caller-generated grouping
value (1–96 ASCII letters, digits, periods, underscores, colons, or hyphens);
the step label is bounded to 128 UTF-8 bytes. The label requires a workflow ID.
Both values are control-plane metadata: the guest receives neither field, and
each execution still uses a new microVM and ephemeral scratch filesystem.

Workflow filters and summaries follow the same ownership boundary as run
receipts. If two agent keys happen to use the same workflow ID, each narrow key
sees only its own runs and usage. Sharing an artifact through a one-time grant
does not expose the producer's workflow metadata. Broad account credentials
can aggregate all matching runs. The workflow summary reports counts for every
lifecycle state; its wall time, CPU time, output bytes, and maximum per-run peak
memory cover terminal runs only.

`gregale sandbox workflow run --manifest PLAN.json` is a restartable runner for
agent-owned plans. Add `--dry-run` to validate the plan and preview its current
receipt state, dependency readiness, account concurrency cap, and available
parallel slots without creating Runs. Step states distinguish dependency-ready
work, waiting dependencies, in-progress receipts, failed contracts, blocked
dependents, and steps withheld by fail-fast policy. The preview reads workflow
receipts and (when new steps can be admitted) current Runs capabilities. It
does not reserve quota; admission and limits may change before the actual run,
which repeats preflight. The command runs steps sequentially by default; set
`max_parallel_steps` to opt into bounded fan-out. The runner caps that value at
the account's current `MaxConcurrentRuns` limit, so an agent can run independent
work concurrently without bypassing its account quota. Each step remains an
ordinary Run with its own fresh, disposable VM and namespaced step label;
Gregale persists its receipt, event log, result, and artifacts as usual. The
label contains a short digest of the complete manifest, including its version
and every step request, so changing a later step cannot silently reuse earlier
receipts. The control plane enforces one `gwf:` step receipt per workflow and
API-key family; if two copies of the same manifest resume at once, the runner
adopts the receipt created by the other copy. Before creating Runs, the CLI
checks every pending step against the account's current runtime, profile,
network, and statically knowable request limits. The API checks again at
admission because capabilities can change after preflight, and artifact size
and ownership depend on the producer's stored receipt.
Each step may declare a `result_schema` to validate its JSON output locally
before the runner admits any dependent step. A mismatch is reported in
`result_contract_failures`; the Run receipt remains visible with its original
Run status, and dependents treat the output as `contract_failed`. Schemas use
JSON Schema Draft 2020-12, may use local fragment references, and cannot fetch
external resources. A schema is limited to 64 KiB and all schemas in one
manifest to 1 MiB.
Later steps can consume the previous JSON result or explicitly named artifacts
from earlier successful steps. If a step uses artifact inputs with inline
`source`, the runner wraps that source as a one-file ephemeral bundle. If the
CLI exits or the machine restarts, rerun the same manifest and workflow ID:
completed steps are reused, in-flight steps are watched to terminal state, and
later steps continue only after their dependencies succeed. By default, a
failed Run stops admission of new steps while already-started Runs settle. Set
`failure_policy` to `continue_independent` to keep admitting independent
branches after a Run reaches a failed, timed-out, or canceled state. Ordinary
dependents of an unsuccessful step are reported in `blocked_steps`. A step
using `include_dependency_results` waits until all direct dependencies settle
and receives their statuses, so it can summarize partial results; a failed Run
or result contract still makes the overall workflow incomplete and the command
exits with an error. Artifact handoffs still require a successful producer.
Control-plane, submission, and local handoff errors keep the runner fail-fast.
The runner does not retry terminal failures or cancel a Run when local waiting
is interrupted, so it will not silently repeat a side effect. In default local
mode, the manifest remains with the caller and must be supplied again; it does
not create a server-side workflow definition. JSON output includes a `plan_id`
digest, a `complete` flag, result contract failures, any blocked step labels,
and Run receipts if local waiting is interrupted. Use a new `workflow_id` when
you want to run an edited manifest.

Add `--managed` to submit a bounded DAG to the control plane. Gregale stores
the plan encrypted with the host age identity, admits ready steps up to
`max_parallel_steps` and the account's concurrent Run limit, and resumes from
Run receipts after a platform restart or a CLI disconnect. Every step still runs in
its own fresh, disposable VM. `depends_on` declares prerequisites;
`input_from_previous_result` passes the preceding successful Run's JSON result,
and `include_dependency_results` passes a status/result object for every direct
dependency to a fan-in step. `failure_policy: fail_fast` stops new admissions
after a failed Run while already-admitted Runs settle. With
`continue_independent`, Gregale can keep running unrelated branches, and a
fan-in step that includes dependency results can inspect failed or blocked
dependency statuses. The manifest is erased from the workflow job at terminal
state. A step can also declare `artifact_inputs` from an earlier step's
`output_files`; Gregale adds that producer as a dependency and stages the
verified artifact in the consumer's fresh files bundle. The CLI converts
inline source to an entrypoint bundle when needed. Direct API requests with
artifact inputs must provide `request.entrypoint` and `request.files`. Artifact
bytes remain in ordinary bounded Run receipts and are copied into the next
Run's sealed request; guest filesystems remain disposable, with no persistent
disk. `gregale sandbox workflow <workflow-id>` reports managed status and the
number of admitted steps alongside normal Run counts. Managed steps can declare
the same bounded `result_schema` contract as local workflows. The control plane
checks each successful Run result before admitting dependents and retains the
original Run receipt status. A mismatch appears as `contract_failed` in fan-in
input, omits that dependency's result, blocks ordinary dependents, and fails the
overall workflow. With `continue_independent`, unrelated branches and fan-in
steps that include dependency results can still proceed. Managed schemas use
Draft 2020-12 and local fragment references; external resources are not loaded.
Each account can have 16 active managed workflows; a terminal workflow
releases its queue slot.

The manifest supports up to 16 steps. `max_parallel_steps` accepts 1 through 8
and defaults to 1 for existing manifests. `failure_policy` accepts `fail_fast`
(the default) or `continue_independent`. Dependencies must name earlier steps,
which keeps the manifest topologically ordered. `depends_on` declares
dependencies explicitly; previous-result and artifact handoffs also add their
producer as a dependency. `include_dependency_results` passes one object keyed
by direct dependency label. Each value contains `status` and, when the Run
succeeded with valid JSON output, `result`. For example, a failed Run is
`{"status":"failed"}`, a blocked step is `{"status":"blocked"}`, and a
successful dependency can be `{"status":"succeeded","result":{"count":12}}`.
A successful Run whose result violates its declared schema is reported as
`{"status":"contract_failed"}` and does not pass a result downstream. With
`continue_independent`, this lets an aggregator inspect partial results after
every dependency settles. An artifact input still requires its producer to
succeed. The runner uses receipts and result or artifact handoffs between
fresh Runs; it does not provide persistent disks or a shared guest filesystem.

```json
{
  "workflow_id": "incident-43",
  "version": "v1",
  "max_parallel_steps": 4,
  "failure_policy": "continue_independent",
  "steps": [
    {
      "label": "logs",
      "result_schema": {
        "type": "object",
        "required": ["count"],
        "properties": {"count": {"type": "integer"}}
      },
      "request": {"runtime": "python313", "source": "def main(input, context): return {'count': 12}"}
    },
    {
      "label": "metrics",
      "request": {"runtime": "python313", "source": "def main(input, context): return {'errors': 2}"}
    },
    {
      "label": "deployments",
      "request": {"runtime": "python313", "source": "def main(input, context): return {'recent': []}"}
    },
    {
      "label": "summarize",
      "depends_on": ["logs", "metrics", "deployments"],
      "include_dependency_results": true,
      "request": {"runtime": "python313", "source": "def main(input, context): return input"}
    }
  ]
}
```

```json
{
  "workflow_id": "incident-42",
  "version": "v1",
  "steps": [
    {
      "label": "collect",
      "request": {
        "runtime": "python313",
        "source": "def main(input, context): return {'items': []}",
        "output_files": ["evidence.json"]
      }
    },
    {
      "label": "analyze",
      "input_from_previous_result": true,
      "artifact_inputs": [
        {"from_step": "collect", "name": "evidence.json", "path": "input/evidence.json"}
      ],
      "request": {
        "runtime": "python313",
        "source": "def main(input, context): return input"
      }
    }
  ]
}
```

Step labels are unique within the plan. Its short `version` is namespaced into
the persisted step labels. Keep the manifest unchanged when resuming the same
workflow ID and version: the runner reuses matching step receipts and does not
compare source contents. Use a new workflow ID whenever an already-started plan
changes. Each step still gets its own normal Run limits, execution, result
budget, and billing.

```json
{
  "workflow_id": "incident-42",
  "step_label": "collect logs",
  "runtime": "python313",
  "source": "def main(input, context): return {'items': input}"
}
```

The response receipt echoes the workflow metadata. Use
`GET /v1/executions?workflow_id=incident-42` to inspect its visible run receipts
and `GET /v1/execution-workflows/incident-42` for aggregate counts and usage.

Successful submissions and accepted cancellation requests emit the account
audit events `execution.created` and `execution.cancel_requested`. For API-key
requests, the audit actor is `api:<key-id>` and the metadata includes the key
ID and sanitized label. The payload records the execution ID, runtime, and
normalized profile; it excludes source, input, result, stdout/stderr, artifact
bytes, and host details.

The event stream is backed by a bounded control-plane replay log. It does not
provide a persistent guest workspace: each run still uses a fresh microVM and
its ephemeral scratch filesystem is destroyed before terminal acknowledgement.

If a watcher falls behind the retained log, the stream emits a `gap` event
with `execution_id` and `through_sequence` before continuing at the oldest
retained event. The CLI warns about the missing output; JSON watchers receive
the gap as an event. Read the complete stored stdout/stderr from the terminal
receipt with `gregale sandbox get RUN_ID`. The receipt's `output_truncated`
describes the execution's output byte limit, independently of replay retention.

`GET /v1/executions/capabilities` is a read-only account-scoped preflight for
agents. Its profile matrix describes the API contract and declared package
set, while `limits` contains plan-specific resource bounds and fixed bundle and
artifact caps. `admission_available` says your plan includes runs and Gregale
is accepting them. It does not reserve capacity for a run.

Output is stored in that replay log while the program is still running, and the
stream ends with an event that carries the final status.

### Request

The v1 runtime set is `node22`, `node24`, `python312`, and `python313`.
`network.mode` is always `none`; dependency installation, secrets, environment
injection, and persistent volumes are intentionally not supported. Source
bundles contain regular file bytes only—there is no symlink, device, or host
path representation. Source and input are encrypted before durable admission
and are never returned by reads.

## Plans, billing and output retention

### Limits

| Plan | Unfinished runs (queued or running) | Runs in any 24 hours | Longest run | Most memory | Output kept |
| --- | --- | --- | --- | --- | --- |
| Free | 1 | 200 | 10 s | 256 MB | 1 day |
| Hobby | 1 | no daily limit | 10 s | 512 MB | 7 days |
| Pro | 5 | no daily limit | 30 s | 1,024 MB | 30 days |
| Scale | 20 | no daily limit | 30 s | 1,024 MB | 90 days |

**Free.** A Free account needs a verified email to run code. Its runs have no
network, wait behind paid runs when Gregale is busy, and share the plan's 20
GB-hours a month with your apps: using those up stops both. Run number 201 in 24
hours gets `429 plan_limit_runs_per_day`. Named hosts, stored files, dependency
environments and workflows need Hobby or above.

**Billing.** A run is billed like an app instance or a job task: its memory
plus 8 MB for every second it runs, `(memory_mb + 8) × ceil(wall_time_ms / 1000)`
MB-seconds. Wall time starts when the VM starts booting or restoring and ends
when it is torn down. Time spent queued is free, and a run cancelled before it
starts costs nothing. Every run that reached a VM is billed for the time it
used, whatever its outcome (succeeded, failed, timed out, out of memory or
cancelled while running). A timed-out run is billed until its deadline and a
cancelled run until you asked for the cancellation; a run Gregale loses is not
billed. Run usage counts toward your plan's included
GB-hours and is charged at the same $0.05/GB-hour overage as other workloads;
there is no separate price.

**CPU time and peak memory.** A run's `usage` also has `cpu_time_ms` and
`peak_memory_mb`, both rounded up. They cover your program and the subprocesses
it waited for: CPU time is their total, and peak memory is the largest single
process, including the language runtime. A small program can show the platform
launcher's own memory instead, if that is larger. Both are information only and
never change what a run costs. They are 0 for a run that timed out or was
cancelled, because it is stopped before it can report them.

**Output retention.** Source and input are erased as soon as a run finishes.
The result, stdout, stderr and inline artifacts are kept for your plan's log
window (the table above, the same window as job logs) and then cleared. After
that, `gregale sandbox get` still shows the run, its status, failure and usage,
but its output is empty and `output_expired_at` says when it was cleared. Copy anything you need to keep before the window
ends, for example with `--output-dir` or by storing artifacts.

**Your usage.** `GET /v1/usage/summary` (and its `compute` projection in
`GET /v1/account/usage`) includes an `executions` object for the requested UTC
calendar month. It reports terminal run count, summed wall/CPU time, maximum
peak memory, output bytes, and counts by terminal outcome. These values come
from an execution-ID-keyed ledger written in the same transaction as
terminalization, so retries cannot double-count and deleting the sealed
payload does not erase usage history.

## Pass artifacts between runs

An agent can use `artifact_inputs` when submitting an entrypoint bundle to
stage up to eight successful-run artifacts in the new guest's ephemeral
bundle. A Runs-only key can directly reference runs from its own key family;
each reference names the source execution and artifact, plus the destination
path:

```json
{
  "runtime": "python313",
  "entrypoint": "analyze.py",
  "files": [{"path": "analyze.py", "content": "...base64..."}],
  "artifact_inputs": [{
    "execution_id": "<successful-run-id>",
    "name": "clean.csv",
    "path": "input/clean.csv"
  }]
}
```

Admission verifies the source receipt, success status, artifact checksum, and
the new run's plan byte limit before sealing the copied bytes with its request.
Broad account principals can directly reference any account artifact. For
least-privilege sharing between separate agent keys, the producer can create a
short-lived, single-use grant for one named artifact:

```http
POST /v1/executions/<producer-run-id>/artifact-grants
Content-Type: application/json

{"artifact_name":"clean.csv","expires_in_seconds":300}
```

The response contains a bearer `token` once. Share it with the intended agent
over the orchestrator's secure channel. The receiver supplies only that token
and its destination path; it cannot read the source receipt, events, other
artifacts, or cancel the producer's run:

```json
{"artifact_inputs":[{"grant_token":"rag_<one-time-token>","path":"input/clean.csv"}]}
```

Grants expire after 30 seconds to one hour (five minutes by default), can be
revoked before redemption with `DELETE /v1/execution-artifact-grants/<grant-id>`,
and are consumed atomically with the receiving run's admission. Concurrent
replays cannot redeem the same grant twice. The database stores only a hash of
the token. Grant creation, redemption, and revocation are audited without the
token or artifact bytes. Once redeemed, the new run has its own encrypted
request and ephemeral guest copy; revocation cannot remove that admitted copy.
Artifact handoff requires a bundle request with an `entrypoint`; source-string
requests can use a one-file bundle when they also need staged artifacts.

## Export generated files

Declare the exact files to export with `output_files` (API/SDK) or repeat
`--output-file` on the CLI. Both runtimes expose `context.output_dir`: use
`context.output_dir` in Node and `context["output_dir"]` in Python. It points to
a fresh scratch directory for generated outputs, separate from staged inputs.

For example, `tool.py`:

```python
import os

def main(input, context):
    with open(os.path.join(context["output_dir"], "data.csv"), "w") as output:
        output.write("x,y\n1,2\n")
    with open(os.path.join(context["output_dir"], "patch.diff"), "w") as output:
        output.write("--- a/example\n+++ b/example\n")
    return {"rows": 1}
```

```sh
gregale run --runtime python313 --file tool.py \
  --output-file data.csv --output-file patch.diff --output-dir ./results
# --output-dir implies --wait; omit it to receive inline artifacts in JSON.
gregale sandbox artifacts <execution-id> --output-dir ./results-again
```

Up to eight unique normalized relative paths, each at most 256 UTF-8 bytes,
are allowed. No globs or automatic directory export occurs. Missing files,
symlinks (including parent directories), directories, and special files fail
the run with `artifact_invalid`; no partial artifact set is returned. Outputs
are collected only on success, before scratch removal and VM teardown.

The successful terminal receipt contains an optional `artifacts` array. Each
entry has `name`, `size_bytes` (raw file size), `sha256` (`sha256:` plus lowercase
hex), and `content` (base64). Result/stdout/stderr plus the compact JSON artifact
array must fit `limits.max_output_bytes`; encoded content and all artifact
metadata count toward the existing budget and usage output-byte total.
Artifacts use the same account-scoped receipt storage and lifecycle as other
terminal output. This feature retains neither a guest disk nor a guest session.

The CLI verifies integrity before saving and refuses to overwrite local files.
Node's `decodeExecutionArtifact(artifact)`, Python's
`decode_execution_artifact(artifact)`, and Go's `artifact.Bytes()` return verified
bytes without writing files. Use these helpers on artifacts from the final
receipt returned by the existing submit-and-watch SDK methods.
