-- filename: 20261224083418226_statement_invoice_refunds.sql
-- migration-compat: expand
-- ADR-20261224090000: what Stripe refunded of a paid exported invoice, and
-- when it is next read. The invoice's payment status stays 'paid'.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE usage_statement_invoice_exports
  ADD COLUMN IF NOT EXISTS amount_refunded_minor bigint,
  ADD COLUMN IF NOT EXISTS next_refund_check_at  timestamptz;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'usage_statement_invoice_exports_refund_chk') THEN
    ALTER TABLE usage_statement_invoice_exports ADD CONSTRAINT usage_statement_invoice_exports_refund_chk
      CHECK (amount_refunded_minor IS NULL OR amount_refunded_minor >= 0);
  END IF;
END $$;
CREATE INDEX IF NOT EXISTS usage_statement_invoice_exports_refund_idx
  ON usage_statement_invoice_exports (paid_at) WHERE provider = 'stripe' AND payment_status = 'paid';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS usage_statement_invoice_exports_refund_idx;
ALTER TABLE usage_statement_invoice_exports
  DROP CONSTRAINT IF EXISTS usage_statement_invoice_exports_refund_chk,
  DROP COLUMN IF EXISTS next_refund_check_at,
  DROP COLUMN IF EXISTS amount_refunded_minor;
-- +goose StatementEnd
