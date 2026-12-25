-- migration-compat: expand
-- Gregale-supplied AI models: suppliers, models, allowances, account wallets
-- and the credit ledger. An outbound integration gains the credential source
-- 'gregale'.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS ai_model_suppliers (
    id uuid PRIMARY KEY,
    name text NOT NULL UNIQUE CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    origin text NOT NULL CHECK (origin ~ '^https://[^/?#]+(/[^?#]*)?$'),
    authorization_sealed bytea CHECK (octet_length(authorization_sealed) BETWEEN 1 AND 68608),
    resale_approval text NOT NULL DEFAULT '' CHECK (length(resale_approval) <= 500),
    daily_cost_limit_millicents bigint NOT NULL CHECK (daily_cost_limit_millicents BETWEEN 1 AND 1000000000000),
    enabled boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    -- An enabled supplier has a key and a recorded resale approval.
    CONSTRAINT ai_model_suppliers_enabled_chk
        CHECK (NOT enabled OR (authorization_sealed IS NOT NULL AND length(btrim(resale_approval)) > 0))
);

CREATE TABLE IF NOT EXISTS ai_supplied_models (
    name text PRIMARY KEY CHECK (name ~ '^[a-z0-9][a-z0-9._/-]{0,127}$'),
    supplier_id uuid NOT NULL REFERENCES ai_model_suppliers(id) ON DELETE RESTRICT,
    supplier_model text NOT NULL CHECK (length(supplier_model) BETWEEN 1 AND 200),
    kind text NOT NULL CHECK (kind IN ('chat', 'embeddings')),
    output_limit_field text NOT NULL DEFAULT 'max_tokens'
        CHECK (output_limit_field IN ('max_tokens', 'max_completion_tokens')),
    input_millicents_per_mtok bigint NOT NULL CHECK (input_millicents_per_mtok BETWEEN 1 AND 1000000000),
    cached_input_millicents_per_mtok bigint NOT NULL,
    output_millicents_per_mtok bigint NOT NULL CHECK (output_millicents_per_mtok BETWEEN 0 AND 1000000000),
    context_tokens bigint NOT NULL CHECK (context_tokens BETWEEN 1 AND 100000000),
    max_output_tokens bigint NOT NULL CHECK (max_output_tokens BETWEEN 0 AND 10000000),
    enabled boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (cached_input_millicents_per_mtok BETWEEN 0 AND input_millicents_per_mtok),
    CHECK (kind <> 'chat' OR (output_millicents_per_mtok > 0 AND max_output_tokens > 0))
);
CREATE INDEX IF NOT EXISTS ai_supplied_models_supplier_idx ON ai_supplied_models (supplier_id);

-- The monthly allowance each paid plan includes; one row.
CREATE TABLE IF NOT EXISTS ai_model_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    hobby_allowance_millicents bigint NOT NULL DEFAULT 0 CHECK (hobby_allowance_millicents BETWEEN 0 AND 100000000),
    pro_allowance_millicents bigint NOT NULL DEFAULT 0 CHECK (pro_allowance_millicents BETWEEN 0 AND 100000000),
    scale_allowance_millicents bigint NOT NULL DEFAULT 0 CHECK (scale_allowance_millicents BETWEEN 0 AND 100000000),
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO ai_model_settings (singleton) VALUES (true) ON CONFLICT DO NOTHING;

-- credit_millicents may go below zero: a refund after use, or a call that
-- settles above its reservation.
CREATE TABLE IF NOT EXISTS ai_model_wallets (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    credit_millicents bigint NOT NULL DEFAULT 0,
    allowance_month date NOT NULL DEFAULT (date_trunc('month', now() AT TIME ZONE 'UTC'))::date,
    allowance_used_millicents bigint NOT NULL DEFAULT 0 CHECK (allowance_used_millicents >= 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS ai_model_credit_entries (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('purchase', 'refund', 'grant')),
    amount_millicents bigint NOT NULL CHECK (amount_millicents <> 0),
    provider text NOT NULL DEFAULT '',
    provider_ref text,
    order_ref text,
    paid_cents bigint CHECK (paid_cents >= 0),
    note text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (kind = 'grant' OR (provider <> '' AND provider_ref IS NOT NULL AND order_ref IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS ai_model_credit_entries_ref_idx
    ON ai_model_credit_entries (provider, kind, provider_ref) WHERE provider_ref IS NOT NULL;
CREATE INDEX IF NOT EXISTS ai_model_credit_entries_account_idx
    ON ai_model_credit_entries (account_id, created_at DESC, id);

-- Refunds that arrived before their order's purchase, or whose order bought no
-- pack. Purchase applies and deletes them; the rest expire.
CREATE TABLE IF NOT EXISTS ai_model_early_refunds (
    provider text NOT NULL CHECK (provider <> ''),
    refund_ref text NOT NULL CHECK (refund_ref <> ''),
    order_ref text NOT NULL CHECK (order_ref <> ''),
    refunded_cents bigint NOT NULL CHECK (refunded_cents > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, refund_ref)
);
CREATE INDEX IF NOT EXISTS ai_model_early_refunds_order_idx ON ai_model_early_refunds (provider, order_ref);
CREATE INDEX IF NOT EXISTS ai_model_early_refunds_created_idx ON ai_model_early_refunds (created_at);

CREATE TABLE IF NOT EXISTS ai_model_supplier_days (
    supplier_id uuid NOT NULL REFERENCES ai_model_suppliers(id) ON DELETE CASCADE,
    usage_date date NOT NULL,
    cost_millicents bigint NOT NULL CHECK (cost_millicents >= 0),
    PRIMARY KEY (supplier_id, usage_date)
);

-- The widened CHECKs get new names: the next migration validates them and the
-- one after it drops the narrow ones. Added only when missing, so that a
-- replay works.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_integrations'::regclass
                    AND conname = 'outbound_integrations_credential_source_v2_chk') THEN
        ALTER TABLE outbound_integrations ADD CONSTRAINT outbound_integrations_credential_source_v2_chk
            CHECK (credential_source IN ('operator_env', 'customer_sealed', 'gregale')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_integrations'::regclass
                    AND conname = 'outbound_customer_integration_policy_v2_chk') THEN
        ALTER TABLE outbound_integrations ADD CONSTRAINT outbound_customer_integration_policy_v2_chk CHECK (
            owner_kind <> 'customer'
            OR (provider_auth_mode = 'managed'
                AND credential_source IN ('customer_sealed', 'gregale')
                AND cardinality(allowed_methods) BETWEEN 1 AND 6
                AND cardinality(allowed_path_prefixes) BETWEEN 1 AND 32)) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM outbound_integrations WHERE credential_source = 'gregale';
ALTER TABLE outbound_integrations DROP CONSTRAINT IF EXISTS outbound_customer_integration_policy_v2_chk;
ALTER TABLE outbound_integrations DROP CONSTRAINT IF EXISTS outbound_integrations_credential_source_v2_chk;
DROP TABLE IF EXISTS ai_model_early_refunds, ai_model_supplier_days, ai_model_credit_entries, ai_model_wallets, ai_model_settings,
    ai_supplied_models, ai_model_suppliers;
