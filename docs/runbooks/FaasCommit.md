# Gregale Commit delivery recovery

These alerts cover the qualification-gated PostgreSQL outbox relay. They do not
establish customer production qualification. Delivery remains at least once.

## Symptom

Commit alerts report overdue pending work, blocked events, an unhealthy source
relay, stale or incomplete source observations, or an unavailable platform
observation query. Unknown counts require recovery of observation access before
backlog totals can be trusted.

## Check

```sh
gregale commit doctor <source-id>
gregale commit info <source-id>
gregale commit blocked <source-id>
gregale commit inspect <source-id> <event-id>
gregale commit wait <source-id> <event-id> --until accepted --timeout 2m
```

`doctor` exits 1 for a failed or unknown check. With `--file /private/database-url`,
it additionally checks TLS connectivity, schema, binding and relay-role grants
from the machine running the CLI. The file is never uploaded or printed. These
local checks do not prove scheduler network access. Provision the matching CA
through `PGSSLROOTCERT`. The doctor never installs DDL or claims events.

A missing receipt means Gregale acceptance has not been established; it does
not mean that the business transaction rolled back. A blocked snapshot proves
that the relay previously observed a committed row, not that it remains blocked
now. Retained acceptance and completion facts take precedence over snapshots.
Wait timeout or interruption does not cancel work.

## Recover

- **FaasCommitReceiptUsageReconciliationStalled:** check scheduler health,
  platform PostgreSQL access, and the initialized-shard and reconciliation-current
  gauges. Check `schedd_commit_receipt_reconciliation_failures_total` for failed
  attempts and inspect `retry_at` and scan progress in `commit_receipt_usage`;
  failed batches retry after a minute. Preserve receipt rows and partial scan state.
- **FaasCommitReceiptStorageGrowing:** inspect receipt count and payload JSON
  text bytes using the Commit storage queries. Check acceptance rate and database
  capacity. Receipt identities must remain available for accepted-event retries.
- **FaasCommitBacklogOverdue:** a fresh known observation contains a pending row
  inserted more than fifteen minutes ago, sustained for five minutes. Check
  destination readiness and Operations capacity before requesting replay. The
  age uses row insertion time, not transaction commit time.
- **FaasCommitBlockedEvents:** inspect the bounded event snapshot and its reason
  codes. Correct only an unaccepted row, then run `gregale commit replay
  <source-id> <event-id>`. Preserve the ID. Do not clear accepted identities.
- **FaasCommitSourceObservationUnknown:** a source is unconfigured, unreachable,
  or its last complete observation is stale. The freshness window is five minutes,
  plus the configured poll interval for Postgres row-change sources. Verify both Commit flags,
  scheduler age identities, approved hostnames/CIDRs, PostgreSQL CA, schema and
  owner binding. Credential rotation and resume intentionally invalidate earlier
  health until a fresh pass. Unknown backlog counts do not mean zero events.
- **FaasCommitRelaySourceFailure:** follow the source's bounded relay health code.
  For `receipt_capacity`, check the ordinary Commit receipt budget for the
  account using the procedure below. Preserve pending rows for automatic retry.
  Recover credentials, database access, schema, binding, replay or cleanup as
  appropriate. A scheduled retry can keep the failure visible for one source
  lease window after the retry becomes due. Preserve pending and blocked rows
  throughout recovery.
- **FaasCommitObservationUnavailable:** the platform health-ledger query failed.
  Check platform PostgreSQL and scheduler metrics before trusting backlog totals.
  Existing daemon-down alerts cover missing scrapes; this alert covers successful
  scrapes whose observation query failed.

### Restore admission at the receipt limit

Confirm the affected account from the source ID. Query current ordinary Commit
receipt usage in the control-plane PostgreSQL database with the account UUID
bound as the psql variable `account_id`.

