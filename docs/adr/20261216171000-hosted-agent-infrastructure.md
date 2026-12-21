# ADR-20261216171000 · Hosted infrastructure discovery and cost planning

Proposed 2026-12-16. Extends [reviewed app changes](20261216093500-hosted-agent-app-changes.md).

## Context

Hosted agents need to locate resources and check a proposal against their
own budget. Recorded app usage, standing compute estimates and an agent
key's budget answer different questions. An inbox grant alone does not
authorize any of those reads.

## Decision

Gate [infrastructure and costs](../agent-infrastructure.md) independently
under hosted observability. Require an account-level agent credential,
recheck endpoint and app authorization, and intersect native visibility
with the inbox account and organization. Return bounded metadata. Use the
native app inspection handlers for resources and usage. Require usage
permission for app costs and withhold account totals. Limit budget reads
to the calling key and its organization.

Use the same scaling policy builder, validation and standing cost
calculation as the native update path. Compare the positive increase to
remaining budget in millicents. Include an available estimate with a
scaling plan. Keep the estimate outside the approved intent so a change
in measured spend cannot change the identity of the desired operation.

## Consequences

These reads require no new storage or migrations. A page can change between
calls. App usage can be partial and a monthly standing estimate excludes
traffic. No estimate reserves funds or grants permission to write. The
existing approval flow and native budget checks still govern application.
