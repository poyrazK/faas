# ADR-20261216175400 · Hosted managed PostgreSQL tools

Proposed 2026-12-16. Extends [infrastructure discovery](20261216171000-hosted-agent-infrastructure.md)
and [reviewed app changes](20261216093500-hosted-agent-app-changes.md).

## Context

A hosted agent can discover resources but needs a separate grant for
customer data. A schema change also needs an owner decision tied to the
specific database and to the deployment that will receive its credential.

## Decision

Gate the [five database reads and two migration tools](../agent-postgres.md)
separately under hosted observability. Require a personal agent key,
an authorized app and a current default-scope managed database binding.
Intersect the app inventory with the customer's database namespace.
Resolve the binding again after reading. Keep metadata privileges separate
from `data:read`. Delegate schema and SQL to the native managed provider,
including its read-only login, transaction and hash-only audit of SQL.
Limit inbox pages and discard raw error and session output.

The initial migration is a typed nullable column addition. Build the script
from validated identifiers and fixed built-in types. Bind the approval
to the key, account, thread, app, database, binding generation, deployment,
complete sorted public catalog and generated script. Only the owner can
approve. Rebuild the plan before consuming the decision. Use the existing
interactive schema-run admission, migration credential and guest-side
script digest check. Attach through the platform gateway with the original
authorization and one-time attach token. Repeat the review check before
sending the script to the attached task.

## Consequences

Customer rows are visible to the selected inbox. Agents should use minimal
projections. Changes in unrelated public schema objects can invalidate a
plan. The catalog comparison is a preflight check and cannot lock out
concurrent DDL. Short lock and statement timeouts bound the operation.
After consumption there is no automated retry. An interrupted connection
can leave an unknown result that requires reconciliation. No new state
tables, credential storage or general-purpose SQL writer are introduced.
