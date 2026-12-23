# ADR-20261217085400 · Approved uploads from agent artifacts

Proposed 2026-12-17. Extends [hosted object storage](20261216183900-hosted-agent-storage.md)
and [private artifacts](20261214153100-agent-artifacts.md).

## Context

Sandbox reports can exceed the 3 KiB inline upload limit. Passing their
contents through the callback would also put file data in the transcript.
Artifacts already carry an immutable receipt and a thread owner.

## Decision

Advertise [artifact upload plans and requests](../agent-storage.md#upload-a-saved-artifact)
when both artifact access and hosted storage writes are enabled. Resolve
the ID through the invoking thread and require ownership. A temporary
handoff grant only allows the recipient to read the file.

Bind the artifact ID, size and SHA-256 to the reviewed destination.
Only an approved resume reads the bytes. Verify the bounded buffer and
recheck live ownership, expiry and bucket placement before consuming
the decision. Send that buffer through the existing conditional PUT.

## Consequences

Each approved dispatch buffers up to 8 MiB. A lower backend single PUT
limit still applies. A completed copy has its own retention and access
rules. A lost response requires inspection because replay cannot issue a
second PUT. Inline upload limits and existing review digests stay unchanged.
