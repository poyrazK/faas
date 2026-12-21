# ADR-20261217102300 · Export hosted PostgreSQL queries to private artifacts

Proposed 2026-12-17. Extends [hosted PostgreSQL](20261216175400-hosted-agent-postgres.md)
and [private agent artifacts](20261214153100-agent-artifacts.md).

## Decision

Offer [CSV exports](../agent-postgres.md#export-a-query-to-csv) when an
operator enables PostgreSQL exports and the host supports agent artifacts.
Require the live personal key's existing data scope and an authorized
ready binding on the app that owns the inbox. Reuse the native read-only
query limits and check the binding again before storing the result.

Reserve an artifact and index the callback call ID before running the
query. Commit the receipt once the CSV is stored and the inbox route
is still authorized. A retry of a completed call reads the same receipt.
Pending files participate in the artifact quota and have a short
expiry so cleanup can recover interrupted exports.

## Rollout

Apply the additive migration before enabling the tool. The artifact view
keeps the same columns, and saved sandbox files remain readable during
upgrades. Published CSV files use ordinary artifact ownership, download,
sandbox import and retention.
