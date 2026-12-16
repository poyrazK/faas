-- filename: 20261216190000300_product_control_key_notification_reads.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
-- ADR-20261216185411: workspace read state can be kept for API key expiry
-- reminders. The wider CHECK is added NOT VALID under a _v3 name and
-- validated (SHARE UPDATE EXCLUSIVE, writes continue), then _v2 is dropped.
-- Every step is its own transaction and re-runnable.
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $reads$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_notification_reads'::regclass AND conname = 'product_control_notification_reads_source_kind_v3') THEN
    ALTER TABLE product_control_notification_reads ADD CONSTRAINT product_control_notification_reads_source_kind_v3
      CHECK (source_kind IN ('help', 'work', 'trial', 'key')) NOT VALID;
  END IF;
END
$reads$;
-- +goose StatementEnd
ALTER TABLE product_control_notification_reads VALIDATE CONSTRAINT product_control_notification_reads_source_kind_v3;
ALTER TABLE product_control_notification_reads DROP CONSTRAINT IF EXISTS product_control_notification_reads_source_kind_v2;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $down$
BEGIN
  DELETE FROM product_control_notification_reads WHERE source_kind = 'key';
  ALTER TABLE product_control_notification_reads DROP CONSTRAINT IF EXISTS product_control_notification_reads_source_kind_v3;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_notification_reads'::regclass AND conname = 'product_control_notification_reads_source_kind_v2') THEN
    ALTER TABLE product_control_notification_reads ADD CONSTRAINT product_control_notification_reads_source_kind_v2
      CHECK (source_kind IN ('help', 'work', 'trial'));
  END IF;
END
$down$;
-- +goose StatementEnd
RESET lock_timeout;
