# ADR-20261214201500 · Collect results from hosted agent queues

Proposed 2026-12-14. Extends ADR-20261214193800.

## Context

A thread distributing work dynamically needs to correlate individual
outputs, wait for progress and stop unnecessary work. A job can be taken
by a native worker or by a different hosted thread on each attempt.

## Decision

Add [batch submission and result tools](../agent-work-queues.md) to the
hosted queue interface. Keep admission, attempts, leases and terminal
state on the native queue. Index each agent message by the submitting
enqueue call and its one-based position. A batch shares one transaction,
receipt and binding. Admission failure rolls back the entire group.

Store optional JSON and worker-owned artifact references in the same
transaction as a successful lease acknowledgement. This gives completed
results the producer receipt's retention even if invocation history is
removed. Artifact permissions and expiry stay independent. Only the
originating thread, issuer and live app binding can read the index.

Park result waits in a separate call table. The callback worker leases
due waits and retries delivery under the original inbox key. Persist
terminal IDs and counts for replay. Page outputs separately to fit the
encoded RAP envelope. Cancellation takes the same binding lock, cancels
outstanding agent invocations and removes native lease receipts.

## Consequences

Apply the expand migration before apid. Both tables are operational and
excluded from environment clones. Older workers can still acknowledge
jobs without output. Rolling back apid pauses result delivery. Existing
queue recovery continues independently. The producer's 48-hour cleanup
window limits result retention. External effects still need deduplication.
