# ADR-20261216093500 · Reviewed app changes from hosted agents

Proposed 2026-12-16. Extends [hosted agent incident response](20261216063414-hosted-agent-incident-response.md).

## Context

An agent responding to an incident may need a staged deployment, a capacity
change or a runtime setting. The inbox grants delivery access. Production
changes also require an authorized key and a fresh decision by the owner.

## Decision

Publish [six typed tools](../agent-app-changes.md) behind explicit server
configuration. Limit the first release to standalone personal apps. The
environment pair also requires an operator list of public keys and the
environment write scope. Do not accept arbitrary request paths, headers,
opaque deployment overrides or credentials.

Build the native request on the server. A plan fingerprints its expected
state, arguments and summary. Bind the request to the key, organization,
app, endpoint, callback generation, thread, operation and plan using the
existing one-use production approval store. The normal owner review page
shows the exact change. Separate proposal replay from execution. An explicit
resume checks authorization and reconstructs the plan before consumption.

Use the existing reviewed deployment admission for zero-traffic candidates,
the conditional settings patch for scaling and the atomic environment batch
for public configuration. Each keeps its native transactional preconditions.
Only fixed handlers receive synthetic requests with authenticated context.
No caller query string, headers or arbitrary JSON are forwarded.

## Consequences

The approval store and native handlers do not share a transaction. After
consumption the tool can only recover deployment and environment receipts
or compare the current scaling bounds. A lost result may remain unknown.
Callers must reconcile uncertain outcomes before taking a new action.
The tools never promote traffic or return stored environment values.
Proposed public values appear in the approval reason. Enabling a key opts
that name into this disclosure across the server.
