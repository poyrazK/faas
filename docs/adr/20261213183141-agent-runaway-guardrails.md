# ADR-20261213183141 · Runaway guardrails for agent connections

- **Status:** proposed (owner decisions 2026-12-13).
- **Date:** 2026-12-13
- **Extends:** ADR-20261107220000 (agent activity), ADR-20261111114059 (agent
  budget), ADR-20261209153953 (sandbox key attribution), ADR-20261211105719
  (keyless CI agents).

## Context

Agents now run with nobody watching: hosted MCP sign-ins, agent keys in
scripts, and keyless CI runs. When one loops (retries a broken call,
reopens a sandbox on every step), only account-wide limits stop it:

- **Sandboxes:** an account runs at most `AgentRunConcurrentPerAccount`
  sessions and queues `AgentRunQueuedPerAccount` more. One looping agent can
  fill the whole queue, and the person's own sessions wait behind it.
- **Writes:** nothing limits how fast an agent key writes. The per-IP limiter
  only covers authentication.
- **Spend:** the connection's monthly budget stops it eventually, after the
  money is spent.

## Decision

Owner decisions, all recommended options plus the per-run cap.

### 1. Open sandboxes per connection

A connection holds at most N open sandbox sessions: those it created that
have not ended (every state but `closed`, `expired` and `failed`; a paused
session still counts). The count is taken in the admission transaction,
next to the account's queue cap, from `sandbox_sessions.created_by_key_id`
(ADR-20261209153953). Past it, create answers **429** `agent_limit`, naming
`AgentConnectionSandboxes` with the limit and the observed count.

Default `AgentConnectionSandboxesDefault`, per plan; ceiling: the account's
own capacity (`AgentRunConcurrentPerAccount + AgentRunQueuedPerAccount`).
Free has no sandboxes.

### 2. Open sandboxes per keyless CI run

A keyless run (ADR-20261211105719) holds at most M open sessions across its
attempts and re-exchanged tokens. A session records the run token that
created it (`sandbox_sessions.created_by_run_token_id`); the count joins the
token's run (`oidc_exchanged_tokens.agent_run`, amendment 2). Past it: 429
`agent_limit` naming `KeylessRunSandboxes`.

Default `KeylessRunSandboxesDefault`, per plan; ceiling: the connection's
sandbox cap.

### 3. Write rate per connection

A connection's writes (the requests its activity log records: `POST`, `PUT`,
`PATCH`, `DELETE`) pass a token bucket: it holds the per-minute rate and
refills at that rate. Past it, the write answers **429**
`agent_write_rate_limited` with `Retry-After` and the limit, before the
approval gate and the handler. Reads are not limited.

Default `AgentConnectionWritesPerMinuteDefault`; ceiling
`AgentConnectionWritesPerMinuteMax`, per plan.

Each apid instance keeps its own buckets in memory: with N instances a
connection can write N times the rate. Gregale runs one control plane today;
a shared bucket waits for a second one.

### 4. Failure breaker

`AgentFailureBreakerThreshold` writes in a row that fail (a 4xx other than
429, or a 500) trip the connection's breaker. 429 is a limit, not a failure;
502, 503 and 504 mean Gregale is unavailable or out of capacity, and a
platform outage must not pause every busy agent and email its owner. A write that succeeds resets the
count, and so does `AgentFailureBreakerWindow` without a failure. A tripped
connection's writes answer **429** `agent_paused` with `Retry-After` for
`AgentFailureBreakerCooldown`; its reads still work, so the agent can look at
what went wrong.

The trip is stored (`agent_connection_pauses`), so every apid instance
refuses the connection's writes until it ends; instances read it through a
short per-key cache. A person can end it early.

On a trip, once per connection per `AgentFailureBreakerNotifyCooldown`:

- an `agent.connection.paused` event to the account's webhook receivers that
  subscribe to it;
- an email to the person who connected the agent (the key's account), sent by
  meterd from `agent_pause_notifications`, as approval emails are.

The event and the email name the connection, the failures, the last failed
method, path and status, and when the pause ends. They never carry request
or response bodies.

### 5. Per-connection settings

Defaults come from the plan (`pkg/api/limits.go`). A person sets a
connection's own values up to the plan's ceilings:

- `GET /v1/agent-connections/{id}/limits`: effective values, defaults,
  ceilings, the connection's own settings and any pause. An agent reads its
  own at `/v1/agent-connections/self/limits`.
- `PUT /v1/agent-connections/{id}/limits`: `sandboxes`, `run_sandboxes`,
  `writes_per_minute`; `null` returns a value to the default.
  `"resume": true` ends a pause. Like the budget, it needs a person's
  credential, not an agent key.
- CLI: `gregale mcp connection limits <id> [--sandboxes N]
  [--run-sandboxes N] [--writes-per-minute N] [--default] [--resume]`.

Settings live in `agent_connection_limits`, one row per connection key,
deleted with the key.

### 6. Idempotent sandbox create

`POST /v1/sandboxes` already honours `Idempotency-Key` (24 h replay), and the
Go client sends one per call. The gap is an agent that repeats the whole call
after a timeout: that is a new key, and so a second sandbox. The MCP tool
`gregale_create_sandbox` takes an `idempotency_key` argument and sends it as
the header; `gregale sandbox session create` takes `--idempotency-key`.

## Release safety

New tables and one nullable column; expand-only migrations. The previous
apid writes no `created_by_run_token_id` and enforces none of this; once the
new apid runs, the caps apply. meterd's notifier drains a table the previous
meterd does not read; nothing else depends on it.

## Consequences

- One looping agent can no longer take the account's whole sandbox queue or
  write without limit.
- A connection that keeps failing stops writing within
  `AgentFailureBreakerThreshold` requests, and its person hears about it.
- The write rate and the failure count are per apid instance (§3, §4); the
  pause itself is shared.

## Not in this ADR

- Read rate limits.
- Caps on other resources an agent creates (apps, deploys, databases); the
  budget covers their cost.
- An organization-wide setting that applies to every agent acting in it.
