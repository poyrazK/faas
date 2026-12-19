# ADR-20261217094200 · Import private bucket objects into agent sandboxes

Proposed 2026-12-17. Extends [hosted object storage](20261216183900-hosted-agent-storage.md)
and [private artifacts](20261214153100-agent-artifacts.md).

## Decision

Offer `gregale_import_object` when storage reads and artifact transfers
are available. The invoking personal agent key needs a live read grant on
the private bucket. The destination must be a workspace file in a live
exec session of the invoking thread.

Read the selected object through the native signed GET and compare its
ETag and size with the observed metadata. Reserve a cleanup record before
reading and stage at most 8 MiB. Admit the existing artifact import action
under the account lock after staging, with the original call ID bound to
the source selector and destination. At dispatch, the worker checks the
thread and reservation and writes the checksum-verified file.

## Rollout and lifecycle

Deploy the agentd authorization query before the API host advertises the
tool. The worker uses the existing artifact import protocol. The staging
file can be used for up to 15 minutes and is eligible for cleanup five
minutes after the action finishes. A completed workspace copy follows
the sandbox's lifecycle.
