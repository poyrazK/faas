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

Before limiting the candidate list, check both invocations and broker
records for earlier work on the same key and for running work that fills
the fairness limit. Otherwise a page of blocked jobs can hide ready work
on unrelated keys. Recheck ordering and capacity under the lane and
fairness locks. An empty pool poll discards its provisional call and
commits any dead letters or lane expiries without consuming a worker
attempt.

For a legacy message with no binding ID, match the current receipt and
attempt to the hosted claim using the indexed lease fingerprint. Charge
the live lease to that claim's binding across a rename. Native receipts
without a hosted claim continue to use the queue name.

Look up synchronous receipts in both call tables by endpoint, thread,
operation and call ID. Queue receipts record their binding ID directly.
Result receipts identify it through the digest of the stored routing
bytes and binding UUID. Check the incoming request hash and issuer before
returning either receipt, even if a different queue now uses the old name.

A positive wait sets a deadline. Check the shared waiter limit under the
account lock only when a claim or result wait needs to park. A scheduled
retry identifies a parked call, which still requires the name to match
its binding. The callback loop takes due waiters with skip-locked selection
and a short retry lease. No open database connection or running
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

## Amendment 1 (2026-12-24): pull bindings on function apps

Hosted agents run on functions (ADR-20261030125501), but a function app
could hold only push bindings, so no function agent could use these tools
once its `http` workload class was recorded. A function app now accepts an
explicit `mode: pull` with `workload_class: worker`. Its consumers are the
app's agent threads, which hold leases through `gregale_claim_work`; its
instances still consume only by push, and the default for a function
binding stays push/http. Such a binding has no trigger and starts no
instances by itself: jobs wait until a thread or a worker pool claims them.

Environment-scoped settings may carry the binding, so clones and branches
of the app keep working. GitOps definitions and the `functions:` block of
a manifest still accept only push for functions.
