# ADR 20261205015000 · Apply reviewed comparison advances after browser approval

- **Status:** Accepted
- **Extends:** Agent approval (ADR-20261104140058)

Approval for a reviewed comparison canary can queue one exact advance. The
signed-in review form identifies the candidate, predecessor, current stage and
next traffic share. The decision stores the queued operation and reserves the
approval in the same transaction. Approvals for other operations still grant
the originating request permission to retry.

APID claims queued approvals with expiring leases. It checks the connection
and the approver's current authority and invokes the existing canary advance
handler with the stored guard. Only a valid claim can commit traffic. The
native transaction records the exact receipt and resulting approval state and
publishes the traffic notification. A worker that stops before commit leaves a
reclaimable lease. A worker that stops after commit leaves an applied receipt.

The caller can follow the approval by ID in the browser or MCP. The release
timeline and the CLI recover the same audit ID by comparison and original step.
An execution that encounters a changed stage reports stale. Existing release
gates can block the advance. The approval's expiry bounds retries.