```sql
SELECT count(r.id) AS retained_receipts, coalesce(o.receipt_limit, 10000) AS receipt_limit
FROM public.accounts a
LEFT JOIN public.commit_receipt_limit_overrides o ON o.account_id = a.id
LEFT JOIN public.commit_sources s ON s.account_id = a.id AND s.queue_name IS NULL
LEFT JOIN public.commit_receipts r ON r.account_id = a.id AND r.source_id = s.id
WHERE a.id = :'account_id'::uuid
GROUP BY o.receipt_limit;
```

If the platform storage budget allows an increase, bind the approved account
limit as the integer psql variable `approved_limit` (10,001 through 50,000).
Use an operator role with control-plane access. The account lock serializes the
change with new Commit admission.

```sql
BEGIN;
WITH account_to_update AS (
  SELECT id FROM public.accounts WHERE id = :'account_id'::uuid FOR UPDATE
)
INSERT INTO public.commit_receipt_limit_overrides (account_id, receipt_limit)
SELECT id, :'approved_limit'::integer FROM account_to_update
ON CONFLICT (account_id) DO UPDATE SET receipt_limit = EXCLUDED.receipt_limit
WHERE commit_receipt_limit_overrides.receipt_limit < EXCLUDED.receipt_limit;
COMMIT;
```

Verify that a fresh source poll clears `receipt_capacity`, a pending event
gets a receipt, and an already accepted event still returns its original
receipt. At the maximum limit, use the source backlog to preserve pending
events and review the pilot's storage budget with the service owner.

### Restore Postgres Changes admission at its receipt limit

Changes accounts have a separate receipt count and UTF-8 JSON payload budget.
Read the two dimensions before setting an approved override. The default caps
are 1,000,000 receipts and 1 GiB. The database limits overrides to 5,000,000
receipts and 10 GiB per account.

```sql
SELECT coalesce(u.receipt_count,0) AS retained_receipts,
       coalesce(u.payload_bytes,0) AS retained_payload_bytes,
       coalesce(o.receipt_limit,1000000) AS receipt_limit,
       coalesce(o.payload_bytes_limit,1073741824) AS payload_bytes_limit
FROM public.accounts a
LEFT JOIN public.commit_changes_receipt_usage u ON u.account_id=a.id
LEFT JOIN public.commit_changes_receipt_limit_overrides o ON o.account_id=a.id
WHERE a.id=:'account_id'::uuid;
```

Set both approved limits under the same account lock used by admission. Retain
the existing limits in any dimension without a newly approved increase.

```sql
BEGIN;
WITH account_to_update AS (
  SELECT id FROM public.accounts WHERE id=:'account_id'::uuid FOR UPDATE
)
INSERT INTO public.commit_changes_receipt_limit_overrides AS previous
       (account_id,receipt_limit,payload_bytes_limit)
SELECT id,:'approved_receipt_limit'::bigint,:'approved_payload_bytes_limit'::bigint
FROM account_to_update
ON CONFLICT (account_id) DO UPDATE
SET receipt_limit=greatest(previous.receipt_limit,excluded.receipt_limit),
    payload_bytes_limit=greatest(previous.payload_bytes_limit,excluded.payload_bytes_limit);
COMMIT;
```

Verify a fresh poll accepts a pending change and an existing event returns its
original receipt. Keep pending events in the outbox if approval or platform
capacity is still outstanding.

### Realtime polling upgrade required

A relay status of `realtime_polling_upgrade_required` means that the customer
Realtime outbox lacks one or more of its polling indexes. Delivery continues
and cleanup runs with a short budget. Apply the
[Realtime polling index upgrade](../../pkg/commit/realtime_polling_upgrade.sql)
as the database owner and verify that a fresh poll reports current health.

### Relay metrics and retention

The scheduler exposes aggregate source gauges without customer IDs or payloads.
Each scheduler reads the same ledger; use `max`, not `sum`, across schedulers.
Fresh known source totals are partial when `unknown_sources` is nonzero. Paused
and deleted sources are excluded. A failed snapshot emits only success=0,
rather than retaining misleading backlog gauges. Receipt identities are not
pruned by source-row cleanup. Production receipt-storage qualification remains
required.
