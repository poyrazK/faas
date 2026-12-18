# ADR-20261215125900 · Dependencies between agent queue jobs

Proposed 2026-12-15. Extends ADR-20261214201500, ADR-20261215074800
and ADR-20261215085200.

## Context

Run pipelines coordinate versioned Run tasks. Hosted queue workers claim
messages on production pull bindings. Previously, the producer had to wait
for results, check for failures and submit the next stage itself.

## Decision

Allow [one new job](../agent-work-queues.md#run-jobs-in-dependency-order)
to depend on 1–16 earlier submissions by the same account, app, binding,
endpoint, thread and issuer. The server assigns the child ID. An immutable
edge always points to an existing vertex, making cycles impossible.

Acquire the account and queue locks, then lock native prerequisites in
message ID order before reading current status. Register ordered IDs and
the unsatisfied subset in the same transaction that admits one new native
invocation and records its idempotent receipt. Reserve queue capacity now.
Hold the job outside the due range so older hosts cannot claim it during a
rolling deployment. New native and hosted claim paths also check the hold.
Limit each prerequisite to 128 outstanding links to bound completion work.

Both native and agent workers commit successes through the invocation
state transition. Lock affected dependency rows in child ID order and
remove the completed ID from each current set. The last success makes
the existing invocation due. A rollback leaves the hold intact. This also
handles upstream replay without a new submission or a polling agent.
Single-job cancellation uses the existing producer receipt check,
operation quota, claim invalidation and result-call ledger.

## Consequences

Workers with a current claim may read direct results in declared order.
The producer explicitly selects those inputs when linking jobs. Results
exclude artifacts, checkpoints, payloads and indirect parents. Existing
file grants remain separate. Callback revocation blocks result access.
Apply the earliest prerequisite receipt expiry to held work. Cleanup
cancels expired holds and losing the child's receipt cancels blocked work.
The dependency table is operational and excluded from environment clones.

Cancellation affects one job. Children of a cancelled job remain blocked
until cancelled or expired. Agents should inspect prerequisites before
deciding what to cancel. Pending counts include blocked work. Pool budget
is charged on dispatch and the normal replay limits continue to apply.

## Rollout

Apply both expand migrations before enabling the handlers. Validate the
extended result-call constraint after the initial DDL lock is released.
During rollback, keep the schema while active jobs and receipts drain.
The down migration cancels any remaining holds before removing the table.
