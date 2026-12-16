-- filename: 20261216070612100_product_control_fee_credits.sql
-- migration-compat: expand
--
-- +goose Up
-- ADR-20261215162338 amendment 1: a credit note credits one run or the
-- month's plan fee. credit_target records which; credit notes recorded before
-- it are run credits. A fee credit names no run, so the document CHECK is
-- replaced: v2 is added NOT VALID here, locking the table briefly without a
-- scan, and the next migration validates it and drops the original.
SET LOCAL lock_timeout = '5s';
ALTER TABLE product_control_billing_documents ADD COLUMN IF NOT EXISTS credit_target text NOT NULL DEFAULT 'run';
-- +goose StatementBegin
DO $v2$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_billing_documents'::regclass AND conname = 'product_billing_document_kind_v2') THEN
    ALTER TABLE product_control_billing_documents ADD CONSTRAINT product_billing_document_kind_v2 CHECK (
      (kind = 'statement' AND amount_millicents >= 0 AND statement_id IS NULL AND operation_id IS NULL AND reason = '' AND credit_target = 'run')
      OR (kind = 'credit_note' AND amount_millicents < 0 AND statement_id IS NOT NULL AND reason <> ''
          AND ((credit_target = 'run' AND operation_id IS NOT NULL) OR (credit_target = 'fee' AND operation_id IS NULL)))) NOT VALID;
  END IF;
END
$v2$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM product_control_billing_documents WHERE credit_target = 'fee';
ALTER TABLE product_control_billing_documents DROP CONSTRAINT IF EXISTS product_billing_document_kind_v2;
ALTER TABLE product_control_billing_documents DROP COLUMN IF EXISTS credit_target;
