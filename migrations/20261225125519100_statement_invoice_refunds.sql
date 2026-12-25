-- filename: 20261225125519100_statement_invoice_refunds.sql
-- migration-compat: expand
-- ADR-20261224090000: what Stripe refunded of a paid exported invoice, and
-- when it is next read. The invoice's payment status stays 'paid'.
-- +goose NO TRANSACTION

-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
ALTER TABLE usage_statement_invoice_exports
  ADD COLUMN IF NOT EXISTS amount_refunded_minor bigint,
  ADD COLUMN IF NOT EXISTS next_refund_check_at  timestamptz;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'usage_statement_invoice_exports'::regclass
            AND conname = 'usage_statement_invoice_exports_refund_chk') THEN
        ALTER TABLE usage_statement_invoice_exports ADD CONSTRAINT usage_statement_invoice_exports_refund_chk
            CHECK (amount_refunded_minor IS NULL OR amount_refunded_minor >= 0) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE usage_statement_invoice_exports VALIDATE CONSTRAINT usage_statement_invoice_exports_refund_chk;
DROP INDEX CONCURRENTLY IF EXISTS usage_statement_invoice_exports_refund_idx;
CREATE INDEX CONCURRENTLY usage_statement_invoice_exports_refund_idx
    ON usage_statement_invoice_exports (paid_at) WHERE provider = 'stripe' AND payment_status = 'paid';
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS usage_statement_invoice_exports_refund_idx;
ALTER TABLE usage_statement_invoice_exports
  DROP CONSTRAINT IF EXISTS usage_statement_invoice_exports_refund_chk,
  DROP COLUMN IF EXISTS next_refund_check_at,
  DROP COLUMN IF EXISTS amount_refunded_minor;
RESET lock_timeout;
