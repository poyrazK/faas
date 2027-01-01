# ADR-20261227171500 · A sandbox session sets how long it stays paused

- **Status:** accepted, on in production since 2026-12-29 (owner; `FAAS_SANDBOX_PAUSED_RETENTION`)
- **Date:** 2026-12-27
- **Amends (when accepted):** ADR-20261122132055 §1 and §6 (a paused session ends after its own retention, or without one after `SandboxPausedRetentionDays`), its amendment on downgrades ("the session keeps the retention it was paused with"), and §9 (`paused_retention_s`).

## Context

A paused session is deleted after 7, 30 or 90 days, by plan. The customer cannot change that. An agent that waits months for a person loses its work, and a customer who wants data gone after a day has to delete each session.

E2B keeps a paused sandbox until it is killed, and lets the customer set a retention from 1 hour to 100 years (`lifecycle.paused_retention`, `set_paused_retention`).

The fixed days are not what bounds storage. `SandboxPersistentMax` (2, 10 or 50 sessions, paused ones included) does, and stored bytes above the plan's allowance have a price (ADR-20261122132055 §8 amendment 2). An account can already hold that many paused sessions all the time.

## Decision

### 1. API

`paused_retention_s` on `POST /v1/sandboxes` and `PATCH /v1/sandboxes/{id}`, for persistent sessions:

- `SandboxPausedRetentionMinSec` (3,600) to `SandboxPausedRetentionMaxSec` (3,153,600,000, 100 years of 365 days), the same on every plan with persistent sessions. These are E2B's bounds.
- Left out, or `0`, is the plan's `SandboxPausedRetentionDays`. The defaults do not change: a customer who sets nothing should not find years of storage on a bill.
- There is no separate "forever": 100 years says it, and `expires_at` stays a real date.
- The session's view shows `paused_retention_s` when it is set. A paused session's `expires_at` is when it is deleted, as before.

### 2. The clock

- It starts at each pause, and a resume stops it.
- A change to a paused session starts it again from the change. Counting from the pause would delete a session at once when the new time has already passed.
- A change to a running session applies at its next pause. Its `expires_at` is that pause and does not move.
- Every way into `paused` uses it: a pause, a lost VM and a lapsed lease. The store reads the session's own value in the statement that pauses it, so a change that races a pause is never lost.

### 3. Forks and checkpoints

A persistent fork, or a persistent session started from a checkpoint, starts with its source's retention. An ephemeral one has none.

### 4. Accounts that pay for no storage

A session kept for 100 years must not outlive the account's payments. agentd's sweep moves the end of a paused session to at most `SandboxUnpaidPausedRetentionDays` (90) from when it first sees that the account:

- is on a plan without persistent sessions (Free), or
- is suspended, waiting for deletion or under an abuse hold, itself or its organization: the accounts agentd starts no session for.

Before this change 90 days was the longest any session was kept, so a session that set nothing is not affected. One already due sooner keeps its end. `past_due` is not capped: the customer is still in the payment grace period. An account that comes back sets the retention again, or gets it at the session's next pause.

A Free account cannot change a retention (`agent_limit`, `SandboxPersistentMax`).

### 5. Clients

- `@gregale/sandbox-e2b`: `lifecycle: { pausedRetentionMs }`, `setPausedRetention(ms | null)`. `gregale-sandbox-e2b`: `lifecycle={"paused_retention": s}`, `set_paused_retention(s | None)`. `null` and `None` send 100 years, E2B's "until you kill it". The Python client refuses E2B's other `lifecycle` keys by name rather than ignoring them.
- `@gregale/agents-sandbox`: `pausedRetentionS`, `session.setPausedRetention(s)`.
- `gregale sandbox session create|update --paused-retention 180d`, and `plan` to go back.
- `paused_retention_s` on `gregale_create_sandbox` and `gregale_update_sandbox`.

### 6. What a long pause keeps

The files in `/workspace` are kept: the volume's newest backup is in object storage. The memory may not be: a capture restores only on the Firecracker version and CPU that made it (ADR-005), so a session paused across an upgrade resumes with `resumed_cold`. 
A session started from a customer's image needs that image to resume. Its runner job is protected from cache eviction while the session runs, but not while it is paused: an account can have as many persistent sessions as cached images or more (Pro 10 and 10, Scale 50 and 25), so paused sessions could keep every slot for years and no new image would run. agentd's sweep instead pins the image's prepared layer on every persistent session (`pinned_registry_rootfs_key`), which the storage sweep already keeps until the session ends. This part has no switch. A session started from a template boots the template's live build, so deleting the template ends what it can resume from, as before.

## Rollout

1. Ship with the switch off. Both migrations are expand-only.
2. Once every agentd runs the release, set `FAAS_SANDBOX_PAUSED_RETENTION=1` on apid. An older agentd pauses with the plan's retention, which would delete a session earlier than its customer asked.
3. Storage billing (`off`, `shadow`, `live`) should be live before this is announced: longer pauses are free until then.

Before a rollback below this release, turn the switch off. Sessions already paused keep their end; one that pauses under the older agentd gets the plan's days.

## Alternatives

- **Keep every paused session until it is deleted, as E2B does.** It changes what existing customers store without asking them.
- **A maximum per plan.** It limits time, which costs little, and not the number or size of sessions, which are limited already.
- **An account-wide default.** Useful for a customer with many sessions, and possible later beside this one. Not built.
