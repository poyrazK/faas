# ADR-20261215071800 · File sharing for queued agent jobs

Proposed 2026-12-15. Extends ADR-20261214153100 and ADR-20261214201500.

## Context

The submitting thread does not know which worker will claim its job.
Workers returning artifact IDs also need a way to authorize the producer
to read those files. An ID alone carries no permission.

## Decision

[Queue tools](../agent-work-queues.md#share-files-through-a-queue) admit
owner-checked input attachments in the enqueue transaction. A successful
claim binds that job's inputs to the claiming thread and issuer. The
access view checks the current queue binding, app, organization, callback
revocations, attempt, replay generation, lease deadline and receipt
fingerprint. Redelivery replaces the reader. Native workers receive no
artifact grant.

Workers explicitly share their own outputs at completion. Insert the
producer grant in the same transaction as the native acknowledgement and
result. The address comes from the submitting call. Existing references
stay private by default. The result API reports live shares separately
from historical references.

Use the existing artifact read and import path. Prefer ownership when
a file has multiple grants and return one list entry per file. Store the
authorizing call ID on queued imports and verify it again at dispatch so
a later attempt cannot authorize an old queued transfer.

## Consequences

The grant cannot outlive the file or the 48-hour producer window. Deleting
work history or an artifact cleans up its associations. Cancellation
preserves completed outputs. Imported copies remain with the recipient.
The new table is operational and excluded from environment clones. Apply
the expand migration before rolling out the API and dispatch workers.
