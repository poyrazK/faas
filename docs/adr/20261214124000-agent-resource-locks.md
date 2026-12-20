# ADR-20261214124000 · Cooperative resource locks for hosted agents

Proposed on 2026-12-14. Extends ADR-20261030125501 and ADR-20261214085700.

## Context

Two independent agent threads can both want an exclusive turn on a staging
app. A queue lease covers a message, and an accepted handoff covers one
task. Neither identifies the resource across independently created tasks.

## Decision

Add four RAP tools to acquire, inspect, renew and release a named lease.
Scope the name to the calling app's account and organization. Bind each
lease to its original production route, thread and issuer. A lease changes
no platform permission. External services can check the increasing fencing
number on writes. See [the tool guide](../agent-resource-locks.md).

A short PostgreSQL transaction serializes each account's admissions,
expiry, renewal and FIFO promotion. Read the database clock after entering
the transaction. A partial unique index enforces one holder even when
the organization is null. An identity column orders requests and supplies
the fence. The caller's lease UUID is independent of that ordering.
Bound account volume and total lifetime. Release stays available at quota.

Persist each result with a hash of the normalized request and route.
Replay it on retry. A new read needs a new invocation ID. Only notify
registered inboxes after publishing the initial subscription result.
The existing callback worker advances deadlines, rechecks authority and
leases notifications for 30 seconds. A state-specific acknowledgment
cannot clear a later terminal notification. A terminal state can supersede
an undelivered grant. Withdrawn routes and revoked threads lose their
leases. A crashed writer may still be executing, so callers must honor
deadlines and downstream services must enforce fencing where required.

## Rollout

Apply the additive migration before deploying apid. Use the existing
agents capability and RAP discovery. Exclude both operational tables
from environment clones. Old clients can ignore the new tools. During
a rollback, drain active leases before removing the callback worker.
