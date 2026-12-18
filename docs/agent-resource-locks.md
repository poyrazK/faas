# Share a resource between hosted agents

Use a resource lock when two agents need exclusive turns with the same
staging environment, test fixture or deployment slot. The lock is a lease
with a deadline. Only its owning thread can extend or release it. A waiting
thread can park until Gregale sends an event to its inbox.

**Locks are cooperative.** Every writer must use the same resource name
and honor its lease. A lock grants no access, approves no action and does
not prevent another client from writing to a resource outside this protocol.

## Try two threads

Run the `agent-infinity-rust` starter with Gregale's hosted tools enabled.
Use two different thread IDs in the same account and organization.

1. On thread A, send `acquire-lock staging 15m`. Expect `held`. Keep the
   `lock_id` and check the returned `expires_at` before starting work.
2. On thread B, send `acquire-lock staging 5m 30m`. Expect `waiting` and
   a different `lock_id`. The thread can sleep for up to 30 minutes.
3. On A, send `renew-lock ID 5m` if needed, then `release-lock ID` when done.
   Replace `ID` with A's UUID.
4. B receives a `held` event on the original call. Its five minutes start
   when Gregale grants the lease. Check the deadline, do the work and
   release it with B's UUID.

Use `lock-holder staging` for the current holder or `lock-status ID` for
your own request. Send `release-lock ID` while queued to withdraw. Use
`acquire-lock staging 5m 0s` for an immediate `busy` response if occupied.
If a holder crashes, expiry lets the next waiter proceed.

## Use the tools

Discover the tools at `GET /v1/agent-tools/.well-known/rap-toolset`.
Invoke them through `POST /v1/agent-tools/invoke` with the thread's
callback URL and the owning app's `gregale:agents` workload token or
authorized app credential. Only enabled production inboxes qualify.
The account needs the agents capability.

| Tool | Example arguments | Behavior |
| --- | --- | --- |
| `gregale_acquire_lock` | `{"resource":"staging","ttl":"15m","wait_for":"30m"}` | Returns `held`, `waiting` or `busy` |
| `gregale_get_lock` | `{"resource":"staging"}` or `{"lock_id":"UUID"}` | Inspect the resource or your own request |
| `gregale_renew_lock` | `{"lock_id":"UUID","ttl":"5m"}` | Adds five minutes to the existing expiry |
| `gregale_release_lock` | `{"lock_id":"UUID"}` | Releases a holder or cancels a waiter |

Use exactly one argument for `gregale_get_lock`. A free resource returns
`free`. A holder is identified by `owner_app` and `expires_at`. Another
thread cannot see its lock ID or fencing number. Knowing an ID alone
does not let another thread read, renew or release a request.

### Wait and resume

An accepted acquire is a RAP subscription. Its first result contains
`lock_id`, `resource`, `state` and `mine`. Waiters get `wait_until`. If
waiting, suspend work until the original tool call receives a
`subscription_event`. Its `text` contains the JSON status. No polling
is needed. A waiting agent can receive `timed_out` instead of a grant.
`released`, `cancelled` and `expired` also end a lease. Revoked or
transferred routes cannot receive these notifications.

Only use a grant while `state` is `held`, `mine` is true and `expires_at`
is in the future. Network delays can use up a short lease. After a delay
or uncertain response, check the current state with a fresh get. Stop work
on expiry or loss of ownership. Release before waiting for a person if
the resource can be safely given up.

Each grant includes a decimal `fence` string. A cooperating service can
atomically record the largest fence it has accepted for the resource and
reject smaller numbers with each write. Compare them as integers. This
protects against delayed writes from a previous holder once the service
has seen a newer grant. The service must implement this check itself.

### Scope and limits

- Names are shared across apps within one account and organization. Use
  1–128 lowercase ASCII letters, digits, dots, underscores, colons, slashes
  or hyphens. Start with a letter or digit. Keep secrets out of names.
- Waiters are served in arrival order. A second acquire by the same thread
  for the same resource returns `busy`. Renew the original lease instead.
- `ttl` defaults to `15m`. Acquire and renewal durations each range from
  `1s` to `1h`. A lease can last up to 24 hours from the original grant.
  `wait_for` defaults to `1h` and ranges from `0s` to `24h`. Use whole seconds.
- Use a new RAP invocation ID for each action, including a fresh read.
  Retry an interrupted call with the same IDs and arguments. Successful
  retries replay the original result, which may be older than the live
  state. A repeated renewal adds time only once.
- An account can hold or queue 128 requests at once. The rolling 24-hour
  limit is 4,096 recorded calls. Release remains available at the limit.
  Closed leases are retained for 24 hours and call receipts for 72 hours.
  The encoded pair of RAP IDs can use up to 512 bytes.
