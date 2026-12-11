# Operations reference

Fields, states, routes and commands for [Operations](operations.md). The guide
explains how they fit together.

## Declaration fields

Each entry under `operations:` in `gregale.yaml`:

| Field | Required | Meaning |
|---|---|---|
| `name` | yes | Name of the Operation, unique in the app. |
| `method`, `path` | yes | `POST` and the app route that runs an HTTP Operation. Workflow and Job Operations name a route too. |
| `owner` | yes | `platform_tenant`: each Operation belongs to one of your customers. |
| `input_schema`, `output_schema` | yes | JSON Schema files in the source, at most 64 KiB each. Local references only. |
| `progress_stages` | yes | Ordered stage names. A workflow lists its step names in order. |
| `recovery` | yes | `reconcile_on_unknown` (you decide uncertain attempts) or `safe_retry` (repeating is harmless). |
| `workflow` | no | Workflow in the same file to run instead of one HTTP route. |
| `job` | no | Active batch Job of your account to run instead. Needs `reconcile_on_unknown`. |
| `completion_webhook_id` | no | App webhook that receives `operation.finished`. |
| `subject` | no | `{type, id_from}`: the business entity, from a JSON Pointer into the input. |
| `approvals` | no | `[{step, approver}]` for workflow callback steps; `approver` is `account` or `customer`. |
| `limits` | no | `deadline_seconds`, `max_attempts`, `max_execution_seconds`. Not for Job Operations. |
| `milestones` | no | Map of milestone name to schema file. |
| `http_transaction_version` | no | `1` to commit results with your PostgreSQL writes. |

A workflow used by an Operation is one linear chain of HTTP steps, timers
(`wait_for_duration`), approvals (`wait_for_callback`) and event waits
(`wait_for_event`, with a `timeout`). It ends with an HTTP step, and its steps
don't retry automatically.

## States

| State | Terminal | Next |
|---|---|---|
| `accepted` | no | `running`, `cancelled`, `failed` |
| `running` | no | `succeeded`, `failed`, `waiting`, `requires_reconciliation`, `cancelled` |
| `waiting` | no | `running`, `failed`, `cancelled` |
| `requires_reconciliation` | no | the resolution you record |
| `succeeded`, `failed`, `cancelled` | yes | none |

`generation` counts executions: a `safe_to_retry` recovery starts the next
one. Cancel, approve and recover requests name the generation they observed;
a stale one is refused.

## Failure codes

| `failure_code` | Cause |
|---|---|
| `deadline_exceeded` | `deadline_seconds` passed. |
| `budget_exhausted` | `max_execution_seconds` was spent. |
| `event_timeout` | An event wait timed out. |
| `approval_rejected` | The approver rejected. |
| `approval_expired` | The approval timed out. |
| `execution_outcome_unknown` | An attempt stopped without a known outcome (with `requires_reconciliation`). |

## Waiting

`waiting` carries `kind` (`timer`, `approval` or `event`), `step`, `since`,
`until` and, for approvals, `approver`.

## Completion delivery

`completion_delivery.state`: `not_requested`, `awaiting_outcome`, `pending`,
`succeeded`, `failed`, `dead`, `configuration_failed` or `delivery_expired`.
Delivery never changes the business outcome.

## Customer routes

A platform tenant token reaches only its own Operations. Read routes need
`platform_tenant:operations:read`; writes need
`platform_tenant:operations:manage`.

| Route | Purpose |
|---|---|
| `POST /v1/platform-tenant-self/customer-operations` | Submit; needs `Idempotency-Key`. |
| `GET /v1/platform-tenant-self/customer-operations` | List, with `app_id` and `scope`; optional `name`, `state`, `subject_type`+`subject_id`. |
| `GET /v1/platform-tenant-self/customer-operations/{id}` | Status, progress, result, delivery. |
| `GET /v1/platform-tenant-self/customer-operations/{id}/events` | History; SSE with `Accept: text/event-stream`. |
| `GET /v1/platform-tenant-self/customer-operations/{id}/artifacts/{artifact}` | Download a result file. |
| `GET /v1/platform-tenant-self/customer-operations/{id}/milestones` | Milestones. |
| `POST /v1/platform-tenant-self/customer-operations/{id}/cancel` | Cancel at `expected_generation`. |
| `POST /v1/platform-tenant-self/customer-operations/{id}/signals` | Signal: `signal_id`, `event`, `payload`. |
| `POST /v1/platform-tenant-self/customer-operation-signals` | Signal by `definition_id` and `subject`. |
| `POST /v1/platform-tenant-self/customer-operations/{id}/approvals/{step}` | Customer approval decision. |
| `POST /v1/platform-tenant-self/customer-operations/submissions/lookup` | Find the Operation a lost submission created. |

## Account routes

Under `/v1/apps/{slug}/operations`, with your account key:

| Route | Purpose |
|---|---|
| `GET /` and `GET /{id}` | List and read any customer's Operations. |
| `GET /{id}/events`, `/executions`, `/timeline` | History, generations, and one ordered timeline. |
| `GET /{id}/artifacts/{artifact}`, `/milestones` | Files and milestones. |
| `POST /{id}/cancel` | Cancel. |
| `POST /{id}/signals` | Signal one Operation. |
| `POST /{id}/approvals/{step}` | Account approval decision. |
| `GET /{id}/recovery-inspection` | What ran, what's uncertain, which files exist. |
| `POST /{id}/recovery-preview` | What a resolution would do, without doing it. |
| `POST /{id}/recover` | Record a resolution with evidence. |
| `GET /{id}/delivery`, `/delivery-attempts` | Completion delivery. |
| `POST /{id}/retry-delivery` | Retry a dead completion delivery. |

`POST /v1/apps/{slug}/operation-signals` signals by subject. Inbound webhook
bindings live at `PUT /v1/apps/{slug}/inbound-webhooks/{id}/operation-binding`.

## Commands

| Command | Purpose |
|---|---|
| `gregale operation validate` | Check declarations and schemas offline. |
| `gregale operation types` | Generate TypeScript types; `--check` in CI. |
| `gregale operation definitions` | List or get deployed definitions. |
| `gregale operation doctor` | Explain what would refuse a submission. |
| `gregale operation start --self` | Submit as a tenant, with a private receipt. |
| `gregale operation list`, `get`, `watch` | Find and follow work. |
| `gregale operation events`, `executions`, `timeline` | History. |
| `gregale operation download` | Save a verified result file. |
| `gregale operation cancel` | Cancel at an observed generation. |
| `gregale operation signal` | Deliver an event to a waiting Operation. |
| `gregale operation approve` | Decide an approval. |
| `gregale operation inspect` | Read the recovery view. |
| `gregale operation recover` | Preview or record a resolution. |
| `gregale operation delivery get`, `delivery retry` | Inspect and retry completion delivery. |
| `gregale operation milestones` | Read milestones. |

Add `--self` to act as the customer with a tenant token, and `--json` for
machine-readable output.

## Errors

| Code | Status | Meaning |
|---|---|---|
| `operation_input_conflict` | 409 | The idempotency key was used with a different input. |
| `operation_state_conflict` | 409 | The generation or state changed; read again. |
| `operation_signal_conflict` | 409 | The `signal_id` was used with another event or payload. |
| `operation_signal_unexpected` | 422 | No wait in the workflow names this event. |
| `operation_not_active` | 409 | The Operation already settled. |
| `operation_limit_exceeded` | 409 | `safe_to_retry` after the deadline or budget. |

Quota errors include the numeric `limit` and `observed` values.
