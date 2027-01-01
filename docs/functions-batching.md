# Handle several requests in one function call

Some work is cheaper in groups: one model run over 16 texts, one SQL insert
of 50 rows, one call to an API that takes lists. `batched` from the SDK
collects requests that arrive at about the same time and passes them to your
handler together. Callers do not change: each sends one request and gets its
own answer.

## Wrap the handler

```js
// functions/embed/handler.js
import { batched } from '@gregale/sdk-node/functions/runtime';

export const config = { concurrency: 16 };

export const handler = batched(async (events) => {
  const vectors = await model.embed(events.map((event) => event.body.text));
  return vectors.map((vector) => ({ body: { vector } }));
}, { maxSize: 16, waitMs: 20 });
```

```python
# functions/embed/handler.py
from gregale import batched, function

@function(concurrency=16)
@batched(max_size=16, wait_ms=20)
async def handler(events, contexts):
    vectors = await model.embed([event["body"]["text"] for event in events])
    return [{"body": {"vector": vector}} for vector in vectors]
```

The handler gets a list of [events](handler-api.md) and returns a list of the
same length and order. Each entry is what a normal handler returns for that
event.

`gregale deploy` reads `concurrency` from the code of a function in
`functions/<name>/` or listed in [`gregale.yaml`](functions-config-in-code.md).
For a function deployed on its own with `--function`, set it with
`gregale app NAME --function-concurrency 16` and deploy again.

## Set both numbers

- **`concurrency`** is how many requests one worker takes at once. Without it
  a worker takes one, and nothing can be grouped. Set it to at least the batch
  size; if it is lower, batches stop at `concurrency` and the function logs a
  line that says so. The most is 4 on Free, 5 on Hobby, 25 on Pro and 80 on
  Scale.
- **`maxSize`** (`max_size`) is the most requests in one call.
- **`waitMs`** (`wait_ms`, 10 by default) is how long a batch waits for more
  after its first request. A full batch starts at once. A request that arrives
  alone is this much slower, so keep it small next to the time the work takes.

Requests are grouped within one worker, not across instances. A new instance
starts for more traffic as it does for any function.

## Failures

- Return an error in a request's place to fail only that request:
  `new Error('too long')` in Node, `ValueError("too long")` in Python. It
  answers 500, and an async invocation or a queue message is retried as usual.
- If the handler throws, or returns a list of another length, every request in
  the batch fails.
- A request that is cancelled while it waits leaves the batch. Once the batch
  runs, it is stopped only when all of its requests were cancelled: `signal` in
  the second argument aborts in Node, and an `async` handler's task is
  cancelled in Python. A plain `def` handler in Python cannot be interrupted:
  its batch still contains a cancelled request and always runs to the end.

In Node the second argument also has `contexts`, each request's own `ctx`.
Python passes them as the second list.

## What it works with

Batching works for every way a function is called: HTTP, [calls from another
function](functions-call-another.md), async invocations and queue messages.

- Node: event handlers (`handler(event, ctx)`), not a Fetch handler.
- Python: `async def` and plain `def` handlers.
- Go: not available, because a Go SDK function's process takes one request.
- Log lines and trace spans made inside a batch belong to one of its requests,
  not to all.
- A batch runs with the deadline of its request that has the most time left. A
  request with less time can end before its answer is ready; the others still
  get theirs.
- `currentGregaleCustomer()` (`current_gregale_customer()`) names a customer
  only when every request in the batch is from that customer. AI gateway calls
  for a mixed batch are not counted for any one customer. Each request's own
  customer is in its event's `X-Faas-Platform-Tenant-Id` header.
- Each request is billed and counted as before. A batch does not reduce the
  number of requests, only the work.

Read [Let one function worker serve several requests at
once](functions-concurrency.md) for what sharing a worker means for your code.
