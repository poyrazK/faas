# Roll back on confirmed terminal event handler failures

## Context

The event execution watch alerts on handler attempts attributed to the new
release. Transient errors contribute to its alert budget even when delivery
later succeeds. A rollback policy needs a separate terminal failure count.

## Decision

An execution watch can opt into rollback with an explicit terminal failure
budget. Freeze the budget when production activates the subscription window.
The rollback sample counts distinct receipts with a verified success,
terminal failure, or dead letter on the watched deployment. Apply the
failure budget to distinct receipts with a terminal failure or dead letter.
The alert continues to report retryable failures.

The checked rollback worker re-reads confirmed terminal outcomes from
the open window before preparing the exact predecessor and again before
traffic moves. Both rechecks require an untruncated sample that satisfies
the minimum and exceeds the terminal budget. The existing checked operation
also verifies the serving release, artifact, readiness, bindings, active
release commands, and database rollback guards.

Both event watches use the window ID as their checked operation identity.
The app lock serializes creation and recorded refusals. A checked operation
records the watch that authorized it. Status can show the operation for both
watches, and the timeline records each transition once.

## Consequences

An execution watch with pending acknowledgments or unknown outcomes can
trigger an alert or rollback once enough other receipts have confirmed
terminal outcomes. Traffic changes require a verified, current predecessor.
A stale, expired, truncated, or depleted sample exposes a blocking reason.
