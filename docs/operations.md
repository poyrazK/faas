# Operations

Operations lets your app accept long-running work from your own customers,
such as an export, a refund or an order fulfilment, and run it on Gregale. You
declare the work's contract in `gregale.yaml`; Gregale admits each request
once, runs it, reports progress, keeps the typed result and any files, and
notifies you when it finishes. Your customer can follow and cancel their work
with their own credentials.

Operations is available on Hobby, Pro and Scale. Free accounts can't declare
Operations. The [reference](operations-reference.md) lists every field, state,
route and command.

An Operation runs as one of three kinds:

| Kind | Runs as | Use it for |
|---|---|---|
| HTTP | one request to a route of your app | work that fits one handler call |
| Workflow | an ordered chain of steps in your app, with waits | multi-step work, approvals, waiting for a payment |
| Job | one task of a batch Job, from your own image | heavy or long work outside the app |

## How an Operation moves

Every Operation has one business `state`:

| State | Meaning |
|---|---|
| `accepted` | Admitted and queued. |
| `running` | An attempt is executing. |
| `waiting` | A workflow is parked on a timer, an approval or an event. No instance is held. |
| `succeeded` | Finished with a typed result. |
| `failed` | Finished without a result; `failure_code` says why. |
| `cancelled` | Stopped before it took effect. |
| `requires_reconciliation` | An attempt may have taken effect and Gregale can't tell. You decide what happened. |

The business outcome and the completion notification are separate. A
successful export stays successful while its completion webhook retries.

## Start from a starter

Each kind has a complete starter: schemas, a handler, a browser page for your
customers, and tests.

```sh
gregale init --template customer-operation-export --path exports            # HTTP
gregale init --template customer-operation-workflow-export --path exports   # workflow
gregale init --template customer-operation-job-export --path exports        # Job
```

The starters use the Node SDK, `@gregale/sdk-node`. A new starter's
`package.json` points at a local `packages/gregale-sdk.tgz`; point it at the
published package before the first deploy, or the build can't install it:

```sh
cd exports
npm pkg set 'dependencies.@gregale/sdk-node=^0.1.0'
npm install
```

The Job starter's `Dockerfile.job` copies that tarball too: drop the `COPY
packages/gregale-sdk.tgz` line when you build its image. Then deploy with
platform tenants required, and read the immutable definition your deployment
registered:

```sh
gregale deploy --name exports --create-only --no-require-authn
gregale env set --app exports GREGALE_API_URL=https://api.gregale.dev GREGALE_EXPORT_SCOPE=production HOST=0.0.0.0
gregale deploy --name exports --platform-tenant-required
gregale operation definitions get customer-export --app exports --release DEPLOYMENT_ID
gregale operation doctor --app exports --release DEPLOYMENT_ID
```

`doctor` lists anything that would refuse a submission, such as a missing
definition or a plan limit, and warns about the completion webhook.

## Declare an Operation

Declarations live in `gregale.yaml` beside your app's other settings:

```yaml
operations:
  - name: customer-export
    method: POST
    path: /exports
    owner: platform_tenant
    input_schema: schemas/export-input.json
    output_schema: schemas/export-output.json
    progress_stages: [generating]
    recovery: reconcile_on_unknown
    completion_webhook_id: WEBHOOK_ID
```

- `path` is the route of your app that runs an HTTP Operation.
- `workflow: NAME` runs a workflow from the same file instead; `job: NAME` runs
  an existing batch Job of your account.
- `owner: platform_tenant` means each Operation belongs to one of your
  customers, who reads it with their own credentials.
- The schemas are JSON Schema files in your source. Gregale validates every
  input and result against them.
- `recovery: reconcile_on_unknown` asks you to decide when an attempt may have
  taken effect. `safe_retry` declares that repeating your handler is harmless.

Each deployment registers an immutable definition. Accepted work keeps the
definition, deployment and input it started with, even after you redeploy.

Validate locally, without credentials, and generate TypeScript types for your
browser code:

```sh
gregale operation validate --dir . --app exports --plan pro
gregale operation types --dir . --app exports --plan pro
gregale operation types --dir . --app exports --plan pro --check   # in CI
```

## Write the handler

An HTTP handler wraps its work in `runCancellableRequest`, which tells it when
the customer cancels or the deadline passes:

```js
import {GregaleOperations} from '@gregale/sdk-node/preview/operations/runtime';

