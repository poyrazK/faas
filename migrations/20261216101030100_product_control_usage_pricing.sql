-- filename: 20261216101030100_product_control_usage_pricing.sql
-- migration-compat: expand
--
-- +goose Up
-- ADR-20261216100339: a run of a usage-priced feature reserves max_units of
-- its month and included_units of the free ones at admission, at
-- usage_price_millicents each beyond them; settlement records the units it
-- billed, whether its result reported them or was capped, and their charge.
-- Every column defaults to a run without usage, so existing receipts keep
-- their charge. The CHECK is added NOT VALID here, locking the table briefly
-- without a scan; the next migration validates it.
SET LOCAL lock_timeout = '5s';
ALTER TABLE product_control_receipts
  ADD COLUMN IF NOT EXISTS max_units bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS usage_unit text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS usage_result_field text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS usage_price_millicents bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS included_units bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS units bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS units_reported boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS units_capped boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS usage_amount_millicents bigint NOT NULL DEFAULT 0;
-- +goose StatementBegin
DO $usage$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_receipts'::regclass AND conname = 'product_receipt_usage') THEN
    ALTER TABLE product_control_receipts ADD CONSTRAINT product_receipt_usage CHECK (
      (max_units = 0 AND usage_unit = '' AND usage_result_field = '' AND usage_price_millicents = 0 AND included_units = 0
        AND units = 0 AND NOT units_reported AND NOT units_capped AND usage_amount_millicents = 0)
      OR (max_units BETWEEN 1 AND 1000000000 AND usage_unit <> '' AND usage_result_field <> ''
        AND usage_price_millicents BETWEEN 0 AND 100000000 AND included_units BETWEEN 0 AND max_units
        AND units BETWEEN 0 AND max_units AND usage_amount_millicents >= 0
        AND (resolved_state = 'succeeded' OR (units = 0 AND NOT units_reported AND NOT units_capped AND usage_amount_millicents = 0)))) NOT VALID;
  END IF;
END
$usage$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE product_control_receipts DROP CONSTRAINT IF EXISTS product_receipt_usage;
ALTER TABLE product_control_receipts
  DROP COLUMN IF EXISTS max_units,
  DROP COLUMN IF EXISTS usage_unit,
  DROP COLUMN IF EXISTS usage_result_field,
  DROP COLUMN IF EXISTS usage_price_millicents,
  DROP COLUMN IF EXISTS included_units,
  DROP COLUMN IF EXISTS units,
  DROP COLUMN IF EXISTS units_reported,
  DROP COLUMN IF EXISTS units_capped,
  DROP COLUMN IF EXISTS usage_amount_millicents;
