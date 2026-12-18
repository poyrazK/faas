# Account release webhooks

Register one signed receiver for release events from every app owned by your
account, including apps you create later. This is useful for platforms that
need one deployment/rollout event stream for their own release dashboard,
approval workflow, or incident system. App-scoped webhooks remain available
when each app needs a separate target or signing key.

Account release receivers are available on the same plans as outbound app
webhooks. Each receiver consumes one slot from the existing **per-account
webhook quota**, which is shared with app-scoped subscriptions.

## Create a receiver

Choose a non-empty subset of `deployment.live`, `deployment.failed`,
`rollout.completed`, and `rollout.aborted`. Account receivers cannot subscribe
to all present and future events with an empty filter.

```sh
gregale webhooks account add \
  --target-url https://platform.example.com/gregale/releases \
  --event deployment.live --event deployment.failed \
  --event rollout.completed --event rollout.aborted \
  --delivery-format cloudevents
```

The CLI generates a signing secret if you omit `--secret` and displays it
**once**. Store it in your receiver's secret manager. For automation, pass an
existing secret via `--from-stdin` to keep it out of shell history. The API
equivalent is `POST /v1/account/release-webhooks` with `target_url`,
`webhook_secret`, `event_filter`, and optional `retry_policy`,
`delivery_format`, and `enabled` fields. The response contains only
`webhook_secret_sealed_masked: "***"`; the secret is sealed at rest and is
never readable through the API.

The default delivery format is Gregale JSON. `cloudevents` sends CloudEvents
1.0 structured mode (`application/cloudevents+json`), retaining the same
signed headers. Release deliveries record the source `app_id` even though the
subscription itself has no app ID. Account-only events such as Run completion
have no app ID. If both an app receiver and an account
receiver match an event, each gets an independent delivery ID and retry state.

## Verify each delivery

The Go, Node.js, and Python SDKs provide receiver-side signature verification
helpers and examples in [Verify outbound Gregale webhooks](webhook-receiver-verification.md).

Read the raw request body, `X-Faas-Webhook-Timestamp`, and
`X-Faas-Delivery-Id`. Compute HMAC-SHA256 with the stored secret over the
exact bytes `<unix_timestamp>.<delivery_id>.<raw_body>`, then compare its hex
digest in constant time with the hex part of
`X-Faas-Webhook-Signature: sha256=<hex>`. Reject timestamps outside your
replay window and deduplicate by delivery ID. Do not parse and re-serialize
the body before checking the signature.
The timestamp header is the time of this HTTP attempt; the event time in the
body can be older when Gregale retries a delivery.

## Operate and recover

```sh
gregale webhooks account list
gregale webhooks account info <webhook-id>
gregale webhooks account update --disable <webhook-id>
gregale webhooks account deliveries --page-size 50 <webhook-id>
gregale webhooks account retry <webhook-id> <dead-delivery-id>
gregale webhooks account rotate-secret --from-stdin <webhook-id>
gregale webhooks account rm <webhook-id>
```

The delivery list is cursor-paginated and spans all source apps; each row has
its `app_id`, event, attempt count, status, and last response/error details.
Only `dead` deliveries can be manually retried. The normal dispatcher uses
the same retry and dead-letter policy as app webhooks. Rotate the receiver's
secret in your receiver and Gregale together; the rotate response is masked.
Succeeded and dead deliveries, including attempt history, are retained for
90 days after their last update; pending and in-flight deliveries remain until
they finish. Replay a dead delivery before its retention window expires.
Deleting a receiver removes its delivery history, so export anything you need
for audit before deletion.

The same operations are available under
`/v1/account/release-webhooks[/{id}]`, with `/rotate-secret`, `/deliveries`,
and `/deliveries/{did}/retry` subroutes. These are active-account routes; IDs
from another account or app-scoped webhooks are not exposed through them.

## Run completion preview

When the Run API and V2 preview writers are enabled, an account administrator
can also select `execution.finished` on these same account receiver routes:

```sh
gregale webhooks account add \
  --target-url https://agents.example.com/gregale/completions \
  --event execution.finished --delivery-format cloudevents
```

