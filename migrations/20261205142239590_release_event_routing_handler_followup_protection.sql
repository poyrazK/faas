-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE release_event_routing_handler_retry_selections ADD COLUMN IF NOT EXISTS receipt_protection_until timestamptz;
ALTER TABLE release_event_routing_handler_retry_selection_items ADD COLUMN IF NOT EXISTS protected_outbox_id bigint;
CREATE INDEX IF NOT EXISTS release_event_routing_handler_followup_receipt_holds
    ON release_event_routing_handler_retry_selection_items (protected_outbox_id,accepted_at)
    WHERE protected_outbox_id IS NOT NULL AND state IN ('pending','waiting');

CREATE OR REPLACE FUNCTION event_receipt_retention_hold(p_account uuid, p_outbox bigint, p_accepted timestamptz, p_job_cutoff timestamptz, p_now timestamptz)
RETURNS text LANGUAGE sql STABLE AS $fn$
 SELECT CASE
 WHEN EXISTS (SELECT 1 FROM event_replay_jobs j WHERE j.account_id=p_account AND j.state='running'
  AND p_accepted>=j.from_at AND p_accepted<j.cutoff_at
  AND (p_accepted,p_outbox)>(j.cursor_at,j.cursor_outbox_id)) THEN 'backfill_running'
 WHEN EXISTS (SELECT 1 FROM event_replay_jobs j WHERE j.account_id=p_account AND j.state='completed_with_failures'
  AND j.completed_at>=p_job_cutoff AND EXISTS (SELECT 1 FROM event_replay_job_items i
   WHERE i.job_id=j.id AND i.outbox_id=p_outbox AND i.state='failed' AND i.retryable)) THEN 'backfill_retryable'
 WHEN EXISTS (SELECT 1 FROM event_recovery_items i JOIN event_recovery_jobs j ON j.id=i.job_id
  WHERE i.outbox_id=p_outbox AND i.state='pending' AND j.account_id=p_account
   AND j.selection->'protect_receipts'='true'::jsonb AND j.state IN ('running','paused') AND j.expires_at>p_now)
    OR EXISTS (
      SELECT 1 FROM release_event_routing_handler_retry_selection_items i
      JOIN release_event_routing_handler_retry_selections s ON s.id=i.selection_id
      WHERE i.protected_outbox_id=p_outbox AND i.accepted_at=p_accepted
        AND i.state IN ('pending','waiting') AND s.account_id=p_account
        AND s.receipt_protection_until>p_now
    ) THEN 'recovery_pending'
 ELSE '' END;
$fn$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE OR REPLACE FUNCTION event_receipt_retention_hold(p_account uuid, p_outbox bigint, p_accepted timestamptz, p_job_cutoff timestamptz, p_now timestamptz)
RETURNS text LANGUAGE sql STABLE AS $fn$
 SELECT CASE
 WHEN EXISTS (SELECT 1 FROM event_replay_jobs j WHERE j.account_id=p_account AND j.state='running'
  AND p_accepted>=j.from_at AND p_accepted<j.cutoff_at
  AND (p_accepted,p_outbox)>(j.cursor_at,j.cursor_outbox_id)) THEN 'backfill_running'
 WHEN EXISTS (SELECT 1 FROM event_replay_jobs j WHERE j.account_id=p_account AND j.state='completed_with_failures'
  AND j.completed_at>=p_job_cutoff AND EXISTS (SELECT 1 FROM event_replay_job_items i
   WHERE i.job_id=j.id AND i.outbox_id=p_outbox AND i.state='failed' AND i.retryable)) THEN 'backfill_retryable'
 WHEN EXISTS (SELECT 1 FROM event_recovery_items i JOIN event_recovery_jobs j ON j.id=i.job_id
  WHERE i.outbox_id=p_outbox AND i.state='pending' AND j.account_id=p_account
   AND j.selection->'protect_receipts'='true'::jsonb AND j.state IN ('running','paused') AND j.expires_at>p_now) THEN 'recovery_pending'
 ELSE '' END;
$fn$;

DROP INDEX release_event_routing_handler_followup_receipt_holds;
ALTER TABLE release_event_routing_handler_retry_selection_items DROP COLUMN protected_outbox_id;
ALTER TABLE release_event_routing_handler_retry_selections DROP COLUMN receipt_protection_until;
-- +goose StatementEnd
