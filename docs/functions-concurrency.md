# Let one function worker serve several requests at once

A Node or Python function runs your handler in up to four worker processes
per instance, each serving one request at a time. A handler that mostly waits
on a database or another service can serve many requests from one worker
instead.

## Turn it on

```bash
gregale app shop-users --function-concurrency 16
gregale deploy            # the setting applies from the next deploy
```

Or set `concurrency: 16` in the function's entry in a [functions
project](functions-per-function-settings.md). Each worker then takes up to 16
requests at once, and a second worker starts only when the first is full.

The most a worker takes is 4 on Free, 5 on Hobby, 25 on Pro and 80 on Scale.

## Write a handler that shares a worker

- Requests on one worker share its module state. Keep per-request data in
  local variables, not globals.
- Node runs any handler this way. A CPU-heavy handler blocks the event loop
  for every request on the worker, so leave it at 1.
- Python runs an `async def handler` as one asyncio task per request, and a
  plain `def handler` on one thread per request. Threads share Python's global
  interpreter lock, so this helps handlers that wait, not ones that compute.
- Go SDK functions keep one request per process. A `binary` function's
  handler can serve several by advertising them in its ready line (see the
  [`binary` runtime](runtimes/binary.md)).

## Handle cancelled requests

A request whose client goes away or that runs out of time is cancelled
cooperatively:

- Node aborts `ctx.signal` and a Fetch handler's `request.signal`. Pass the
  signal to downstream I/O.
- Python cancels an async handler's task. A sync handler may poll
  `ctx.cancelled.is_set()`; its thread cannot be forcibly interrupted.

Cancelled output is suppressed. The request's slot stays taken through
handler and stream cleanup, including async `finally` blocks. A handler that
cannot finish cancelling within five seconds makes its worker restart, which
fails the worker's other in-flight requests too.

## Share one database pool

Keep one database adapter at module scope and pass each request's own signal.
`gregale init --template rest-api-postgres` provides `database.js` and its
vendored `runtime/`:

```js
import pg from 'pg';
import {createDatabase, poolConfig} from './database.js';

const db = createDatabase(
  config => new pg.Pool({...poolConfig(config.connectionString), max: 4}),
  {maxInFlight: 4, readinessQuery: 'SELECT 1'},
);
const started = db.start();

export async function handler(event, ctx) {
  await started;
  const result = await db.query('SELECT id FROM notes LIMIT 20', [], {signal: ctx.signal});
  return {body: result.rows};
}
```

The SQL connection limit and `maxInFlight` apply per worker process, so budget
for up to four workers per VM across all live instances. `database_busy`
means the adapter's local limit was reached.

Cancelling a request closes its checked-out connection, but PostgreSQL may
keep running the statement until it notices the disconnect or hits the
statement deadline. An uncommitted single-query transaction rolls back; a
write that already committed stays. The adapter never replays SQL, so use
application idempotency when retrying an uncertain `COMMIT`.

## Related

- [Handle several requests in one function call](functions-batching.md)
- [Concurrent requests per worker](functions.md#concurrent-requests-per-worker)
- [Database requests and cancellation](functions.md#database-requests-and-cancellation)
- [Handler API](handler-api.md)
