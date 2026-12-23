# ADR-20261215193000 · Read-only MCP connections for hosted agents

Proposed 2026-12-15. Extends ADR-424, ADR-20261030125501 and
ADR-20261115180000.

## Context

Hosted function agents need to discover and invoke external tools under
an app's authority. A public RAP manifest cannot contain account-specific
tools. The existing Run service already binds an immutable definition to
an inbox and records a durable admission and completion for each call.

## Decision

Expose three RAP operations for [MCP connections](../agent-mcp-connections.md).
Recognize a generated task only when its canonical digest matches the
adapter, reviewed names, fixed path, integration and inbox delegation.
Keep the v1 source and its generation rules stable across releases.
Future adapters require separate recognition for existing versions.

Use the managed Runs integration and sealed credential. A binding is
account-wide for Runs. This adapter constrains what the hosted thread can
request through the connection. Operators must restrict the provider
credential independently and trust the provider with that credential.
Each remote operation uses a fresh, bounded Run and checks current server
capabilities and annotations. Decline unreviewed and mutable operations.
Human answers do not authorize writes.

Outboundd derives only the fixed MCP routing headers from the JSON
request. The client declaration selects wire formatting and grants no
permissions. Outboundd checks the live Run lease and integration binding,
limits response size and rejects stateful replies and literal credential
echoes. Encoded disclosures by a malicious provider remain possible.
RAP requests cannot supply HTTP headers, a host or a callback destination
for the remote server.

## Release and rollback

Upgrade outboundd before apid and the CLI. Before publishing
connections, verify the MCP group on each intended host and use a private
read-only fixture to check a successful call, a denied name, revoked
integration access, receipt replay and inbox isolation. Existing workers
can still process ordinary tasks. During rollback retire affected tasks,
drain admitted Runs and disable the dedicated Runs binding before removing
MCP header support. No schema migration is required.
