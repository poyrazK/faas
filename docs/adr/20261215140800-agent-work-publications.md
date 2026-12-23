# ADR-20261215140800 · Named artifact outputs for dependent queue jobs

Proposed 2026-12-15. Extends ADR-20261214153100, ADR-20261215071800
and ADR-20261215125900.

## Context

Workers can read their prerequisites' JSON results and producers can
attach their own files. The worker generating a large output owns that
file. The producer would have to wake up, import a shared copy and save
it again to pass it along.

## Decision

A worker can [publish a file by name](../agent-work-queues.md#pass-files-between-dependent-jobs)
on its current claim. Use the queue call ledger and daily operation budget.
Stage up to four names per job attempt. Each name is immutable and refers
to one owned artifact. Store references only, leaving the existing limits
on file size, retention and count in force. Bind a publication to a claim
and activate it in the same transaction as the successful acknowledgement.
An unavailable staged file rolls back completion, including any dependent
release. A subsequent hosted claim clears staging from earlier attempts.
Native acknowledgements never activate a hosted attempt's publications.

Publish to all direct dependents, including those admitted later by the
same submitting thread on the same binding. Keep producer file sharing
separate. Bind each dependent to its current hosted claim. A private
view checks the queue route, job, lease, replay generation, receipt
fingerprint, callbacks, file and producer windows. Admission additionally
checks the caller's thread and issuer. Dispatch checks the exact host-set
access ID again. Its components identify the claim, publication and
consumer. An unrelated grant or replacement claim cannot revive an old
import. Reuse the sandbox's verified file transfer and action budget.
Resolve exact retries before looking up current access. A changed import
using an accepted call ID returns HTTP 409 directly so that its error
cannot claim the original action's pending callback.

Record the first successful import per publication and consumer on sandbox
action completion. This permits lineage to outlive sandbox cleanup and
file deletion. Only the original producer can inspect the graph. It
contains no sandbox paths, claim secrets or file contents. Both new tables
are operational and cascade with their work items.

## Consequences

No coordinator has to transfer bytes. A worker can import an explicitly
published output while its claim is live. Imported copies and transfers
already started may outlive a grant. Subsequent stages must publish
their own files. A published output may expire before all jobs use it.
Lineage shows successful imports into sandboxes. It cannot establish
whether a model read the bytes.

## Rollout

Apply the expand and validation migrations in order before deploying
the API and sandbox workers. Upgrade transfer dispatchers before enabling
the new tools. Older dispatchers reject dependency access IDs. To roll
back, disable these tools and drain actions and queue receipts before
removing the tables and reverting the operation constraint.
