# Verify handler outcomes for release recovery backfills

## Context

A release event recovery approval starts a backfill for a selected page of
missed events. The job finishes once it settles routing, while admitted
handlers can still be pending or can fail.

## Decision

Record the release window with the approved backfill in the same transaction
as job creation. Store the exact invocation ID, creation time, and replay
generation when the job admits a handler. Admission and the identity record
commit together.

Capture the first confirmed terminal outcome for that identity in the
invocation transition transaction. The captured evidence is metadata owned by
the backfill item. A later generation and uncertain, missing, or pruned
evidence cannot supply a confirmed success for the original admission.

Use the execution-recovery observation model for job and item reads. Release
status and timeline show the newest retained jobs for that deployment with
separate routing and handler counts. A timeline verification event requires
saved success evidence for every selected receipt in that job.

## Consequences

Results expire with their backfill job. Receipt and attempt inspection links
follow their existing retention. Release association begins with jobs approved
under this schema. Admissions by an older scheduler that does not record an
execution identity appear as unknown.
