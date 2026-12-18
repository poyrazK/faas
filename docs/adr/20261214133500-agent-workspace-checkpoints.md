# ADR-20261214133500 · Workspace checkpoints for hosted agents

Proposed on 2026-12-14. Extends ADR-20261207200000 and ADR-20261027090013.

## Context

A hosted agent may spend several calls preparing a repository or building
dependencies in `/workspace`. It needs to resume in a later turn and to
test independent edits against a common baseline.

## Decision

1. Queue `checkpoint` as a `workspace_checkpoint` exec action. The session
   runs it in sequence with writes. The action UUID and session ID determine
   the archive ID through the existing workspace capture protocol. Store
   this binding in the action arguments before dispatch. The VM manager
   archives `.` through the existing reservation, upload and acknowledgment
   steps. Report success only after the matching reservation is recorded.
2. List or read a checkpoint by joining a successfully completed action
   to its exact archive and source session. Match account, endpoint and
   thread. The calling grant must still be valid. The runtime can retire an
   earlier callback between turns without losing saved work. Exclude
   expired, deleting and protected archives. Recheck ownership inside the
   admission transaction. The list uses a scoped cursor ordered by creation
   time and ID, with one extra row to detect another page.
3. `restore` and `fork` both create a fresh ephemeral exec session and
   unpack the archive before the first file listing. Restore uses normal
   open options. Fork reuses the source boot selector, RAM and network
   mode. The control plane applies current policy and capacity checks on
   every admission. Neither operation accepts credentials. A retry with
   the same tool call ID uses the existing action or session.
4. The first listing carries the requested operation and checkpoint ID
   back to the caller. A distinct fork call creates one copy. There is no
   multi-session transaction or mutation of a running workspace.

## Operational consequences

Apply both action constraint migrations first. Roll out the VM manager
and agent worker support before exposing the new agent API. The existing
persisted workspace service must be enabled. The storage sweeper continues
to manage retention. The source action and session records provide
provenance and must remain available while checkpoints are discoverable.

A capture is a file archive. Concurrent background writes can affect its
contents. Templates and image references may resolve to newer builds.
Running processes, VM state and brokered credentials are excluded. Files
containing application secrets have the same lifetime as the archive.
