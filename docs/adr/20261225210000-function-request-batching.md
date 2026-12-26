# Group single function requests into one handler call

Date: 2026-12-25
Status: Accepted for build (owner 2026-12-25, item 4 of the Modal comparison)
Builds on: ADR-1342 (concurrent requests per function worker)

## Context

Modal's `@modal.batched(max_batch_size, wait_ms)` collects single calls and
hands them to a function as lists. It fits model inference and bulk writes. On
Gregale a queue consumer or a trigger can receive batches, but HTTP requests,
function calls and async invocations always arrive one at a time.

ADR-1342 already lets one worker process take several requests at once, and
fills one worker before it starts the next. Requests that could be grouped are
therefore already in one process.

## Decision

- Batching is a wrapper in the SDKs, `batched`, in Node
  (`@gregale/sdk-node/functions/runtime`) and Python (`gregale`). It turns a
  handler of many events into a normal function handler. A batch starts when it
  is full or `waitMs` after its first request.
- It is opt-in per function, in code. The platform, the adapters and the wire
  protocol do not change, so it works on every deployed release and with every
  caller.
- The batch size is capped at the worker's `FAAS_FUNCTION_CONCURRENCY`. A
  worker of one request never waits. The wrapper logs one line when the
  function's concurrency is below the asked size, because the batch would then
  silently stay small.
- One result per event, in order. An error value fails its own request; a throw
  or a wrong length fails the batch.
- A cancelled request leaves a waiting batch. A running batch is stopped when
  its last request is cancelled, and that request keeps its slot until the
  handler has stopped, as the adapters' cancellation rule requires.
- A batch runs in the context of its live request with the latest deadline, not
  its first request's: that one may have been cancelled or be nearly out of
  time. A release or customer the requests do not share is left out, because
  work for several customers must not be counted as one customer's. The async
  hop is the highest, so the loop limit still holds.
- Every request stays open until its batch answers. No work outlives its
  requests, so freezing, parking and billing are unchanged.

## Rejected

- **Batching in the gateway.** It could group across workers, but needs a
  multi-request envelope through the gateway, runner and adapters, splits
  traces, body limits and deadlines between requests, and makes every request
  wait at the edge. The gain over grouping in the worker is small, since a
  worker is filled before the next one starts.
- **Setting `concurrency` from the batch size.** Deploy reads config without
  running the code, and the plan caps concurrency. A log line is clearer than a
  hidden change to how a worker is shared.

## Consequences

- Batches form per worker. With traffic spread over many instances, groups are
  smaller.
- Go SDK functions cannot use it until their process takes several requests.
- Log lines and spans made inside a batch belong to one of its
  requests.
