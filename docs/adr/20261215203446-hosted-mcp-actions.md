# ADR-20261215203446 · Human approval for OAuth MCP actions

Proposed 2026-12-15. Extends ADR-20261215193000.

## Context

A general Runs binding authorizes other eligible Runs on the account.
Putting a write-capable token there would let another Run skip an
inbox-level approval. A human input response is also visible to the agent
and provides no authority to dispatch.

## Decision

Reuse the private tool executor's guided OAuth connections, account-domain
sealing, refresh leases, bounded worker count and public HTTPS transport.
The resource is the exact MCP endpoint. Owners bind one usable connection
to an enabled inbox of the same personal app and a fixed set of tool names.
The RAP manifest exposes four [operations](../agent-mcp-actions.md).
All OAuth calls require a decision. The provider's annotations cannot
reduce that requirement.

Store the reviewed action in an account-sealed envelope. Bind its digest
to the connection, provider, scopes, catalog definition, arguments, call,
inbox, thread, original callback times and expiry. A fresh dashboard
session and per-request CSRF proof authorize a decision. A conditional
database update commits a single claim before provider access. Recheck the
original thread, current credential and catalog. An uncertain outcome
never releases the claim. The thread polls for a bounded redacted receipt.
Audit metadata excludes arguments and bearer credentials.

## Consequences

The database enforces one local dispatch claim. Provider-side effects
can still be ambiguous after network loss. The provider must be trusted
with its credentials. Rotation keeps the binding stable. Reconnection and
permission changes require a new connection and delegation. Independently
granted callers retain their own authority.

## Rollout

Apply the additive migration first. Upgrade apid replicas with the new
switch off. Verify the account seal domain and the private invocation
switch, enable hosted OAuth actions and check the `mcp-oauth` inventory.
Exercise denial, concurrent approvals, thread closure and credential
revocation with a test provider before rollout. Disable the switch and
drain in-flight calls before rollback. Keep the journal for reconciliation.