Completion and delivery enqueueing commit atomically, including cancellation,
timeout, out-of-memory and recovery outcomes. The payload contains receipt
metadata and an API-relative `receipt_url`, without code, inputs, results or
artifact bytes. Verify the signature and timestamp, then deduplicate the payload's
stable `event_id` (the Run ID) before applying effects. Retries, scheduler restarts
and dead-letter redrive preserve this ID and never submit another Run.
Delivery remains at least once. Subscribe before the Run finishes; historical
receipts are not backfilled. Disabling new Run writers preserves pending delivery
obligations and receiver reads. Runs-only keys cannot administer account receivers.
See [Run callbacks](executions.md#durable-completion-callbacks) for the payload
contract and scoped receipt retrieval.

## Sandbox events

Account receivers can also follow your sandboxes
([ADR-20261210083328](adr/20261210083328-sandbox-events.md)). Pick any of:

| Event | Sent when | Payload |
|---|---|---|
| `sandbox.ready` | A session first becomes ready, a fork included | `sandbox_id`, `kind`, `preset`, `forked_from`, `labels` |
| `sandbox.paused` | A session finishes pausing | same as `sandbox.ready` |
| `sandbox.resumed` | A paused session is ready again | same as `sandbox.ready` |
| `sandbox.ended` | A session closes, expires or fails | `sandbox_id`, `state`, `outcome_code`, `labels` |
| `sandbox.job.finished` | A sandbox job succeeds, fails or is cancelled | `sandbox_id`, `job_id`, `state`, `exit_code`, `signal`, `failure_code`, `failure_phase`, `labels` |
| `sandbox.action.finished` | A session action (a browser step, `exec`, a file read or write) finishes | `sandbox_id`, `action_id`, `kind`, `exit_code`, `labels` |
| `sandbox.recording.finished` | A browser recording finishes | `sandbox_id`, `recording_id`, `labels` |
| `sandbox.pipeline.finished` | A sandbox workflow reaches a terminal state | Run summary, including status and usage |
| `sandbox.pipeline.superseded` | A newer branch run cancels the workflow | Run summary with `superseded_by` |
| `sandbox.pipeline.budget_exceeded` | The pipeline fails a budget check, including preflight | Run summary with `budget_exceeded` and `failed_stage` |
| `sandbox.stage.retry_scheduled` | A stage records an infrastructure retry | Pipeline identity, `stage`, `job_id`, `attempt`, `reason`, `retry_at` |

Pipeline events identify the application and execution with `app_id`,
`workflow_name`, `run_id` and `generation`. A manual resume increments the
generation. Subscribe to `sandbox.pipeline.finished` for one terminal event
per generation. Budget rejection and supersession also publish their own
event for receivers that only want those outcomes.

Run summaries include `status`, `finished_at`, `cancelled`, `budget_exceeded`,
`infrastructure_retries`, `compute_mb_ms`, `pending_attempts` and
`avoided_max_compute_mb_seconds`. Where available they include `failed_stage`,
`diagnostic_category` and `superseded_by`. Usage is cumulative through that
generation. If teardown is pending, fetch pipeline insights later for settled
usage. Avoided compute is a maximum based on stage RAM and timeout.

```sh
gregale webhooks account add \
  --target-url https://agents.example.com/gregale/sandboxes \
  --event sandbox.job.finished --event sandbox.ended
```

Every payload also has `event_id`, the same ID the event has on your event
bus. Fields without a value are left out, and so is `labels` when the session
has none. Payloads never carry failure or outcome messages, logs, commands, or an
action's input or output; read those from the API with the IDs. Labels are
sent as you set them, so keep secrets out of them. The idle freeze between
calls sends nothing. `sandbox.action.finished` fires once per action, so
subscribe to it only if you need every step. Pipeline payloads include their
`app_id` even though the receiver is account scoped. The same events reach your
[event bus](events.md#platform-events) as source `gregale.sandboxes`. A
webhook payload's `event_id` equals the bus event's `id`, so a receiver that
takes both deduplicates on it. `X-Faas-Delivery-Id` and the CloudEvents `id`
identify the delivery to one receiver, as for every account webhook. An action cancelled before it starts sends nothing; an
action cut off by its session ending has no `exit_code`.

A receiver's filter takes up to 24 events.
