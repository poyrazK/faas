# Run a request in the background (async invocations)

An async invocation hands a request to Gregale and returns at once with an
invocation id. Gregale wakes the app if it is parked, sends the request to the
route you name, retries it if it fails, and keeps the result so you can read
it later. Use it for work the caller should not wait on, such as resizing an
image, sending an email or calling a slow API.

Async invocations are in beta on Hobby, Pro and Scale. On Free the request is
refused with `plan_feature_gated`.

## Start one

```sh
gregale invocation run --async --path /work --method POST \
  --payload '{"id": 42, "job": "resize"}' my-api
```

The command prints the invocation id. Add `--wait` to keep watching until the
invocation finishes (`--timeout` and `--interval` tune the wait). `--payload`
also takes `@file.json` or `-` for standard input. Without `--async`, the
same command makes a synchronous call and prints the app's answer.

Over the API:

```http
POST /v1/apps/my-api/invoke/async
Content-Type: application/json
Idempotency-Key: resize-42

{"path": "/work", "method": "POST", "payload": {"id": 42, "job": "resize"}}
```

The answer is `202 Accepted` with the id and where to read it:

```json
{"id": "0123456789abcdef0123456789abcdef", "status_url": "/v1/invocations/0123456789abcdef0123456789abcdef"}
```

`method` defaults to `POST` and `path` to `/`. `payload` is a JSON object and
`headers` an object of string values passed to the app. An API key needs the
`apps:invoke` scope to start an invocation and `apps:read` to read it.

The payload is capped per plan: 64 KiB on Hobby, 256 KiB on Pro and 1 MiB on
Scale.

## Avoid duplicates

Send an `Idempotency-Key` header (`--idempotency-key` in the CLI) when the
caller might retry. For 24 hours, a second request with the same key returns
the original answer and the header `Idempotent-Replayed: true` instead of
starting another invocation.

## What your app receives

The app gets an ordinary HTTP request on the path and method you chose, with
the payload as a JSON body. These headers tell the handler it is async work:

| Header | Value |
|---|---|
| `X-Faas-Invocation-Id` | The invocation id. Store it before you apply side effects, so a retry can tell the work was already done. |
| `X-Faas-Invocation-Attempt` | `1` on the first try, then `2`, `3` and so on. |
| `X-Faas-Invocation-Source` | `async_invoke`. |
| `X-Faas-Deadline-Ms` | How many milliseconds this attempt has left. |

Delivery is at least once: a retry after a timeout can reach the app while the
first attempt is still running, so make the handler safe to run twice.

## Time limits per plan

Each attempt may run for the app's request timeout (`request_timeout_s`),
clamped to the plan's ceiling and never less than 30 seconds. An app without
its own timeout gets 30 seconds. Work that needs more time than one attempt
allows belongs in a [job](jobs.md).

| | Hobby | Pro | Scale |
|---|---|---|---|
| Time per attempt, at most | 1 min | 5 min | 15 min |
| Attempts, including the first | 3 | 10 | 25 |
| Time from start to give-up | 1 h | 6 h | 24 h |
| Invocations running at once, per account | 1,000 | 10,000 | 100,000 |
| Waiting invocations per app | 10,000 | 100,000 | 1,000,000 |

A request beyond the waiting-invocations limit is refused with `429` and
`plan_async_backlog`.

## How many times Gregale retries

Gregale retries an async invocation until it succeeds or its attempts run
out: up to 3 times in all on Hobby, 10 on Pro and 25 on Scale. An attempt is
retried when the app answers with a 5xx, `408` or `429`, when the handler
throws, when it runs out of time, or when Gregale cannot reach it. Any other
4xx ends the invocation at once: sending the same bad input again would fail
the same way. Retries wait a few seconds at first and longer each time. After
a timeout the wait starts at 30 seconds and doubles up to 15 minutes, because
the first attempt may still be running.

Set your own curve with `retry_policy` in the request body:

```json
{
  "path": "/work",
  "payload": {"id": 42},
  "retry_policy": {"max_attempts": 5, "base_seconds": 2, "max_seconds": 60, "jitter_seconds": 0.2},
  "deadline_at": "2026-12-17T12:00:00Z"
}
```

`max_attempts` counts the first attempt and is capped by the plan; `0` uses
the plan's number. `jitter_seconds` is a fraction, so `0.2` spreads each wait
by ±20%. `deadline_at` stops the invocation at that time, and it must fall
within the plan's give-up window.

## Read the result

```sh
gregale invocation get 0123456789abcdef0123456789abcdef
gregale invocation wait 0123456789abcdef0123456789abcdef
gregale invocation list
```

`invocation list` covers every invocation in the account and names each
row's app. Over the API, read `GET /v1/invocations/{id}`.

| State | Meaning |
|---|---|
| `pending` | Waiting to run, or waiting for its next retry. |
| `dispatching` | An attempt is running. |
| `completed` | The app answered with success. `result` holds its answer. |
| `failed` | It ended without success. `last_error` says why. |
| `cancelled` | It was cancelled before it finished. |
| `dead_letter` | Its attempts ran out or its deadline passed. |

`attempts` counts the tries so far. A result larger than 1 MiB minus 4 KiB is
stored as `{"result_truncated": true, "result_bytes": N, "limit_bytes": L}`.

## Get a webhook when it ends

Name an existing [outbound webhook](webhooks.md) of the same app to hear the
outcome instead of polling:

```sh
gregale invocation run --async --path /work --payload @job.json \
  --on-success-webhook WEBHOOK_ID --on-failure-webhook WEBHOOK_ID my-api
```

In the API body this is `"destinations": {"on_success": "...", "on_failure":
"..."}`. The webhook receives a `job.finished` event when the invocation
completes, or when it fails for good. The webhook has its own retries, so a
slow receiver does not change the invocation's result.

## How long results are kept

A finished invocation is kept for the plan's result retention, counted from
when it finished: 7 days on Hobby, 30 days on Pro and 90 days on Scale.
Failed and dead-lettered invocations are kept at least 30 days. Ask for a
shorter window with `retention_seconds` in the request body. See
[invocation history retention](event-driven.md#invocation-history-retention).

## Related

- [Run a request later (delayed tasks)](delayed-tasks.md)
- [Send app events to your own URL (outbound webhooks)](webhooks.md)
- [Event-driven workloads](event-driven.md)
- [Crons](crons.md)