const operations = new GregaleOperations({apiURL: process.env.GREGALE_API_URL});

export function exportHandler(headers, input) {
  return operations.runCancellableRequest(headers, async scope => {
    await operations.progress({report_id: 'generating', stage: 'generating', completed: 0, total: input.count});
    const csv = await buildCSV(input, scope.signal);
    scope.throwIfStopped();
    const file = await operations.uploadArtifact({report_id: 'export-file', name: 'export.csv', data: csv, maxBytes: 32768});
    return {artifact_id: file.id, rows: input.count};
  });
}
```

- Pass `scope.signal` to I/O and call `await scope.checkpoint()` between units
  of work.
- `uploadArtifact` stores a private file for the result. Your customer can
  download it only after the Operation succeeds. A stable `report_id` makes
  retries of the same upload safe.
- Send the HTTP response only after the wrapper resolves.

A workflow step uses the same wrapper through `GregaleWorkflowOperations`; the
final step's output is the result. A Job's command calls `runJobOperation`:

```js
import {runJobOperation} from '@gregale/sdk-node/preview/job-operations-runtime';

await runJobOperation({apiURL: process.env.GREGALE_API_URL}, async (input, scope) => {
  await scope.progress({report_id: 'generating', stage: 'generating', completed: 0, total: input.count});
  const file = await scope.uploadArtifact({report_id: 'export-csv', name: 'export.csv', data: await buildCSV(input, scope.signal), maxBytes: 32768});
  return {rows: input.count, artifact_id: file.id};
});
```

A Job Operation succeeds only when its task exits successfully with a typed
result.

## Submit work as your customer

Your customer submits with a platform tenant token carrying
`platform_tenant:operations:manage` (and `platform_tenant:operations:read` to
follow it). Create one for a tenant:

```sh
curl -X POST "$GREGALE_API_URL/v1/account/platform-tenants/$TENANT/access-tokens" \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"name":"exports","scopes":["platform_tenant:operations:read","platform_tenant:operations:manage"]}'
```

Every submission needs a stable `Idempotency-Key`. Repeating it returns the
same Operation instead of starting new work:

```sh
curl -X POST "$GREGALE_API_URL/v1/platform-tenant-self/customer-operations" \
  -H "Authorization: Bearer $TENANT_TOKEN" -H 'Idempotency-Key: export-2026-12-11' \
  -H 'Content-Type: application/json' \
  -d '{"definition_id":"DEFINITION_ID","input":{"count":500}}'
```

The answer is `202` with the Operation's `id`. From the CLI, `gregale operation
start --self` saves a private receipt first, so a lost response can be resumed
from the same file.

In the browser, `CustomerOperationFeature` from `@gregale/sdk-node` handles
sign-in, history, submission receipts across reloads and tabs, progress
subscriptions and downloads. Every starter's browser page uses it.

## Follow progress and read results

| Action | Customer route (tenant token) | CLI (account) |
|---|---|---|
| Read status, progress and result | `GET /v1/platform-tenant-self/customer-operations/{id}` | `gregale operation get ID --app exports` |
| List work | `GET /v1/platform-tenant-self/customer-operations?app_id=…&scope=…` | `gregale operation list --app exports --env production` |
| Stream history | `GET …/{id}/events` with `Accept: text/event-stream` | `gregale operation watch ID --app exports` |
| Download a result file | `GET …/{id}/artifacts/{artifact}` | `gregale operation download ID --app exports --output export.csv` |

The event stream resumes from `Last-Event-ID` after a reconnect. A download
carries the file's SHA-256 in `X-Gregale-Artifact-SHA256`. Results and files
are kept for the plan's result retention; see [Limits](#limits).

`gregale operation timeline ID --app exports` shows one Operation's events,
attempts and deliveries in time order.

## Completion webhooks

Name one of the app's webhooks in `completion_webhook_id`. It must accept the
`operation.finished` event:

```sh
gregale webhook create --app exports --target-url https://exports.example.com/hooks/operations --event operation.finished
```

Gregale sends one `operation.finished` notification per settled Operation
and retries failed deliveries. The Operation's `completion_delivery.state`
shows `awaiting_outcome`, `pending`, `succeeded`, `failed` or `dead`, and
`not_requested` when the definition names no webhook. Inspect it, and retry a
dead delivery, without running your business work again:

```sh
gregale operation delivery get ID --app exports
gregale operation delivery retry ID --app exports --receipt-file retry.json \
  --delivery DELIVERY_ID --expected-replay-generation N --retry-id export-42-notify
