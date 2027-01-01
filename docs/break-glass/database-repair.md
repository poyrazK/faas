# Break-glass database repair

Direct production database writes are an emergency recovery mechanism, not a
normal operator interface. Use this page only when a typed API/intent cannot
make progress and delaying action would increase customer harm.

## Entry conditions

1. Open an incident and record the affected resource IDs.
2. Use an individually attributable, time-limited database role. Never use a
   shared daemon credential.
3. Obtain a second operator's approval when one is reachable.
4. Confirm the latest backup/PITR point and capture the read-only before state.
5. Set a short statement and lock timeout. Change one identified resource in
   one transaction; never use an unbounded predicate.

## Reviewed recipes

These statements are templates. Replace every placeholder and re-run the
matching `SELECT` before committing.

```sql
BEGIN;
SET LOCAL statement_timeout = '5s';
SET LOCAL lock_timeout = '2s';

-- Reactivate one node only after transport health is independently proven.
UPDATE compute_nodes
   SET lifecycle = 'active'::compute_node_lifecycle
 WHERE id = '<verified-node-uuid>'
   AND lifecycle = 'unavailable'
RETURNING id, name, lifecycle;

COMMIT;
```

```sql
BEGIN;
SET LOCAL statement_timeout = '5s';
SET LOCAL lock_timeout = '2s';

-- Extend one preview while a typed preview-extension operation is absent.
UPDATE apps
   SET preview_expires_at = now() + interval '24 hours'
 WHERE id = '<verified-preview-app-uuid>'
   AND preview_of_slug <> ''
   AND preview_pr_state IN ('open', 'closed')
RETURNING id, slug, preview_expires_at;

COMMIT;
```

```sql
BEGIN;
SET LOCAL statement_timeout = '5s';
SET LOCAL lock_timeout = '2s';

-- Last resort after the migration watchdog and node intent both failed.
DELETE FROM instances
 WHERE id = '<verified-instance-uuid>'
   AND state = 'migrating'
RETURNING id, app_id, deployment_id, node_id, state;

COMMIT;
```

Migration-ledger repair requires verifying the exact migration file checksum
against the release artifact before recording it as applied:

```sql
BEGIN;
SET LOCAL statement_timeout = '5s';
INSERT INTO goose_db_version (version_id, is_applied)
VALUES (<verified-version>, true)
ON CONFLICT DO NOTHING;
COMMIT;
```

Emergency index rollback is similarly one named object only:

```sql
DROP INDEX CONCURRENTLY IF EXISTS events_wake_id_idx;
```

## Exit conditions

- Capture the returned row and the read-only after state in the incident.
- Verify customer recovery and controller convergence.
- Revoke the temporary role/session.
- File a follow-up typed operation for any recipe used. A repeated
  break-glass action is an operator-product bug.

### Raise the ordinary Commit receipt limit

If the platform storage budget allows an increase, bind the approved account
limit as the integer psql variable `approved_limit` (10,001 through 50,000).
Use an operator role with control-plane access. The account lock serializes the
change with new Commit admission.

```sql
BEGIN;
SET LOCAL statement_timeout = '5s';
SET LOCAL lock_timeout = '2s';
WITH account_to_update AS (
  SELECT id FROM public.accounts WHERE id = :'account_id'::uuid FOR UPDATE
)
INSERT INTO public.commit_receipt_limit_overrides (account_id, receipt_limit)
SELECT id, :'approved_limit'::integer FROM account_to_update
ON CONFLICT (account_id) DO UPDATE SET receipt_limit = EXCLUDED.receipt_limit
WHERE commit_receipt_limit_overrides.receipt_limit < EXCLUDED.receipt_limit;
COMMIT;
```

### Raise the Postgres Changes receipt limits

Set both approved limits under the same account lock used by admission. Retain
the existing limits in any dimension without a newly approved increase.

```sql
BEGIN;
SET LOCAL statement_timeout = '5s';
SET LOCAL lock_timeout = '2s';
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

### Clear an abandoned post-quantum seal-domain probe

Use this only when a move of seal domain `<d>` to a post-quantum key was
abandoned after readers published the `<d>-pq` probe, and no writer was ever
switched to that recipient (runbook: seal-domain-key-escrow). Until the row is
gone, verify refuses every new post-quantum key for the domain, because only
the abandoned key can move that probe. Never run it while any writer seals to
the recipient in that row: values sealed to it would be stranded.

Read the row first and bind the recipient it shows, together with the domain,
as the psql variables `pq_domain` (`<d>-pq`) and `abandoned_recipient`. The
recipient predicate makes the delete a no-op if the probe has moved since.

```sql
BEGIN;
SET LOCAL statement_timeout = '5s';
SET LOCAL lock_timeout = '2s';
DELETE FROM seal_domain_probe
 WHERE domain = :'pq_domain'
   AND domain LIKE '%-pq'
   AND recipient = :'abandoned_recipient'
RETURNING domain, recipient, updated_at;
COMMIT;
```

Then publish the new key's probe with `seal-domain verify --publish`.
