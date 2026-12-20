-- filename: 20261220145223300_sandbox_tool_statement_exports.sql

-- ADR-20261218142233 §9: a finalized sandbox tool statement (one grantee's
-- priced calls of one month) exports to the owner's own Stripe, Paddle or
-- Lago like other statements. statement_id is the sandbox_tool_statements ID.
-- migration-compat: expand
--
-- The CHECK is replaced online and keeps its name, as
-- 20261018184954302 did: the wider list is added NOT VALID under a temporary
-- name and validated, the old one dropped, the same list added back under the
-- old name and validated, and the temporary one dropped. The previous release
-- never writes the new kind.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $source$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'usage_statement_invoice_exports'::regclass
                 AND conname = 'usage_statement_invoice_exports_source_chk_v2') THEN
    ALTER TABLE usage_statement_invoice_exports ADD CONSTRAINT usage_statement_invoice_exports_source_chk_v2
      CHECK (source_kind IN ('app_consumer', 'platform_tenant', 'product_control', 'sandbox_tool')) NOT VALID;
  END IF;
END
$source$;
-- +goose StatementEnd

ALTER TABLE usage_statement_invoice_exports VALIDATE CONSTRAINT usage_statement_invoice_exports_source_chk_v2;

ALTER TABLE usage_statement_invoice_exports DROP CONSTRAINT IF EXISTS usage_statement_invoice_exports_source_chk;

-- +goose StatementBegin
DO $source$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'usage_statement_invoice_exports'::regclass
                 AND conname = 'usage_statement_invoice_exports_source_chk') THEN
    ALTER TABLE usage_statement_invoice_exports ADD CONSTRAINT usage_statement_invoice_exports_source_chk
      CHECK (source_kind IN ('app_consumer', 'platform_tenant', 'product_control', 'sandbox_tool')) NOT VALID;
  END IF;
END
$source$;
-- +goose StatementEnd

ALTER TABLE usage_statement_invoice_exports VALIDATE CONSTRAINT usage_statement_invoice_exports_source_chk;

ALTER TABLE usage_statement_invoice_exports DROP CONSTRAINT IF EXISTS usage_statement_invoice_exports_source_chk_v2;

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

DELETE FROM usage_statement_invoice_exports WHERE source_kind = 'sandbox_tool';

-- +goose StatementBegin
DO $source$
BEGIN
  ALTER TABLE usage_statement_invoice_exports DROP CONSTRAINT IF EXISTS usage_statement_invoice_exports_source_chk_v2;
  ALTER TABLE usage_statement_invoice_exports DROP CONSTRAINT IF EXISTS usage_statement_invoice_exports_source_chk;
  ALTER TABLE usage_statement_invoice_exports ADD CONSTRAINT usage_statement_invoice_exports_source_chk
    CHECK (source_kind IN ('app_consumer', 'platform_tenant', 'product_control'));
END
$source$;
-- +goose StatementEnd

RESET lock_timeout;
