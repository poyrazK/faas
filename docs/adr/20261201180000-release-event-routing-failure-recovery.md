# Recover captured subscribers after a confirmed pre-enqueue failure

A restored routing incident can recover an eligible captured recipient when
its first-generation terminal routing checkpoint agrees with original
attempt history. Require an ordinary matching subscription, a settled
receipt, unambiguous history, and no recorded enqueue or invocation evidence.
Accept the known enqueue, target lookup and target availability failure
codes. The original failure must precede restoration.

Keep the captured subscription at its original receipt position. Attach its
next generation to the approved backfill and pin the original failure
history entry on the job item. Keep the release route, receipt and execution
checks on the existing backfill path. Before enqueue, recheck the pinned
failure and absence of invocation evidence under the receipt lock. The
database requires the extra proof in the same transaction as admission.

Display the original failure code and time in the recovery preview. Missing
evidence contributes to unverified coverage. Incident impact continues to
use the original result after the recovery handler completes.
