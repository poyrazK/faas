# ADR-20261215113800 · Checkpoints for hosted queue jobs

Proposed 2026-12-15. Extends ADR-20261214201500, ADR-20261215074800 and
ADR-20261215085200.

## Context

A pool assigns a fresh thread on redelivery. A workspace snapshot is scoped
to the original thread. App-wide memory grants more access than a worker
needs. Multi-step work needs a resume point that survives loss of a lease
and remains private to the next worker holding the job.

## Decision

Store one [versioned checkpoint](../agent-work-queues.md#resume-a-job-from-a-checkpoint)
per agent work item. A live claim permits reads, saves and clears. Resolve
the message from the claim receipt. Check the account, org, app, binding,
endpoint, thread, issuer, revocations, native receipt fingerprint, attempt,
generation and lease expiry. Retain the original 48-hour producer window.
The producer reads only counts, version and timestamp alongside job status.

Reuse the queue transaction and call ledger. Serialize work with account,
binding and invocation locks. Check the expected version on each write.
Clearing replaces the saved bytes with an empty record at a higher version
so an earlier update cannot recreate the cursor. Keep only the request
hash and routing and progress metadata in write receipts. Charge writes
to the queue operation budget. Limit state to one 1,024-byte JSON object.

Retain state through retries, failed attempts and dead-letter replay.
A database trigger removes it when the invocation completes, is cancelled,
expires or is superseded, including through native queue operations. The
producer cleanup cascade bounds retention. Exclude operational state from
environment clones.

## Consequences

Workers validate restored data and deduplicate effects between saves.
Each new assignment spends the usual attempt budget. A checkpoint grants
no additional time or file access. Native submissions without a producer
receipt can continue to use ordinary claims and settlement.

## Rollout

Apply both expand migrations before enabling the tool handlers. The
second validates the extended operation constraint after the DDL lock
is released. Roll back the application first and keep the schema until
the new receipts expire.
