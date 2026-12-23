-- filename: 20261216070612200_product_control_fee_credits_validate.sql
-- migration-compat: expand
-- ADR-20261215162338 amendment 1: validates product_billing_document_kind_v2,
-- added NOT VALID by 20261216070612100, then drops product_billing_document_kind,
-- which refuses a credit note without a run. Each step is its own
-- transaction, so the validation scans under a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE product_control_billing_documents VALIDATE CONSTRAINT product_billing_document_kind_v2;

ALTER TABLE product_control_billing_documents DROP CONSTRAINT IF EXISTS product_billing_document_kind;

-- +goose Down
SET lock_timeout = '5s';
-- The original comes back NOT VALID: fee credits may exist until
-- 20261216070612100's down deletes them.
-- +goose StatementBegin
DO $v1$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_billing_documents'::regclass AND conname = 'product_billing_document_kind') THEN
    ALTER TABLE product_control_billing_documents ADD CONSTRAINT product_billing_document_kind CHECK (
      (kind = 'statement' AND amount_millicents >= 0 AND statement_id IS NULL AND operation_id IS NULL AND reason = '')
      OR (kind = 'credit_note' AND amount_millicents < 0 AND statement_id IS NOT NULL AND operation_id IS NOT NULL AND reason <> '')) NOT VALID;
  END IF;
END
$v1$;
-- +goose StatementEnd
