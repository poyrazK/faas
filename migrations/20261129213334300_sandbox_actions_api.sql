-- filename: 20261129213334300_sandbox_actions_api.sql
-- migration-compat: expand

-- +goose Up
-- The dropped NOT NULLs and the new column lock sandbox_actions briefly;
-- the new CHECKs are NOT VALID, so the lock never scans the table. The
-- next migrations build the idempotency index, validate the CHECKs and
-- drop the old kind CHECK.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261128180713 §3: browser actions gain the kinds select, hover,
-- wait, upload, tab_open, tab_switch and tab_close, and an action may come
-- from the HTTP API rather than a gregale_browser tool call. An API action
-- has no thread (endpoint, thread, tool call and issue time are NULL) and
-- is deduplicated by its Idempotency-Key; its unique index is built
-- concurrently by the next migration.
ALTER TABLE sandbox_actions
    ALTER COLUMN endpoint_id DROP NOT NULL,
    ALTER COLUMN thread_id DROP NOT NULL,
    ALTER COLUMN tool_call_id DROP NOT NULL,
    ALTER COLUMN issued_at DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS idempotency_key text;
DO $actions$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_kind_v2_check') THEN
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_kind_v2_check
      CHECK (kind IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot',
                      'select', 'hover', 'wait', 'upload', 'tab_open', 'tab_switch', 'tab_close')) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_actions'::regclass AND conname = 'sandbox_actions_origin_check') THEN
    -- Either a tool call's thread, whole, or an API action's key.
    ALTER TABLE sandbox_actions ADD CONSTRAINT sandbox_actions_origin_check
      CHECK ((endpoint_id IS NOT NULL AND thread_id IS NOT NULL AND tool_call_id IS NOT NULL AND issued_at IS NOT NULL AND idempotency_key IS NULL)
          OR (endpoint_id IS NULL AND thread_id IS NULL AND tool_call_id IS NULL AND issued_at IS NULL
              AND idempotency_key IS NOT NULL AND char_length(idempotency_key) BETWEEN 1 AND 255)) NOT VALID;
  END IF;
END
$actions$;
COMMENT ON COLUMN sandbox_actions.idempotency_key IS
    'ADR-20261128180713 §3: an HTTP API action''s Idempotency-Key, unique per session; NULL for a gregale_browser tool call.';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM sandbox_actions WHERE endpoint_id IS NULL
   OR kind NOT IN ('navigate', 'click', 'type', 'press', 'scroll', 'back', 'snapshot');
ALTER TABLE sandbox_actions
    DROP CONSTRAINT IF EXISTS sandbox_actions_origin_check,
    DROP CONSTRAINT IF EXISTS sandbox_actions_kind_v2_check,
    DROP COLUMN IF EXISTS idempotency_key,
    ALTER COLUMN endpoint_id SET NOT NULL,
    ALTER COLUMN thread_id SET NOT NULL,
    ALTER COLUMN tool_call_id SET NOT NULL,
    ALTER COLUMN issued_at SET NOT NULL;
ALTER TABLE sandbox_actions VALIDATE CONSTRAINT sandbox_actions_kind_check;
-- +goose StatementEnd
