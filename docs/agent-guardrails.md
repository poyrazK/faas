# Keep a runaway agent in check

An agent stuck in a loop can open sandbox after sandbox, or fire the same
failing request hundreds of times. Every agent connection (a hosted MCP
connection, an agent key or a keyless CI run) has limits that stop it early.
They apply from the first request; you can change them per agent.

## The limits

| Limit | Free | Hobby | Pro | Scale | Past it |
|---|---|---|---|---|---|
| Open sandboxes per agent | 1 (max 3) | 4 (max 22) | 15 (max 105) | 60 (max 1020) | `429 agent_limit` |
| Open sandboxes per keyless CI run | 1 | 2 | 5 | 20 | `429 agent_limit` |
| Writes a minute per agent | 20 (max 60) | 60 (max 300) | 120 (max 600) | 300 (max 1200) | `429 agent_write_rate_limited` |

- An open sandbox is any session the agent started that has not ended; a
  paused persistent session still counts. Close one and the agent can start
  another.
- A keyless CI run's limit covers every attempt and token of the same
  GitHub Actions run. It is never above the agent's own limit.
- Writes are `POST`, `PUT`, `PATCH` and `DELETE` requests. Reads are never
  limited. A refused write carries `Retry-After`.

## The failure breaker

When 25 writes in a row fail (any `4xx` but `429`, or a `500`), Gregale pauses
the agent's writes for 10 minutes. A `502`, `503` or `504` means Gregale itself
is unavailable and never counts. A write that succeeds resets the count, and so
do 5 minutes without a failure.

While paused, the agent's writes answer `429 agent_paused` with `Retry-After`.
Its reads still work, so it can look at what went wrong. The pause ends by
itself.

When it pauses, at most once an hour per agent:

- the member who connected the agent gets an email naming the failures and
  the last failed request;
- account webhooks subscribed to `agent.connection.paused` get an event.

Neither carries a request or response body.

## See and change an agent's limits

```sh
gregale mcp connection limit get <id>
gregale mcp connection limit set <id> --sandboxes 3 --writes-per-minute 30
gregale mcp connection limit set <id> --run-sandboxes default
gregale mcp connection limit set <id> --default
gregale mcp connection limit set <id> --resume
```

`--resume` ends a pause now. A value goes up to the plan's max. Changing
limits needs an admin credential. An agent reads its own with
`gregale mcp connection limit get --self`, or
`GET /v1/agent-connections/self/limits`.

The API is `GET` and `PUT /v1/agent-connections/{id}/limits`. In `PUT`, a
field left out keeps its setting, `null` returns it to the default,
`"default": true` resets every limit and `"resume": true` ends a pause.

## Retry a sandbox create safely

If an agent's sandbox create times out, repeating it with a fresh request
can start a second sandbox. Send your own idempotency key, and send the
same key on the retry: Gregale returns the first call's sandbox for 24 hours.

- MCP: `gregale_create_sandbox` takes `idempotency_key`.
- CLI: `gregale sandbox session create --idempotency-key <key>`.
- API: the `Idempotency-Key` header on `POST /v1/sandboxes`.

## Related

- [Limit how much an AI coding agent can spend](agent-budget.md)
- [Approve or deny an agent's request](agent-approval-requests.md)
- [See what your coding agents did](agent-activity.md)
