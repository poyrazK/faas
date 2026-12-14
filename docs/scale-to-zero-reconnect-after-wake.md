# Reconnect after a wake

A woken instance starts from a snapshot of memory, so it also starts with the
database connections, sockets and cached values it held when the snapshot was
taken. The database closed those connections long ago. Gregale resets the
app's outbound connections before a snapshot and again on restore, so the old
sockets fail at once instead of hanging, but your connection pool still has to
drop them and open fresh ones. An `after_restore` hook does that before the
instance serves its first request.

## Use the SDK helper

The Go, Node and Python SDKs serve the hook for you and include a helper that
closes a pool's idle connections. Closing them is local and fast; the pool
opens new ones on demand.

```go
hooks := faas.NewLifecycleHooks()
hooks.RecycleIdleConnections(db, 10) // *sql.DB and its usual idle size
http.ListenAndServe(":"+os.Getenv("PORT"), hooks.Middleware(mux))
```

```js
import {LifecycleHooks} from '@gregale/sdk-node/lifecycle/runtime';
const hooks = new LifecycleHooks();
hooks.onAfterRestore(() => cache.clear());
app.use(hooks.middleware()); // or: hooks.handle(req, res) in a plain http server
```

```python
from gregale.lifecycle_runtime import LifecycleHooks
hooks = LifecycleHooks()
hooks.recycle_sqlalchemy(engine)  # or hooks.expire_asyncpg(pool)
app = hooks.asgi(app)             # hooks.wsgi(app) for Flask or Django
```

Then declare the hook in `gregale.yaml` and redeploy:

```yaml
lifecycle:
  after_restore:
    path: /internal/after-restore
    timeout_ms: 500
```

The helpers answer `/internal/after-restore` and run your callbacks within
1.5 seconds. Pass another path if your `gregale.yaml` names one. A Node or
Python function can declare the hooks as methods in its handler file instead
([snapshot hooks](functions.md#snapshot-hooks)).

## Write your own handler

Without an SDK, serve the path yourself. Gregale sends one `POST` to it on the
instance's loopback listener after repairing the guest clock and entropy, with
the header `X-Faas-After-Restore: 1`.

- Accept the call only from a loopback address with that header. Gregale
  strips inbound `x-faas-*` headers at the public proxy, so a public caller
  cannot forge it.
- Return any 2xx status to let the instance serve. Any other status, or no
  answer within `timeout_ms` (default 500 ms, at most 2 seconds), discards the
  instance, and the request falls back to a fresh cold boot.
- Keep it short and idempotent. Its time adds to the wake. A full reconnect can
  take longer than the limit; closing idle connections is enough.

The hook runs on every restore and when a frozen instance resumes, not on a
cold boot. It applies to request and service apps.

## Refresh values that must be unique

Anything created at startup is copied into every instance restored from the
same snapshot: cached credentials, instance IDs, random seeds kept by your
code. Gregale re-seeds the kernel's entropy and steps the clock, but it cannot
refresh values your app holds. Regenerate them in `after_restore`.

## Node.js: `fetch` fails with an empty AggregateError after a wake

Node 20 and later give each address of a host 250 ms to connect. The first
outbound connection from a woken instance can take longer, so `fetch` or
`https.request` fails in about 300 ms with an `AggregateError` of
`ETIMEDOUT` errors and an empty message. Instances connect out over IPv4, so
give the connection more time, or skip the IPv6 attempts, once at startup:

```js
import net from "node:net";
net.setDefaultAutoSelectFamilyAttemptTimeout(2000); // or:
net.setDefaultAutoSelectFamily(false);
```

`NODE_OPTIONS=--network-family-autoselection-attempt-timeout=2000` does the
same without a code change.

## Related

- [Run code before a snapshot](scale-to-zero-before-snapshot.md)
- [Make the first request after a wake faster](scale-to-zero-faster-wakes.md)
- [How scaling to zero works](cold-wake.md#refresh-application-state-after-restore)
