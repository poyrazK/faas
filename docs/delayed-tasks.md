# Run a request later (delayed tasks)

A delayed task asks Gregale to send one request to your app at a future time:
in 30 minutes, or at 09:00 UTC on the first of next month. Gregale stores the
task, wakes the app when it is due, retries it if it fails and keeps the
result. You do not need Redis, a job queue or a cron entry to send a reminder,
expire a trial or close a billing period.

Delayed tasks are in beta on Hobby, Pro and Scale. On Free the request is
refused with `plan_feature_gated`.

## Schedule a request

Give a relative delay, such as 30 minutes, or an exact time:

```sh
gregale delayed-task add --app billing --delay 30m \
  --path /internal/send-reminder --payload '{"invoice_id":"inv_123"}' \
  --idempotency-key reminder-inv-123

gregale delayed-task add --app billing \
  --scheduled-at 2026-10-01T09:00:00Z --method POST --path /month-close
```

The time must be in the future and at most 365 days away. The command prints
the task id. `--payload` also takes `@file.json` or `-` for standard input,
and `--header 'Name:value'` adds a request header (repeat it for more).

Over the API, send exactly one of `delay_seconds` or `scheduled_at`:

```http
POST /v1/apps/billing/delayed-tasks
Content-Type: application/json
Idempotency-Key: reminder-inv-123

{"delay_seconds": 1800, "path": "/internal/send-reminder", "payload": {"invoice_id": "inv_123"}}
```

The answer is `201 Created` with the task. The body takes the same fields as
an [async invocation](async-invocations.md): `method` (default `POST`),
`path` (default `/`), `headers`, `payload`, `retry_policy`,
`retention_seconds` and success or failure webhook destinations.

## Avoid duplicates

When the caller might send the same request twice, for example after a
timeout, pass a stable `Idempotency-Key` header (`--idempotency-key` in the
CLI). For 24 hours, a repeat with the same key returns the original task
instead of scheduling a second one.

## What your app receives

When the task is due, the app gets an ordinary HTTP request on the path and
method you chose, with the payload as a JSON body. The `X-Faas-Invocation-Id`
header carries the task id and `X-Faas-Invocation-Source` is `delayed_task`.

A parked app is woken first, so the request can arrive after the scheduled
time by however long the app takes to wake.

Delivery is at least once: a retry after a network or worker failure can
reach the app more than once. Store the task id before applying side effects
so the handler can skip work it already did.

## Retries

A failed attempt is retried the same way as an async invocation: a 5xx,
`408`, `429`, a thrown handler, a timeout or an unreachable app retries, and
any other 4xx ends the task. Attempts default to the plan's number (Hobby 3,
Pro 10, Scale 25). Set your own with the CLI:

```sh
gregale delayed-task add --app billing --delay 1h --path /sync \
  --max-attempts 4 --retry-base-seconds 1 --retry-max-seconds 30 \
  --retry-jitter-seconds 0.2
```

`--max-attempts` counts the first attempt and cannot exceed the plan's
number. Each attempt may run for the app's request timeout, clamped to the
plan's ceiling (Hobby 1 min, Pro 5 min, Scale 15 min).

## Hear when it ends

Name an [outbound webhook](webhooks.md) of the same app with
`--on-success-webhook WEBHOOK_ID` or `--on-failure-webhook WEBHOOK_ID`. The
webhook receives a `job.finished` event when the task completes or fails for
good.

## List, read and cancel

```sh
gregale delayed-task list --app billing
gregale delayed-task get TASK_ID
gregale delayed-task cancel TASK_ID
```

Over the API these are `GET /v1/apps/{slug}/delayed-tasks`,
`GET /v1/delayed-tasks/{id}` and `DELETE /v1/delayed-tasks/{id}`. The list is
newest first, 20 per page by default and at most 200.

| State | Meaning |
|---|---|
| `pending` | Waiting for its time, or for its next retry. |
| `dispatching` | An attempt is running. |
| `completed` | The app answered with success. `result` holds its answer. |
| `failed` | It ended without success. `last_error` says why. |
| `cancelled` | You cancelled it before it ran. |
| `dead_letter` | Its attempts ran out. |

Cancel stops a task only while it is `pending`. A task that is already
`dispatching` may still complete.

## Limits

| | Hobby | Pro | Scale |
|---|---|---|---|
| Pending tasks per app | 100 | 1,000 | 1,000,000 |
| Payload size | 64 KiB | 256 KiB | 1 MiB |
| Result kept after it ends | 7 days | 30 days | 90 days |

A task beyond the pending limit is refused with `plan_delayed_tasks_cap`.
Tasks already accepted stay scheduled if you later move to a smaller plan.
Failed and dead-lettered tasks are kept at least 30 days. Ask for a shorter
result window with `--retention`, such as `--retention 24h`.

An API key with `delayed_tasks:write` can create and cancel tasks, and one
with `delayed_tasks:read` can list and read them. Keys with `deploy:write` or
`apps:read` keep working for the same calls.

## Related

- [Run a request in the background (async invocations)](async-invocations.md)
- [Crons](crons.md), for work that repeats on a schedule
- [Send app events to your own URL (outbound webhooks)](webhooks.md)
- [Event-driven workloads](event-driven.md)
