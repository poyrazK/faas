# ADR-20261213215500 · Signed webhook subscriptions for hosted agent threads

- Proposed on 2026-12-14
- Extends [platform tools](20261030125501-stateless-agents-on-functions.md#4-platform-tools) and [web monitors](20261027090018-agent-web-capabilities.md#5-web-monitors)

## Decision

Use the existing RAP toolset and the agent inbox. A stateless agent creates
a thread-owned webhook and subscribes to an exact event type. Web Watch
also requires the watch ID. A custom sender provides a small signed JSON
event. Each matching event becomes a RAP `subscription_event` for the
original tool call. Subscription management requires both a valid callback
and an app credential. Tool discovery depends on the PostgreSQL store.

The operator retrieves a per-webhook HMAC key through the existing
callback-issuer authorization chain. Derive it with a distinct domain from
the callback signer so all replicas agree. The URL is a public identifier.
No signing key is stored in PostgreSQL or in the agent conversation. Binding
key rotation requires sender reconfiguration. Re-check the agent capability,
owner, issuer revision, revocation and expiry at delivery. A new callback
for a reopened thread cannot manage a previous incarnation's subscriptions.

## Persistence and delivery

Three additive tables hold hooks, subscriptions and recent receipts. They
are operational data and are excluded from environment clones. Lock one
endpoint during registration, cancellation or receipt reservation. Every
sender retries ambiguous failures using the same event ID. Reserve a
matching event before publishing. Derive the inbox idempotency key from
the original subscription and event IDs. Mark the receipt delivered after
confirmation. A retry after a lost response uses the same inbox key even
when the first delivery reached the inbox before apid stopped.

Filtering happens at reservation. A cancelled subscription can still have
a delivery in flight. A retry never transfers a reserved event to a new
subscription. Reject a reused ID with changed content. The existing callback
maintenance loop removes old receipts and expired hooks in bounded batches.
The sender retains responsibility for retrying unconfirmed posts.

## Rollout

Apply the expand migration before upgrading apid. Older replicas ignore
the tables and do not serve the new tools. Wait for all replicas to upgrade
before configuring senders. A rollback stops ingress while retaining rows.
No changes to the Web Watch signature, realtime payload limits, agent
capability gate or charging model are required.

See [the usage guide](../agent-event-subscriptions.md) for the wire format,
limits, delivery status and key setup.
