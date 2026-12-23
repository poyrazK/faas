# ADR-20261217111000 · Import batches of private bucket objects

Proposed 2026-12-17. Extends [private object imports](20261217094200-hosted-agent-object-imports.md).

## Decision

Offer a batch submission and a status tool on hosts that support object
imports. A batch selects up to four objects from one private bucket and
shares an 8 MiB budget. Authorize the existing bucket read grant and the
same thread's sandbox. Reject destinations that name the same file or
overlap as a file and directory.

Reserve the batch before fetching bytes and bind the call ID to the
full request. Stage eligible files under the existing cleanup mechanism.
Commit the receipt and queued sandbox actions together. The worker uses
the existing artifact import protocol and the batch status tool reports
each member's verified result. Replaying a submission reads the original
receipt. An interrupted staging reservation can expire without writing
to the sandbox.

## Rollout

Apply the additive migration before deploying the API host. The batch
receipt is retained for 24 hours. Individual staging files use the
existing object import cleanup and retention rules.
