# Recover confirmed event deliveries after a production release rollback

## Context

The canary event-loss policy evaluates proposed subscription changes before
cutover. A release can still cut over with an intentional loss budget or
without a gate. If that release is rolled back, events already accepted keep
their original recipient snapshots. Normal event backfill takes a subscription
and a time range supplied by the operator.

## Decision

Record the time and previous subscription owner each time a full production
deployment applies a manifest-owned subscription set. Track a recovery window
only when the exact predecessor is restored. PostgreSQL serializes the snapshot
read and the release transition with the existing acceptance advisory lock.
Receipt timestamps use the database clock inside that lock.

Preview a bounded page against the currently restored ordinary subscription.
A receipt is eligible if its known, settled snapshot had no matching route to
the app, the restored target matches, the app has no existing backfill for the
receipt, and the original delivery deadline allows admission. Exclude the
already-captured target even when its captured filter differs. Keep payloads
on the server and report the receipt identity and skipped counts. Existing
releases get a baseline for recording future transitions.

Approval rechecks the window, target revision, retention, and the exact
selected receipt rows before inserting ordinary backfill items. Lock selected
receipts in acceptance order and use the existing backfill claim and outcome
path. A stale selection fails as a unit. A standard repeat request with an
idempotency key returns the original job.

## Consequences

A partial canary or a rollout replaced by a different successor has no
recoverable rollback window. Preview coverage depends on retained receipts
and captured ordinary routing evidence. Later transitions replace the
currently recoverable window. Expired and work-bound deliveries keep their
ordinary recovery workflows.
