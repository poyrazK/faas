# Show the approved recovery on the watched receipt review

The watch review looks for a backfill item from the same routing incident and
tested subscriber before checking eligibility. The item must match the watch’s
original outbox ID, source, event ID, and acceptance time. If multiple approved
items match, the review shows the most recent one. The approval record and
backfill item supply the link for existing watches and new approvals.

The review reads routing and execution evidence in one database snapshot. A
saved handler result can verify success after the source receipt is pruned.
An exact retained invocation can show current execution and link to the
invocation API when the viewer has access. The backfill item link filters the
existing item endpoint by acceptance ID.
