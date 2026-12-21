# ADR-20261216183900 · Hosted object storage tools

Proposed 2026-12-16. Extends [infrastructure discovery](20261216171000-hosted-agent-infrastructure.md)
and [reviewed app changes](20261216093500-hosted-agent-app-changes.md).

## Context

Listing an app's resources does not convey permission to read bucket
contents. A download URL grants access to anyone who sees it. An owner
approving deletion by key could otherwise lose a later replacement.

## Decision

Gate [metadata, download links and mutations](../agent-storage.md) separately.
Require a personal agent key with the native scope and an explicit grant
for the logical bucket UUID. Reuse the native app route checks, listing,
version resolution, accounting, signed capabilities and deletion service.
Expose only logical selectors. Do not forward provider errors or caller
headers to the gateway.

Limit writes to private buckets. Bind each decision to the issuing key,
thread, app, bucket placement and exact upload digest or immutable data
version. Rebuild the plan before consuming the owner decision. Use a
conditional PUT for creation. Keep the PUT capability inside the API server.
For deletion derive a stable native deletion ID from the approved request.
After consumption allow only a receipt read.

## Consequences

Inbox recipients can see keys and any requested GET link. Operators can
keep links disabled while offering metadata and reviewed writes. Small
inline uploads fit the existing invocation envelope. A lost PUT response
requires inspection. Unversioned deletes, delete markers, overwrites and
bulk operations stay outside this interface. Deleting a latest data
version may make an older version current.
