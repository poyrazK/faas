# ADR-20261224200000 · Sandbox names, expiry warnings, credential rules, model and npm credentials, request forwarding

- **Status:** proposed (owner decisions, 2026-12-24: names "Per account, reusable"; a request no rule allows "Refuse with a clear 403"; extend "Up to the plan's cap"; forwarding "Placeholder only")
- **Date:** 2026-12-24
- **Builds on:** ADR-20261027090013 (sandbox sessions), ADR-20261210083328 (sandbox events), ADR-20261208174206 (credential brokering), ADR-20261202083459 §1 (customer egress proxies)

## Context

A comparison with Vercel Sandbox (2026-12-24) found six things customers of a sandbox service expect and Gregale lacks. A client must store a session's id to find it again. Nothing says a session is about to end. A brokered credential opens everything its token opens on its hosts. An agent in a sandbox needs a model key and an npm token arranged by hand. A company cannot see or approve the requests an agent makes.

Changing a live session's lifetime within the plan already exists: `PATCH /v1/sandboxes/{id}` with `lifetime_s`. It is unchanged.

## Decision

### 1. Names

- `POST /v1/sandboxes` takes `name`: 1-63 lowercase letters, digits and inner hyphens. `GET /v1/sandboxes?name=` finds it.
- A name is unique among the account's **open** sessions: those that have not ended and were not asked to close. Closing a session frees its name at once, before its VM is gone.
- `get_or_create: true` answers `200` with the open session of the name and a fresh token, or creates it with `201`. The request's other fields shape only a new session; an existing one is returned as it is. A paused session is returned paused, and its next call resumes it.
- Without `get_or_create` a taken name is `409 sandbox_name_taken`.
- The lookup and the insert share the account's lock, so two creates at once make one session.
- A session of another platform tenant is never returned: the name is taken. A session linked to an app needs the access its `GET` needs.
- A batch, a fork and a start from a checkpoint take no name.

### 2. `sandbox.expiring`

- agentd publishes it when an ephemeral session's end is `SandboxExpiringWarnSec` (60 s) away, or half the idle timeout when that is shorter. The end is the lifetime, or the idle timeout when that comes first; `reason` says which (`lifetime` or `idle`), and `expires_at` when.
- It is published once per end. A call, or a longer lifetime, moves the end, and the new one is warned about again.
- Persistent sessions pause rather than end, and are not warned about.
- It reaches the bus and account webhooks as the other sandbox events do. Delivery is not guaranteed before the end.