```

## Waits, approvals and signals

A workflow Operation can pause without holding an instance:

```yaml
workflows:
  - name: refund-chain
    steps:
      - {name: validate, path: /refunds/validate}
      - {name: manager-approval, wait_for_callback: true, timeout: 72h, depends_on: [validate]}
      - {name: payment, wait_for_event: payment.succeeded, timeout: 24h, depends_on: [manager-approval]}
      - {name: refund, path: /refunds/execute, depends_on: [payment]}
operations:
  - name: refund
    workflow: refund-chain
    progress_stages: [validate, manager-approval, payment, refund]
    approvals:
      - {step: manager-approval, approver: account}
```

An Operation's workflow is one linear chain: each step depends on the one
before it, and the last step is an HTTP step that produces the result. Each
step reads only its direct dependency's output; a step without `input`
receives the Operation's input.

While parked, the Operation is `waiting` with `waiting: {kind, step, since,
until}`. Waits never need reconciliation, and cancelling a waiting Operation
settles it `cancelled`.

**Approvals.** The declared approver decides with `gregale operation approve
ID --app refunds --expected-generation N --step manager-approval --decision
approved`, or a customer approver with `--self`. Rejection settles `failed`
with `approval_rejected`; a passed timeout settles `approval_expired`.

**Event waits.** A step with `wait_for_event` waits for a signal, such as a
payment provider confirming a charge. The signal's payload becomes the step's
output:

```sh
gregale operation signal ID --app shop --event payment.succeeded --signal-id evt_3Nx --payload '{"charge":"ch_1"}'
gregale operation signal ID --self --event payment.succeeded --signal-id evt_3Nx   # as the customer
```

- `signal_id` makes delivery idempotent. Reusing it with another event or
  payload is `409 operation_signal_conflict`.
- A signal sent before its wait starts is held until the wait begins.
- A wait that times out settles `failed` with `event_timeout`.
- To reach work by a [business reference](#business-references-and-milestones)
  instead of an ID, pass `--subject order:ord_42` with `--operation` (or
  `--definition` with `--self`).

A provider webhook can deliver the signal for you; see the next section.

## Start or resume Operations from a provider webhook

Bind an [inbound webhook](inbound-webhooks.md) endpoint to an Operation and the
customer that owns the resulting work. Each verified provider event then starts
one Operation, with the event as its input:

```sh
curl -X PUT "$GREGALE_API_URL/v1/apps/billing/inbound-webhooks/$ENDPOINT/operation-binding" \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"expected_version":0,"operation":"invoice-paid","platform_tenant_id":"'$TENANT'","event_types":["invoice.paid"],"take_over_delivery":true}'
```

The input is `{"webhook": {"endpoint", "provider", "event_id", "event_type"},
"payload": PROVIDER_BODY}`, so write the input schema for that envelope. A
provider retry returns the original Operation with `duplicate: true`.

With `"mode":"signal"`, the binding starts nothing. It maps provider events to
the events your waits name, and finds the waiting Operations by business
reference:

```json
{"expected_version": 0, "operation": "fulfil", "platform_tenant_id": "TENANT_ID",
 "take_over_delivery": true, "mode": "signal",
 "subject": {"type": "order", "id_from": "/data/object/metadata/order_id"},
 "signals": [{"provider_event": "payment_intent.succeeded", "event": "payment.succeeded"}]}
```

## Cancel an Operation

```sh
curl -X POST "$GREGALE_API_URL/v1/platform-tenant-self/customer-operations/$ID/cancel" \
  -H "Authorization: Bearer $TENANT_TOKEN" -H 'Content-Type: application/json' \
  -d '{"expected_generation":1}'
gregale operation cancel ID --app exports --expected-generation 1
```

Queued and waiting work settles `cancelled` at once. A running attempt gets
the stop through `scope.signal`; your handler stops at its next checkpoint.
Cancellation can't undo an effect that already happened, so a stopped attempt
that may have written something settles `requires_reconciliation`.

## Deadlines and budgets

Bound each accepted Operation in its declaration:

```yaml
    limits:
      deadline_seconds: 3600       # wall clock from acceptance, waits included
      max_attempts: 5              # automatic attempts of one HTTP execution
      max_execution_seconds: 300   # attempt runtime summed across attempts
