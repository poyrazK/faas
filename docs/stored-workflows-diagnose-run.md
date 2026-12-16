# Diagnose a failed stored workflow run

Find the failed runs of a stored workflow, see why each one stopped or is
still waiting, and check whether it can be resumed. Diagnosis only reads: it
never retries, resumes or cancels a run.

## Inspect a run in the dashboard

Open a run from **Recent runs** on the stored workflow's page. The run page
shows why the run is queued or waiting, its next wake, an expired worker
lease, the deployment it is pinned to, and the kind of each step. Select a
step to see its attempts, their HTTP statuses and timing. Attempt errors are
not shown on this page. When diagnostics or history can't be read, the page
says they are unavailable instead of showing an empty or eligible result.

The **Recovery preview** lists the steps a resume would reopen, the steps it
would keep, and anything that currently blocks it. **Recovery history** lists
earlier continuations with their numbers, previous states, reopened steps and
times. To act on the preview, see
[Resume or cancel a failed stored workflow run](stored-workflows-resume-run.md).

## Find failed runs with the CLI

You don't need a run ID to start:

```sh
gregale workflow stored runs --app billing --name approval-flow --status failed
gregale workflow stored runs --app billing --name approval-flow --status awaiting_event \
  --created-after 2026-10-01T00:00:00Z --limit 25 --offset 0
```

`--name` is the exact stored workflow name. `--status` is one of `pending`,
`running`, `awaiting_event`, `succeeded`, `failed` or `dead`; leave it out to
list every status, cancelled runs included. Check `--status dead` as well as
`--status failed` when you look for terminal failures. `--created-after` and
`--created-before` take inclusive RFC3339 times. A page holds 1 to 100 runs
(default 50).

The output lists run IDs, statuses, pinned deployment IDs and creation times.
The `--json` report adds the total count and paging, and leaves out inputs,
outputs, tenant identifiers and raw error text.

`gregale workflow stored health` prints history commands for the window it
reports, with `--status failed` and `--status dead` variants when those
failures appear, and a diagnose command for the latest failure. Printing them
sends no extra requests, and running them only reads.

## Diagnose one run

```sh
gregale workflow stored diagnose --app billing --name approval-flow \
  --run 00000000-0000-4000-8000-000000000001
gregale workflow diagnose 00000000-0000-4000-8000-000000000001
```

The stored workflow form first checks that the run belongs to that app and
stored workflow, and rejects a run from anywhere else. Both commands print the
queue or wait reason, the lease state, each step's status and kind, whether
the run can be resumed, and what blocks it. Step kinds tell timer, event,
callback and condition waits apart. `ready` means dispatch is open for the
run; it doesn't promise a free worker or an immediate start.

When the run can be resumed and nothing blocks it, the output ends with a
command to copy:

```sh
gregale workflow resume RUN_ID --expected-resume-count N
```

Review the reopened steps before you run it. The resume request checks
everything again, so a run that looked resumable can change before you submit.

Both commands need read access to the app, the stored workflow and its run
history. A deleted stored workflow can't be diagnosed this way; its past runs
stay readable through the `workflow` commands.

## Read diagnostics from the API

`GET /v1/workflows/runs/{id}/diagnostics` returns the same snapshot. Its
`resume` object holds:

- `eligible`;
- `expected_resume_count`, the count a resume request must send;
- `reopened_steps` and `preserved_steps`, sorted by name. Preserved steps
  include successful actions and branches whose saved state stays as it is;
- `blockers`, each with a stable `code`, a fixed `message` and an optional
  `step_name`.

A run can be resumable in principle and still be blocked for now, for example
during maintenance or while the active-run quota is full. Its reopened steps
stay visible.

| Code | Meaning |
| --- | --- |
| `run_not_failed` | The run is still active or has succeeded |
| `handler_executed` | A failure/timeout handler or its continuation already executed |
| `unsafe_mutation` | An attempted external mutation lacks declared provider idempotency |
| `failed_control_step` | A failed wait or join cannot be reopened |
| `failure_before_dispatch` | No executor attempt exists for the failure |
| `active_step` / `active_attempt` | A call or wait is still active |
| `tenant_unavailable` | The tenant is inactive or its app link was removed |
| `pinned_deployment_unavailable` | The original handler code cannot be served |
| `integration_unavailable` | A current credential or permitted integration binding is unavailable |
| `active_run_quota` | Other active runs fill the app's admission quota (runs waiting on an event count only beyond the plan's parked allowance) |
| `runtime_disabled` | Execution is disabled on the responding API server |

The response lists the first blocker found in the run itself plus any
separate admission blockers. It leaves out inputs, outputs, error text,
credentials and tenant identity; read the run's steps and attempts for
payloads and errors. Reading diagnostics runs nothing and reserves no
capacity, and responses are sent with `Cache-Control: no-store`.

A read-only API key can read diagnostics; resuming needs write access.
Tenant-bound read tokens use
`GET /v1/platform-tenant-self/workflows/runs/{id}/diagnostics`, limited to
their own runs and current app links. The SDKs expose the account route as Go
`GetWorkflowRunDiagnostics`, Node `WorkflowsService.getWorkflowRunDiagnostics`
and Python `workflows.get_workflow_run_diagnostics`, with matching tenant-self
methods.

## Why a ready run can still wait

Each scheduler has up to 32 dispatch slots and opens more as load grows. Apps,
and tenants within an app, take turns, and the oldest due work goes first
within each. At most two runs of one app, and one per tenant within that app,
hold a running claim at a time, so an app's runs can queue while slots sit
idle: the caps keep room for other apps.

Timers, callbacks, condition waits and pending retries don't hold a slot while
parked. The caps are separate from the plan's active-run quota,
`max_concurrent_runs`, handler invocation limits and for-each parallelism. A
running handler keeps its slot until it finishes or times out; dispatch never
preempts it.

## Related

- [Resume or cancel a failed stored workflow run](stored-workflows-resume-run.md)
- [Recover many failed stored workflow runs after an outage](stored-workflows-outage-recovery.md)
- [Run and monitor stored workflows](stored-workflow-operations.md)
- [Recover stored workflow runs](stored-workflow-recovery.md)
