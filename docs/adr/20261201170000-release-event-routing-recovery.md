# Recover confirmed delivery misses after routing restoration

An operator reviews the exact retained receipts and approves a backfill after
the routing watcher records restoration. Require the publisher release and
the exact tested subscriber deployment to still serve production. Recheck
the rehearsed graph and require a single current route that matches each
selected event and a tested subscription declaration.

For recovery, require a settled, app-stamped receipt whose acceptance
snapshot omitted the tested recipient. Exclude receipts with an existing
backfill to the subscriber app. Recheck the selected receipts in the approval
transaction and deduplicate repeated approvals by incident, subscription,
and receipt IDs. Preview uses the existing bounded incident scan and reports
partial coverage.

Recheck production routing under the account's routing revision lock when
the backfill worker admits each invocation. Pin the invocation to the tested
subscriber deployment. The database requires the admission check in the
same transaction that marks an item as enqueued. A worker encountering drift
uses the existing delivery retry policy. Link the backfill to the publisher's
release timeline and use the existing execution ledger for handler outcomes.
