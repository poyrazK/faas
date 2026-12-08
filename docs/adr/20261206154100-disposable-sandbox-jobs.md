# ADR 20261206154100 — Disposable sandbox jobs

## Context

Sandbox sessions already run commands, import connected GitHub source, and
persist workspace directories. A client that chains those calls must stay
connected or reconstruct its own progress and teardown.

## Decision

Apid admits one ephemeral sandbox and its job in the same database transaction
under the account's admission lock. The job owns the session, references it by
ID, and uses the existing queue, plan, egress, and snapshot limits. The same
account and idempotency key recover the job for the same request.

A control-plane worker claims a bounded step with a database lease. It records
the checkout's exact commit, command handle, retained stdout and stderr, and
optional workspace snapshot receipt. It checkpoints before dispatching a
command or writing an archive. A worker that reclaims an uncertain dispatch or
archive records a failure and closes the sandbox. Polling a known command
handle can continue after a restart. Cancellation requests teardown, and a
terminal job result is published after the session ends.

The job record follows the account's workspace snapshot retention period.
The sandbox owns command execution. The existing snapshot download endpoint
serves saved results after the session ends. CLI and MCP clients can retrieve
progress, logs, and a short-lived download link by the job ID.

## Local source snapshots

A job can start from an account-owned workspace snapshot. The CLI can upload
a local source archive directly under the existing snapshot quota and retention.
A direct upload reserves its compressed size and expected SHA-256 under the
account lock. Apid validates the complete archive before it publishes the
snapshot. A repeated upload of the same compressed bytes can reuse the
account's ready snapshot.

The job receipt records the snapshot ID and checksum. Existing sandbox boot
logic restores the source to `/workspace` before the job runs. Reruns use the
same snapshot ID while it is retained. Git working-tree uploads package
tracked files at their current local contents and unignored new files.
