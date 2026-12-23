# ADR-20261214104700 · Human input for hosted agent threads

Proposed on 2026-12-14. Extends the RAP toolset and ordered inbox from
ADR-20261030125501 and the hosted event delivery worker.

## Decision

Provide free text, a choice or a small form through `gregale_ask_human`.
A thread can inspect or withdraw its own question. The original ask receives
a subscription result, so an idle runtime can park. Register the question
for replies only after the initial inbox append succeeds. Retrying an ask
reuses the same database row and message ID.

Dashboard sessions and ordinary CLI account credentials use a separate
list and answer surface. Check current app access, callback revocation,
issuer, account and organization. Reject agent and workload credentials.
Use the first valid answer. The account or key identity belongs in the
audit trail. No approval or permission is created.

## Persistence and rollout

Store the typed question, actor, result and pending delivery on one
operational row. Serialize account admission for bounded volume. Competing
answers and cancellations update only a pending, registered row before
its deadline. The apid callback worker expires requests, leases terminal
notifications for 30 seconds with `SKIP LOCKED` and publishes a stable
message ID. Deleted, revoked and transferred routes cannot receive replies.
Clean up terminal rows after 24 hours. Exclude this table from environment
clones. See [the guide](../agent-human-input.md) for limits and examples.

Apply the additive migration before deploying apid, then publish the CLI
and dashboard. Keep the existing agents capability and dashboard build
flag. Existing runs, approval gates and other RAP tools retain their behavior.
