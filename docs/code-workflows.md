# Code-first workflows

Write a durable workflow with retries as an ordinary async function. Each `step` runs at
least once, retries on failure (3 attempts with exponential back-off unless
you set a policy) and has its result recorded; `sleep` and `waitForEvent` park the run
for seconds or months without keeping a VM alive. When the run resumes, your
function is replayed: recorded steps return their stored result instantly and
execution continues where it stopped.

Code-first workflows use the same engine, plans and quotas as
[declarative workflows](event-driven.md#durable-workflow-waits): runs, steps
and attempts appear in `gregale workflow list`, `steps` and `attempts`, and
triggers (manual, schedule, event) work unchanged. Workflow execution remains a
preview feature on Hobby and higher plans.

The Node, Python and Go SDKs below are installed from the Gregale repository;
see [Install the SDKs](sdks.md).

## Declare the entry handler

```yaml
workflows:
  - name: order_followup
    trigger:
      type: manual
    code:
      run: order_followup        # Gregale calls POST /order_followup
      timeout: 60s               # optional, per call of the entry handler
      retry:                     # optional default for steps
        max_attempts: 3
        backoff: exponential
```

Use `path: /workflows/order` instead of `run` to choose the exact path. A code
workflow has no `steps` list. `timeout` is bounded by the plan's step timeout;
the default is 30 s.

## Node

```js
import http from 'node:http';
import { defineWorkflow, serveWorkflows, toNodeListener } from '@gregale/sdk-node/workflows';

const orderFollowup = defineWorkflow('order_followup', async (order, wf) => {
  const charge = await wf.step('charge', ({ idempotencyKey }) =>
    payments.charge(order.id, { idempotencyKey }));
  await wf.sleep('delivery_delay', '3d');
  const delivery = await wf.step('check_delivery', () => shipping.status(order.id));
  if (delivery.state !== 'delivered') {
    const approval = await wf.waitForEvent('refund_approval', { event: 'approved', timeout: '7d' });
    if (!approval) return { outcome: 'expired' };
    await wf.step('refund', () => payments.refund(charge.id));
    return { outcome: 'refunded' };
  }
  return { outcome: 'delivered' };
});

const workflows = serveWorkflows([orderFollowup]);
http.createServer((req, res) => {
  if (req.url === '/order_followup') return toNodeListener(workflows)(req, res);
  // ... the rest of your API
}).listen(Number(process.env.PORT ?? 8080));
```

`serveWorkflows` returns a Fetch handler (`Request → Response`), so it mounts
directly in Hono, Next.js route handlers or Bun. One handler can serve several
workflows; it dispatches on the workflow name in the request.

## Python

```python
from fastapi import FastAPI
from gregale.workflows import serve_workflows, workflow

@workflow("order_followup")
async def order_followup(order, wf):
    charge = await wf.step("charge", lambda ctx: payments.charge(order["id"], ctx.idempotency_key))
    await wf.sleep("delivery_delay", "3d")
    approval = await wf.wait_for_event("refund_approval", event="approved", timeout="7d")
    return {"charge": charge["id"], "approved": approval is not None}

app = FastAPI()
app.mount("/order_followup", serve_workflows([order_followup]))
```

`serve_workflows` returns an ASGI app; `run_workflow_invocation(definitions,
body)` is the same logic for any other framework. Step functions may be sync or
async. Python durations are seconds, `timedelta` or strings such as `"3d"`.

## Go

```go
import faas "github.com/gregale-dev/gregale-go"

var orderFollowup = faas.DefineWorkflow("order_followup", func(ctx context.Context, wf *faas.Workflow, input json.RawMessage) (any, error) {
	order, err := faas.WorkflowDecode[Order](input)
	if err != nil {
		return nil, err
	}
	charge, err := faas.WorkflowStep(wf, "charge", func(ctx context.Context, sc faas.WorkflowStepContext) (Charge, error) {
		return payments.Charge(ctx, order.ID, sc.IdempotencyKey)
	}, faas.WithStepRetry(3, "exponential"))
	if err != nil {
		return nil, err
	}
	wf.Sleep("delivery_delay", 72*time.Hour)
	approval, ok, err := faas.WorkflowWaitForEvent[Approval](wf, "refund_approval", faas.WorkflowWaitOptions{Event: "approved", Timeout: 7 * 24 * time.Hour})
	if err != nil || !ok {
		return map[string]string{"outcome": "expired"}, err
	}
	return map[string]any{"charge": charge.ID, "approved": approval.OK}, nil
})

func main() {
	http.Handle("/order_followup", faas.ServeWorkflows(orderFollowup))
	log.Fatal(http.ListenAndServe(":"+os.Getenv("PORT"), nil))
}
```

Go has no suspendable functions, so the SDK unwinds the workflow function at
its first new operation (deferred calls run) and calls it again on the next
boundary. Call `wf` only from the goroutine the workflow runs on, and use
`faas.WorkflowParallel` to run several steps concurrently; decode their results
with `faas.WorkflowDecode`. Return `faas.NonRetryable(err)` to fail a step at
once. `faas.RunWorkflowLocally` is the local test runner.

## Operations

| Call | Behavior |
|---|---|
| `step(name, fn, { retry })` | Runs `fn` and records its JSON result. A thrown error is retried under the step's policy (`retry` option, else `code.retry`, else 3 attempts with exponential back-off). After the last attempt the next call throws `WorkflowStepError` into your function, where you may catch it. Throw `NonRetryableError` to fail at once. |
| `sleep(name, duration)` | Parks the run for 1 s up to the plan's maximum wait (30 days on Hobby, 90 on Pro, 365 on Scale). |
| `waitForEvent(name, { event, timeout })` | Waits for an event named `event` (default: `name`) sent with `gregale workflow events RUN_ID approved --payload '{...}'` or `POST /v1/workflows/runs/{id}/events`. Resolves with the payload, or `null` after `timeout` (default: the plan's maximum wait). |
| `call(function, input, { name })` | Calls a function the workflow's app may call (a sibling in its functions project, or an app under its `calls:`) and resolves with its output. The run parks while the function runs, with no VM held; the call is an async invocation with the callee's own retries, and waits up to the plan's maximum wait. A failed call throws `WorkflowCallError` (code `function_call_failed`). Python: `await wf.call(function, input, name=...)`; Go: `faas.WorkflowCall[T](wf, function, input)`. |

The exact event or callback payload `{"timeout":true}` is reserved for internal
timeouts. If customer data needs that shape, wrap it, for example as
`{"data":{"timeout":true}}`.

- **Parallel steps.** `Promise.all([wf.step(...), wf.step(...)])` (or
  `asyncio.gather`) runs the steps concurrently in one call.
- **Loops.** Repeating a name records `poll`, `poll#2`, `poll#3`, …, so a step
  or wait can sit in a loop. Each wait for an event name consumes one event of
  that name, in arrival order, and an event sent before its wait starts is kept
  for it. A wait that times out consumes nothing, so the next wait for that
  name receives the next event.
- **Idempotency.** Steps receive `idempotencyKey` (`idempotency_key` in Python),
  `workflow/<run-id>/<step-name>`, unchanged across attempts. Delivery is at
  least once, as for declarative steps; pass the key to external APIs.

## Run an AI agent

`runAgent` (Node) and `run_agent` (Python) run an AI agent inside a workflow.
Each model call and each tool call is a step, so the agent survives crashes,
deploys and scale-to-zero. A tool can wait for a person to approve it.

```ts
import { anthropic, defineAgent, defineTool, defineWorkflow, runAgent } from '@gregale/sdk-node/workflows';

const lookupOrder = defineTool({
  name: 'lookup_order',
  description: 'Looks up an order by ID.',
  inputSchema: { type: 'object', properties: { id: { type: 'string' } }, required: ['id'] },
  run: async ({ id }) => orders.get(id),
});

const refundOrder = defineTool({
  name: 'refund_order',
  description: 'Refunds an order.',
  inputSchema: { type: 'object', properties: { id: { type: 'string' } }, required: ['id'] },
  requiresApproval: true,
  run: async ({ id }, { idempotencyKey }) => payments.refund(id, { idempotencyKey }),
});

const support = defineAgent({
  name: 'support',
  model: anthropic({ model: 'claude-sonnet-5-5', maxTokens: 2048 }),
  system: 'You answer questions about orders. Refund only when asked.',
  tools: [lookupOrder, refundOrder],
  approval: { timeout: '4h', notify: async (request) => slack.post(`Approve ${request.tool}? ${request.event}`) },
});

export const supportFlow = defineWorkflow('support', async (input: { question: string }, wf) => {
  const result = await runAgent(wf, support, input.question);
  return { answer: result.text, stop: result.stopReason };
});
```

```python
from gregale.workflows import Agent, ApprovalPolicy, Tool, anthropic, run_agent, workflow

support = Agent(
    name="support",
    model=anthropic("claude-sonnet-5-5", max_tokens=2048),
    system="You answer questions about orders. Refund only when asked.",
    tools=[
        Tool("lookup_order", "Looks up an order by ID.", ORDER_ID_SCHEMA, lookup_order),
        Tool("refund_order", "Refunds an order.", ORDER_ID_SCHEMA, refund_order, requires_approval=True),
    ],
    approval=ApprovalPolicy(timeout="4h"),
)

@workflow("support")
async def support_flow(input, wf):
    result = await run_agent(wf, support, input["question"])
    return {"answer": result.text, "stop": result.stop_reason}
```

- **Models.** `anthropic(...)` and `openai(...)` read `ANTHROPIC_BASE_URL`/
  `ANTHROPIC_API_KEY` and `OPENAI_BASE_URL`/`OPENAI_API_KEY`. Run
  `gregale add ai --app my-app --provider anthropic` once and the app calls the
  model through the [AI gateway](ai-gateway.md) with no key of its own. For any
  other provider, pass `customModel(fn)` (`custom_model` in Python). A model
  call is a step and must end inside one call of the entry handler
  (`code.timeout`, 30 s by default), so the adapters give up after 25 s
  (`timeoutMs`, `timeout=` in Python); raise both together for long answers.
- **Tools** of one turn run at the same time, each as its own step, and retry
  under the tool's `retry` policy (default 3 attempts). Pass the step's
  `idempotencyKey` to APIs with side effects. A tool that still fails, an
  unknown tool or invalid arguments reach the model as an error result, and
  the run goes on.
- **Approvals.** A tool with `requiresApproval` runs only after a person sends
  `{"approved": true}` as the event the run waits for:

  ```sh
  gregale workflow events RUN_ID agent.support.approval.1.0 --payload '{"approved":true}'
  ```

  The event is `agent.<agent>.approval.<turn>.<call>`; `notify` gets it, so it
  can link to it. A denial (`{"approved": false, "reason": "..."}`), a
  timeout (default 1 day) or a `notify` that still fails after its retries
  gives the model a "not approved" result instead. A workflow that runs the
  same agent twice must pass a distinct `name` to each run, so an approval
  for one run cannot approve a call of the other; without one the second
  run fails.
- **Limits.** A run records at most 1.5 MiB and 1,000 operations (see
  [Limits](#limits)). Tool results are cut to `maxResultBytes` (default 16 KiB)
  before they are recorded, an agent stops after `maxTurns` (default 20)
  turns, and it stops with `stopReason: "journal_limit"` before it would pass
  the run's limits. A turn runs only as many of the model's tool calls as fit
  what is left; the others get a "not run" result and the agent stops. Keep large data in your database or a bucket and give the
  model an ID.
- **Desktop.** `desktopTool({ sandboxId, integrationId, model })`
  (`desktop_tool(sandbox_id, integration_id=..., model=...)` in Python) gives
  the agent a `use_desktop` tool: the model hands it a goal, the tool starts a
  hosted computer-use run (`POST /v1/sandboxes/{id}/runs`) on that desktop session
  and returns the run's answer as text (JSON text with `schema`). It needs an
  API key with `sandboxes:write` in `GREGALE_API_KEY`. A run can take
  minutes, or up to 30 more when it asks a person for help. Each attempt of
  the tool's step takes at most `attemptSeconds` (default 20, requests
  included; keep it a few seconds under `code.timeout`), then the next
  attempt waits on the same run. The default `retry` of 25 attempts with
  exponential back-off spreads them over about 75 minutes; the last attempt
  cancels a run that is still going. A call that finds another run on the
  desktop (two `use_desktop` calls in one turn, or another workflow) waits
  for it the same way.
- **Result.** `{ text, stopReason, turns, usage, messages }`. `stopReason` is
  the model's own reason, `max_turns` or `journal_limit`.
- **Testing.** `runWorkflowLocally` runs an agent with a scripted
  `customModel` and the approval events you pass in.

## Following runs from the CLI

Use `gregale workflow run NAME --app APP --wait` to start once and follow the
accepted run. `workflow resume RUN_ID --expected-resume-count N --wait` and
`workflow retry RUN_ID STEP --wait` follow their accepted changes in the same
way. To continue reading after timeout or Ctrl-C, use `workflow wait RUN_ID`
with the original timeout and polling interval rather than repeating a change.
JSON errors provide exact-run inspection and wait commands in `recovery` and
retain an available run snapshot on stdout. See
[Workflow wait recovery](cli-config.md#workflow-wait-recovery).

## Rules for workflow code

Your function is replayed from the start on every resume, so code **outside**
steps must be deterministic:

- Read the clock, random numbers, environment and network only inside steps.
- Do not `await` anything other than `step`, `sleep` and `waitForEvent` (and
  combinations of them) outside a step. The SDK suspends the function as soon
  as nothing else can make progress.
- Do not rename, reorder or remove operations while runs are in flight. Runs
  stay pinned to the deployment that started them; if code at a recorded
  position asks for a different operation, the run stops as `dead` with a
  `nondeterministic workflow` error instead of replaying wrong results.

## Limits

| Limit | Value |
|---|---|
| Operations per run | 1,000 |
| Recorded results, payloads and errors per run | 1.5 MiB |
| Results reported by one call (parallel steps share it) | 960 KiB of JSON |
| Workflow output | 960 KiB of JSON |
| Operation base name | 1–128 of `A-Z a-z 0-9 _ . : / -`, starting with a letter or digit; SDK-generated repeat suffixes are additional, and `#` is reserved for them |

A step whose result would push one call's answer past 960 KiB fails without
retry. Large data belongs in [object storage](object-storage.md); return its
key from the step.

## Failures

- An uncaught error in your function fails the run (`failed`) with its message.
- The entry handler itself is retried when it times out, crashes, answers
  non-2xx or returns a malformed body: 5 s back-off doubling to 5 minutes, at
  least 5 consecutive attempts (or `code.retry.max_attempts` when larger),
  then the run is `dead`. Each call is recorded as the `$driver` step:
  `gregale workflow attempts RUN_ID '$driver'`.
- A run that exceeds a limit, or replays non-deterministically, is `dead`.
- Code-first runs cannot be resumed with `gregale workflow resume`, linked to
  Operations or simulated by the stored workflow simulator; start a new run instead.

## Test locally

```js
import { runWorkflowLocally } from '@gregale/sdk-node/workflows';

const result = await runWorkflowLocally(orderFollowup, { id: '42' }, { events: { approved: [{ ok: true }] } });
assert.equal(result.status, 'succeeded');
```

`runWorkflowLocally` (`run_workflow_locally` in Python) drives the same
protocol in-process: sleeps finish at once, waits take the given events in
order or time out, and failed steps retry under their policy. The entry
handler refuses calls without Gregale's internal workflow headers; pass
`allowUnverifiedCallers: true` (`allow_unverified_callers=True`) only to call
it from a local test client.

## Example repository

[gregale-dev/workflow-onboarding-node](https://github.com/gregale-dev/workflow-onboarding-node)
is an onboarding workflow in Node: it runs a welcome step, waits days for
an `activated` event, nudges users who haven't activated, and sleeps until
the trial ends. Clone it, or create your own repository from it as a GitHub
template.
