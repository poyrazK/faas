-- filename: 20261201175158300_app_webhook_data_change.sql
-- migration-compat: expand
-- ADR-20261129210000: a Data API app's webhooks can select row changes
-- (event data_api.change) by table, operation and changed columns. The rules
-- live on the subscription; the coupling with event_filter is checked here.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks ADD COLUMN IF NOT EXISTS data_change_filter jsonb;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'app_webhooks_data_change_filter_chk') THEN
  ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_data_change_filter_chk CHECK (
   data_change_filter IS NULL OR (
    scope = 'app'
    AND jsonb_typeof(data_change_filter) = 'object'
    AND jsonb_typeof(data_change_filter -> 'rules') = 'array'
    AND jsonb_array_length(data_change_filter -> 'rules') BETWEEN 1 AND 16
    AND octet_length(data_change_filter::text) <= 16384
    AND 'data_api.change' = ANY (event_filter))) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'app_webhooks_data_change_event_chk') THEN
  ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_data_change_event_chk CHECK (
   NOT ('data_api.change' = ANY (event_filter)) OR data_change_filter IS NOT NULL) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
COMMENT ON COLUMN app_webhooks.data_change_filter IS
    'ADR-20261129210000 Data API change rules {"rules":[{"table","ops","changed"}]} for event data_api.change; NULL otherwise.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks DROP CONSTRAINT IF EXISTS app_webhooks_data_change_event_chk;
ALTER TABLE app_webhooks DROP CONSTRAINT IF EXISTS app_webhooks_data_change_filter_chk;
ALTER TABLE app_webhooks DROP COLUMN IF EXISTS data_change_filter;
