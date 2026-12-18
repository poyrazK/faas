# ADR-20261215085200 · Recovery for agent-submitted queue work

Proposed 2026-12-15. Extends ADR-20261214201500 and ADR-20261215074800.

## Context

A producer can see that a job exhausted its retries. Queue jobs do not
populate the async invocation attempt history, and an account's dead-letter
ledger includes work submitted by other threads. Agents need recovery for
their own jobs without receiving access to that ledger or raw diagnostics.

## Decision

Four [recovery tools](../agent-work-queues.md#recover-failed-jobs) resolve
the original production queue, producer receipt, endpoint, thread, issuer
and revocation cutoff. Apply these checks before paging. A transition
trigger records failed attempts and retries for indexed agent jobs.
Store only the generation, attempt, time, outcome and a failure category.
The history cascades with its work item and is excluded from environment
clones. Retain input counts in new enqueue receipts so a purged attachment
cannot silently turn into a job with no inputs.

Replays use the existing account admission lock and result-call receipts.
The queue binding lock serializes claims and controller changes. Lock
the source and compare the observed native replay generation. Stage an
eligible terminal `failed` job in the native dead-letter ledger within
the same transaction. Require a live ledger entry for a dead letter.
If an operator already holds that ledger lock, fail the request and roll
back. Reuse the native replay transition, replay audit and capacity checks.
The job and its batch position keep their IDs. Charge the queue operation
budget and enforce three generations per job, including operator replays.
Pool admission still charges the pool when it grants a new lease.

## Consequences

An acknowledged request can be repeated with its original RAP call ID.
A new batch request evaluates the failures at that time. It skips blocked
failures, and a conflict or capacity refusal during replay rolls the whole
transaction back. A replay can repeat external effects, so workers need
idempotency keys. The original producer window and artifact expiry remain
unchanged. History starts at migration time.

## Rollout

Apply both expand migrations before rolling out the control plane.
The first installs the failure table, trigger and expanded receipt check.
The second validates that check outside the table alteration transaction.
Roll back the application first if needed. Retain the expanded schema
until receipts have expired.
