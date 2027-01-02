# Account webhook preview events

These events use the same account receivers as
[account release webhooks](account-release-webhooks.md): create, verify,
operate and recover them the same way. They belong to preview capabilities
and are published with them.

## Run completion preview

When the Run API and V2 preview writers are enabled, an account administrator
can also select `execution.finished` on these same account receiver routes:

```sh
gregale webhook account add \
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
See [Run callbacks](run-extensions.md#durable-completion-callbacks) for the payload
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
| `sandbox.expiring` | An ephemeral session ends within a minute, by its lifetime or its idle timeout. Raise `lifetime_s` or make a call to keep it | `sandbox_id`, `name`, `kind`, `reason` (`lifetime` or `idle`), `expires_at`, `labels` |
| `sandbox.upload_limit_reached` | A session sent as much to the internet as its limit allows, and its internet was cut. Raise `upload_limit_mb` to open it again | `sandbox_id`, `sent_bytes`, `upload_limit_mb`, `labels` |
| `sandbox.connections_refused` | A session was refused connections it may not make, as often as the account set; at most once an hour | `sandbox_id`, `refusals`, `window_s`, `hosts`, `labels` |
| `sandbox.job.finished` | A sandbox job succeeds, fails or is cancelled | `sandbox_id`, `job_id`, `state`, `exit_code`, `signal`, `failure_code`, `failure_phase`, `labels` |
| `sandbox.action.finished` | A session action (a browser step, `exec`, a file read or write) finishes | `sandbox_id`, `action_id`, `kind`, `exit_code`, `labels` |
| `sandbox.recording.finished` | A browser recording finishes | `sandbox_id`, `recording_id`, `labels` |
| `sandbox.run.finished` | A hosted browser or desktop run succeeds, fails or is cancelled | `sandbox_id`, `run_id`, `state`, `error_code`, `goal_reached` (absent when the model did not say), `steps`, `result_url`, `labels` |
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
gregale webhook account add \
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
