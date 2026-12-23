# ADR-20261217133700 · Track owner approvals in hosted agent inboxes

Proposed 2026-12-17. Extends [hosted jobs](20261217120200-hosted-agent-jobs.md)
and [workflow recovery](20261217124800-hosted-agent-stored-workflows.md).

## Decision

Track the exact calling account, agent key, app, endpoint, thread and
callback generation when a job or workflow proposal creates a native
owner approval. Insert both records in one transaction. An exact replay
of the original proposal may add tracking for an older approval.

The approval inbox tools give the originating callback and live key
access to receipt metadata. A decision watch attaches one RAP call ID
to the receipt and becomes deliverable after the subscription response
is appended. A replica leases the watch and fixes its decision status
before publishing, then confirms delivery using the existing idempotent
inbox append. If delivery is retried, the stored decision and message ID
stay the same. The native write tool continues to own dispatch.

## Rollout

Apply the additive migration before enabling
`FAAS_AGENT_APPROVAL_INBOX=1`. Use personal inboxes with the hosted job
or workflow resume tool enabled to canary status, denial and delivery.
