# ADR-20261214193800 · Hosted agent work queues

Proposed 2026-12-14. Extends ADR-1140 and ADR-20261030125501.

## Context

Agents need to share a backlog between available workers. Named handoffs
require a designated receiver. Gregale's production pull queues already
manage capacity, visibility, work lanes, retries and dead letters.

## Decision

Expose [six RAP tools](../agent-work-queues.md) over enabled production
pull bindings of the calling app. Use the live endpoint route to determine
the account, app and organization. Pin calls to the immutable binding ID.
Require a callback grant and an authorized caller. Recheck the original
issuer and revocation time before a parked call resumes.

Store the RAP call ID and request digest in the transaction that admits,
leases or settles an invocation. The call table also holds routing metadata
for deferred claims. The agent receives an opaque claim UUID. The backend
checks the owning endpoint, thread, issuer, binding, live attempt, replay
generation and fingerprint of the original queue receipt at settlement.
The call table contains neither payloads nor usable native lease tokens.

Hosted claims read partial indexes ordered by due time for both binding IDs
and legacy queue names. The index predicate measures compact, escaped JSON
against the 1,024-byte hosted payload limit. Native leases use the original
indexes. Recheck the payload under the invocation lock before charging an
attempt. This keeps claim queries bounded even when native-only messages
precede every eligible job. Changing the wire limit requires rebuilding
the hosted indexes with a matching predicate.

Check running work across invocation and trigger lanes before limiting
the candidate list. Recheck capacity under the fairness lock. An empty
pool poll discards its provisional call and commits any dead letters or
lane expiries without consuming a worker attempt.

For a legacy message with no binding ID, match the current receipt and
attempt to the hosted claim using the indexed lease fingerprint. Charge
the live lease to that claim's binding across a rename. Native receipts
without a hosted claim continue to use the queue name. An enqueue retry
resolves the accepted binding by call ID and checks the original request
hash, even if a different queue now uses the old name.

A positive wait creates a durable pending call if the queue is empty or
at capacity. The existing callback loop takes due waiters with skip-locked
selection and a short retry lease. No open database connection or running
agent is needed between checks. It publishes a normal tool result using
the original RAP ID and acknowledges delivery after the append. A lost
acknowledgement reuses the same message key. The callback loop also
reclaims old call records in bounded batches.

## Consequences

Native workers and agents consume the same messages. Each attempt has one
live lease. External effects still need idempotency across attempts.
Backoff and the attempt ceiling come from the ordinary queue policy.
The inbox size limits agent payloads. A native consumer can drain larger
messages without changing its existing API.

Apply the expand migration before deploying apid. The table is operational
state excluded from environment clones. A binary rollback pauses pending
agent waits. Already leased work remains recoverable by the queue service.
