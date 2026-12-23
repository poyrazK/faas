# ADR-20261216063414 · Hosted agent incident response

Proposed 2026-12-16. Extends ADR-20261215203446 and the checked rollback
workflow in ADR-601.

## Context

The inbox that received a deployment event needs enough evidence to
distinguish a failed build from a production regression. A hosted agent
may also wait for a person to review a specific operation.

## Decision

Expose [bounded evidence and checked recovery](../agent-incident-response.md)
under separate, opt-in server switches. Resolve the inbox and target on
every call. Reuse the native route authorization, health assessment, log
filters, metrics ranges, trace selection and release history. Limit workload
credentials to summaries for their production app. Omit raw provider
responses, arbitrary log fields and secrets from diagnostics.

Only personal account agent credentials may request a production rollback.
Use the existing production review page and one-use approval store. Bind
the account, key, organization, callback generation, app and exact release
pair to a domain-separated digest. A proposal replay cannot execute. An
explicit resume after approval must pass a second preflight. The checked
rollback worker keeps its native readiness and traffic safeguards. The
approval UUID identifies the durable rollback attempt. A crash after
consumption can leave an unknown outcome. Never automatically start a
second operation. Release verification reports passive serving evidence
separately from application response validation.

For [OAuth MCP actions](../agent-mcp-actions.md), publish the subscription
receipt before registering delivery. An optional timestamp on the existing
row records registration, a short lease and completion. Replicas claim
terminal rows with row locks and skip rows held by peers. Use a stable
inbox message ID across delivery retries. Recheck the sealed thread and
publish only the action ID, request digest and outcome. Event delivery
cannot dispatch a provider request.

## Consequences

Polling works for existing callback grants and for recovery from dropped
events. A revoked or expired thread cannot receive a result. Older hosts
ignore the new nullable column. Apply the expansion before deploying new
readers. Disable the recovery switch to stop new agent rollback requests
and resumes. Already admitted operations stay with the normal worker.
