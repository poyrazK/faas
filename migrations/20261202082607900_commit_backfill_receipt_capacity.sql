-- adr: 430
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
-- The migrator's statement timeout covers the entire DO, including its
-- commits. Bound lock waits in each batch and let the caller cancel the scan.
SET statement_timeout = 0;

-- New writes are already classified by the trigger. Retry an interrupted
-- backfill from the same predicate without counting classified rows twice.
-- +goose StatementBegin
DO $$
DECLARE
 cursor_id uuid;
 upper_id uuid;
BEGIN
 LOOP
  SET LOCAL lock_timeout = '5s';
  WITH changed AS (
   UPDATE commit_receipts SET counts_toward_commit_limit=true
   WHERE id IN (SELECT id FROM commit_receipts WHERE counts_toward_commit_limit IS NULL
    AND (cursor_id IS NULL OR id>cursor_id) ORDER BY id LIMIT 1000)
   AND counts_toward_commit_limit IS NULL
   RETURNING id
  ) SELECT max(id::text)::uuid INTO upper_id FROM changed;
  IF upper_id IS NULL THEN
   EXIT WHEN NOT EXISTS (SELECT 1 FROM commit_receipts WHERE counts_toward_commit_limit IS NULL
    AND (cursor_id IS NULL OR id>cursor_id));
  ELSE
   cursor_id := upper_id;
  END IF;
  COMMIT;
 END LOOP;
END;
$$;
-- +goose StatementEnd

RESET statement_timeout;

-- +goose Down
SELECT 1;
