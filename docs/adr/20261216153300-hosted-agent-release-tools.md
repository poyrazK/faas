# ADR-20261216153300 · Hosted release inspection and promotion

Proposed 2026-12-16. Extends [reviewed app changes](20261216093500-hosted-agent-app-changes.md).

## Context

Hosted agents can stage an image at zero traffic. They need to distinguish
build status, the application's response, acceptance of a traffic change
and current serving health. Each fact can change independently.

## Decision

Expose [six release tools](../agent-release-tools.md) behind
`FAAS_AGENT_RELEASES` on servers already offering reviewed app changes.
Reuse their account, key, callback and app authorization. List only bounded
production metadata. Require a separate one-use owner decision for a GET
to an exact deployment because it can wake an internal application. Return
the application status without the response body. Never repeat a consumed
check to recover a lost response.

Require a fresh release review for promotion. Bind the approval to the
candidate, sole predecessor or explicit absence of one, configuration
and fixed 100% traffic change.
Rebuild the plan before consuming the decision. Use the native reviewed
traffic PATCH and its transactional guards and receipt. Do not accept
overrides, arbitrary traffic weights, policy waivers or caller headers.
The existing release gates remain authoritative at the write.

## Consequences

A traffic split and a managed rollout require their existing release
workflows. Probe approval
and promotion approval are independent. A passing optional GET is never
a substitute for required release evidence. An accepted receipt is
historical and can remain valid after a rollback. A consumed attempt can
remain unknown if dispatch failed before the receipt was recorded.