```

- When the deadline passes, the Operation settles `failed` with
  `deadline_exceeded`. An attempt still running is cut and, unless the
  definition declares `safe_retry`, needs reconciliation.
- When the summed runtime reaches `max_execution_seconds`, the attempt is cut;
  a retry with no budget left settles `failed` with `budget_exhausted`.
- Workflow Operations accept `deadline_seconds` and `max_execution_seconds`.
  Job Operations take no limits: the Job's own task timeout bounds each run.

Limits are fixed at acceptance. The plan's maximums are under [Limits](#limits).

## Recover uncertain work

An Operation in `requires_reconciliation` waits for your decision. Look first,
then record what happened:

```sh
gregale operation inspect ID --app exports
gregale operation recover ID --app exports --preview --expected-generation 1 --resolution safe_to_retry
gregale operation recover ID --app exports --expected-generation 1 \
  --recovery-id refund-42-retry --resolution safe_to_retry --evidence-file evidence.txt
```

| Resolution | Effect |
|---|---|
| `safe_to_retry` | Runs the work again as a new generation, with the original input. Workflows keep their successful steps. |
| `succeeded` | Records success with the result you supply in `--result-file`. |
| `failed` | Records failure. |
| `cancelled` | Records cancellation. |

The evidence file says how you checked, for example what your provider
reports. A stable `--recovery-id` makes the decision safe to repeat after a
lost response. `safe_to_retry` is refused once the deadline has passed or the
budget is spent; recording an outcome is still allowed.

## Business references and milestones

Declare the entity an Operation is about, and Gregale captures it from the
validated input:

```yaml
    subject:
      type: order
      id_from: /order_id
```

Customers and the CLI filter history by it (`--subject-type order --subject-id
ord-123`), and signals can reach work by it. It's public correlation data:
your handler still authorizes the order.

Milestones record public facts about committed work, such as
`order-fulfilled`, each with its own schema. Record them inside your
PostgreSQL transaction with the SDK's transaction helper, and read them with
`gregale operation milestones ID --app orders`. See [PostgreSQL handler
transactions](operation-transactions.md) and [managed operation
effects](managed-operation-effects.md) for effects that must happen once.

## Limits

| Bound | Hobby | Pro | Scale |
| --- | ---: | ---: | ---: |
| Definitions per app | 10 | 50 | 200 |
| Pending operations per account | 1,000 | 10,000 | 100,000 |
| Reports per operation | 1,024 | 4,096 | 16,384 |
| Recoveries per operation | 32 | 128 | 256 |
| Progress stages | 16 | 32 | 64 |
| Result retention | 7 days | 30 days | 90 days |
| Event retention | 1 day | 7 days | 30 days |
| Idempotency retention | 30 days | 90 days | 180 days |
| Artifacts per operation | 8 | 16 | 32 |
| Bytes per artifact | 8 MiB | 32 MiB | 64 MiB |
| Total artifact bytes per operation | 32 MiB | 128 MiB | 256 MiB |
| Maximum `deadline_seconds` | 1 day | 7 days | 30 days |
| Maximum `max_attempts` | 3 | 10 | 25 |
| Maximum `max_execution_seconds` | 1 hour | 1 day | 7 days |

Schemas are capped at 64 KiB, submission JSON at 1 MiB, Job input at 32 KiB
and idempotency keys at 128 bytes. A limit error names the `limit` and the
`observed` value.

## Preview features

These parts of Operations are still in preview and need access for your
account:

- **Approval forms**: typed input collected with an approval decision.
- **Schedules**: Operations started on a recurring schedule.
- **Child Operations**: a workflow step that starts and gathers other
  Operations.
- **Concurrency groups**: queueing a customer's Operations behind each other.

Ask support to join a preview. Everything else on this page is generally
usable on Hobby, Pro and Scale.

## Troubleshoot

| Symptom | Check |
|---|---|
| Submission returns `503` | `gregale operation doctor --app APP --release DEPLOYMENT_ID --tenant TENANT_ID` names the blocker. |
| Submission returns `409 operation_input_conflict` | The `Idempotency-Key` was used with a different input. |
| Stuck in `requires_reconciliation` | It waits for you: [recover uncertain work](#recover-uncertain-work). |
| Result succeeded, no webhook | `gregale operation delivery get ID --app APP`; delivery is separate from the result. |
| Customer gets `403` | The tenant is suspended, or its token lacks the read scope. |
