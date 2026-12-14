# ADR-20261209153953 · Sandbox sessions remember their key; agent budgets count them

- **Status:** accepted (owner decisions, 2026-12-09: revoke "close them", attribution "any API key", budget "measured use", at budget "refuse new, close running")
- **Date:** 2026-12-09
- **Builds on:** ADR-20261208082038 (sandbox key scopes), ADR-20261111114059
  (agent budgets), ADR-20261027090013 (sandbox sessions),
  ADR-20261029085359 (agent keys).

## Context

A headless agent with a `sandboxes:write` key can start sandbox sessions,
but two things are missing.

1. Nothing records which key started a session. When an operator revokes a
   leaked or retired agent key, the sessions it started keep running until
   their lifetime ends, still holding its workspace, ports and egress.
2. An agent key's monthly budget prices always-on capacity only. Sandbox
   sessions are billed by measured use (`sandbox_session_usage.billable_mb_ms`),
   so an agent within its budget can still run up any amount of sandbox time.

## Decision

### 1. A session records its creator key

`sandbox_sessions.created_by_key_id` holds the API key that created the
session or fork. Any API key is recorded; a sign-in records none: a console
session, and the `cli-login` key `gregale login` mints, which is a sign-in
that rotates, signs out and expires on its own (closing sessions with it
would close a person's sandboxes when they sign in elsewhere). A session the
platform starts for itself (a promotion repair) records none either. The column has no foreign key, so
deleting a key row never blocks or cascades into sessions. `GET /v1/sandboxes`
shows it as `created_by_key_id` and filters on `?created_by_key=<key id>`.

### 2. A dead key closes its sessions

Revoking a key closes every open session it created:

- a queued session is closed by apid at once (outcome `key_revoked`);
- a live session has its close requested, and agentd closes it, the same as
  a person's close.

The revoke handler does this at once. A background pass in apid every 30
seconds also closes the sessions of any key that is revoked or past
`expires_at`, so a key that expires, ends its rotation grace, or is revoked by
any other path is covered too, and a close that failed is retried.

### 3. Agent budgets count measured sandbox use

For an agent key (`agent` scope or the MCP login label), measured sandbox use
is priced at the overage rate (`api.OverageMillicentsPerGBHour`, $0.05 per
GB-hour of `billable_mb_ms`) and added to a monthly spend,
`agent_sandbox_spend (key_id, month)`. The same 30-second pass charges it:
`sandbox_session_budget_charges` keeps the amount already charged per session,
so each pass adds only the difference and never double-counts. An advisory
lock lets only one apid charge at a time.

An agent's spend is its standing always-on cost plus this month's sandbox
spend. The sandbox part resets on the 1st (UTC); the standing part does not.
Reservations for priced changes leave room for the sandbox spend.

The budget can be overshot by what running sessions use between two passes
and before they stop. That is accepted: blocking each command on a budget
check would put the budget on the sandbox's hot path.

### 4. At the budget

- Every session an agent key at or over its budget starts (`POST
  /v1/sandboxes`, forks, and the sessions that browse, exec, desktop and job
  admissions start) gets the existing `403 Over the agent's budget` problem
  with the limit and the amount used, after the request's own checks pass.
  A promotion repair the platform starts is not held to it. A person's approval does not let a sandbox through; the
  person raises the budget instead.
- When a pass charges a key and finds it at its budget, the key's open
  sessions close with outcome `budget_exhausted`, as in §2.

Keys without a limited budget (unlimited, or a non-agent key) are never
refused or closed for budget. The budget is priced at the plan of the
account the key acts for, as `gregale mcp connection budget` shows it.

A live session closed for its key gets the ordinary close outcome: only
queued sessions carry `key_revoked` or `budget_exhausted` in this change.
Amendment 1 gives live and paused sessions the reason too.

## Consequences

- Two expand migrations: the column plus the two tables, then a concurrent
  partial index on open sessions by creator key. N-1 apid ignores the column.
- apid closes queued sessions itself and only *requests* the close of live
  ones; agentd still owns every other session transition.
- An agent sees the sandbox share of its budget in `gregale mcp connection
  budget` through the existing spend figure.

## Amendment 1 (2026-12-10): live and paused sessions end with the reason

A running or paused session closed for its key or budget used to end with
the ordinary `closed` outcome, so an agent or webhook consumer could not tell
it from its own close. Now:

- `sandbox_sessions` gains `close_reason_code` and `close_reason_message`
  (expand migrations; their CHECKs are added NOT VALID, then validated).
- apid writes them with `close_requested_at` when it closes a key's sessions.
  A close the customer asks for leaves them NULL.
- agentd reads them on lease renewal and ends the session with them as its
  outcome; the sweep that ends paused sessions does the same. With no reason
  the outcome stays `closed`.

N-1 agentd ignores the columns and records `closed`, as before. Session end
events read the session's outcome, so they carry the reason with no change.

