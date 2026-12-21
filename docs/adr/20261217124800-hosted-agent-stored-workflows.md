# ADR-20261217124800 · Diagnose and resume stored workflows from agent inboxes

Proposed 2026-12-17. Extends [owner-reviewed hosted changes](20261216093500-hosted-agent-app-changes.md)
with stored workflow diagnostics and one-run recovery.

## Decision

A personal agent key may inspect the production stored workflows of
its callback inbox app. Run history is limited to account-owned runs
pinned to a retained default deployment. Project-limited keys and
shared organization inboxes use their existing native paths.

Reuse native workflow diagnostics and continuation admission. Bind a
review to the app, key, callback, run identity, captured definition,
deployment, resume count, run revision and exact reopened and preserved
step sets. The owner's dashboard displays the reviewed step lists and
checks the fingerprint again before approving. The native admission
transaction rechecks the pinned run and step sets under lock, then
consumes the approval in the same commit that records the continuation.
A consumed approval can retrieve only its own continuation receipt.

## Rollout

Enable `FAAS_AGENT_STORED_WORKFLOWS=1` with hosted observability to
expose inspection first. Enable `FAAS_AGENT_WORKFLOW_RESUME=1` when
owner review and the workflow dispatcher are ready. Existing native
workflow APIs continue to serve tenant, legacy and staging runs.
