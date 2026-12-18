# ADR-20261215160800 · Output contracts for hosted queue work

Proposed 2026-12-15. Extends ADR-20261214201500, ADR-20261215125900
and ADR-20261215140800.

## Context

A job can acknowledge success with no output. A dependent worker might
then discover that its input is missing, after the original lease and
opportunity to fix the result have gone.

## Decision

Allow a producer to [require JSON results and named publications](../agent-work-queues.md#require-job-outputs)
when submitting a single job, a batch or a dependent job. Compile the
bounded schema with the existing Run validator before taking queue locks.
Store a compact copy of the contract on each work item and include the
requirements in the request hash. Retry and replay keep the original
message ID and requirements.

Only a live claiming thread can inspect its contract and the last report
for its claim. Record previews and rejected completions in the queue call
ledger for idempotence and daily accounting. Keep a bounded diagnostic
and the ID of the claim that produced it. A new attempt starts unchecked.
A preview grants no file access and consumes no additional lease.

Check the actual submission under the invocation lock, including availability
of the named files staged by this claim. On failure return the errors and
existing lease deadline. On success write the result, publish the files
and acknowledge in one transaction. Failure to settle rolls back all three.
A database trigger rejects transitions to completed before a contracted
work item has its finished timestamp. Native consumers skip these jobs at
candidate selection because their acknowledgement has no result channel.

## Consequences

Contracts bound the structure of JSON and the presence of files. The
consumer remains responsible for verifying content. The producer's
48-hour window bounds retention. Deleting the contract during cleanup
cancels unfinished work so it cannot become eligible for plain acknowledgement.

Apply the expand migration and validate its operation constraint before
enabling new producers. Upgrade queue consumers first so older hosts do
not attempt plain settlement. Drain contracted jobs before reverting the
schema. The down migration cancels remaining pending or leased contracted
work and drops its requirements and reports. Retain the expanded operation
constraint until validation call receipts expire if rolling back binaries.
