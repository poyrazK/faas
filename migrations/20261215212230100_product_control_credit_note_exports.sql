-- filename: 20261215212230100_product_control_credit_note_exports.sql
-- migration-compat: expand
--
-- +goose Up
-- ADR-20261215162338: a Product Control credit note issued as a Stripe credit
-- note on its statement's exported invoice. The row is written before any
-- Stripe call (status pending) and completed with the credit note's ID, so a
-- retry resumes it. It cascades from its document and its account and has no
-- app foreign key: billing records survive an app purge (ADR-20261020090607).
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS product_control_credit_note_exports (
    document_id uuid PRIMARY KEY REFERENCES product_control_billing_documents(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    tenant_id uuid NOT NULL,
    period text NOT NULL CHECK (period ~ '^[0-9]{4}-[0-9]{2}$'),
    statement_id uuid NOT NULL,
    provider text NOT NULL CHECK (provider = 'stripe'),
    provider_invoice_id text NOT NULL CHECK (provider_invoice_id <> '' AND octet_length(provider_invoice_id) <= 255),
    livemode boolean NOT NULL,
    currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'completed')),
    provider_credit_note_id text NOT NULL DEFAULT '' CHECK (octet_length(provider_credit_note_id) <= 255),
    invoice_line_id text NOT NULL DEFAULT '' CHECK (octet_length(invoice_line_id) <= 255),
    amount_minor bigint NOT NULL DEFAULT 0 CHECK (amount_minor >= 0),
    total_minor bigint NOT NULL DEFAULT 0 CHECK (total_minor >= 0),
    customer_balance_minor bigint NOT NULL DEFAULT 0 CHECK (customer_balance_minor >= 0 AND customer_balance_minor <= total_minor),
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    CONSTRAINT product_credit_note_export_state CHECK (
        (status = 'pending' AND provider_credit_note_id = '' AND completed_at IS NULL)
        OR (status = 'completed' AND provider_credit_note_id <> '' AND invoice_line_id <> '' AND amount_minor > 0 AND completed_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS product_control_credit_note_exports_account ON product_control_credit_note_exports (account_id);

-- +goose Down
DROP TABLE IF EXISTS product_control_credit_note_exports;
