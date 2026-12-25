-- filename: 20261225103000100_customer_outreach.sql
-- migration-compat: expand
-- ADR-20261224150000: emails to platform tenants when a trial ends, a
-- statement is overdue, a plan is too small or health drops, sent through the
-- owner's Gregale Auth app. apid is the only writer. A trigger without a
-- settings row is off. A message counts toward the customer's limits from
-- contacted_at, set when it was sent or may have been; a dismissed one counts
-- for its trigger from finished_at.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS customer_outreach_settings (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    trigger text NOT NULL CONSTRAINT customer_outreach_settings_trigger_chk
        CHECK (trigger IN ('trial_ending', 'statement_overdue', 'upgrade', 'health_drop')),
    mode text NOT NULL CONSTRAINT customer_outreach_settings_mode_chk CHECK (mode IN ('off', 'draft', 'auto')),
    -- Empty uses the built-in text.
    title text NOT NULL DEFAULT '' CONSTRAINT customer_outreach_settings_title_chk CHECK (char_length(title) <= 150),
    body text NOT NULL DEFAULT '' CONSTRAINT customer_outreach_settings_body_chk CHECK (octet_length(body) <= 3000),
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (account_id, trigger)
);

CREATE TABLE IF NOT EXISTS customer_outreach_keys (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    -- An Auth admin key with the scope members:notify, sealed to the account
    -- seal domain (ADR 20261022111812).
    key_sealed bytea NOT NULL CONSTRAINT customer_outreach_keys_key_sealed_chk
        CHECK (octet_length(key_sealed) BETWEEN 1 AND 7168),
    updated_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS customer_outreach_keys_account_idx ON customer_outreach_keys (account_id);

CREATE TABLE IF NOT EXISTS customer_outreach_opt_outs (
    tenant_id uuid PRIMARY KEY REFERENCES platform_tenants(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    source text NOT NULL CONSTRAINT customer_outreach_opt_outs_source_chk CHECK (source IN ('customer', 'owner')),
    opted_out_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS customer_outreach_opt_outs_account_idx ON customer_outreach_opt_outs (account_id);

CREATE TABLE IF NOT EXISTS customer_outreach_messages (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    trigger text NOT NULL CONSTRAINT customer_outreach_messages_trigger_chk
        CHECK (trigger IN ('trial_ending', 'statement_overdue', 'upgrade', 'health_drop')),
    status text NOT NULL CONSTRAINT customer_outreach_messages_status_chk
        CHECK (status IN ('draft', 'queued', 'sending', 'sent', 'failed', 'dismissed', 'expired', 'canceled')),
    reason text NOT NULL DEFAULT '' CONSTRAINT customer_outreach_messages_reason_chk
        CHECK (reason IN ('', 'cause_gone', 'too_soon', 'opted_out', 'trigger_off', 'no_organization', 'no_key',
                          'key_refused', 'rejected', 'retry_exhausted')),
    -- The plan an upgrade message suggests; kept after the plan is deleted.
    plan_id uuid,
    -- When the trial ends or the statement was due.
    cause_at timestamptz,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    next_attempt_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0 CONSTRAINT customer_outreach_messages_attempts_chk CHECK (attempts BETWEEN 0 AND 5),
    lease_id uuid,
    lease_until timestamptz,
    claimed_at timestamptz,
    contacted_at timestamptz,
    finished_at timestamptz,
    -- Where the message goes, fixed with its bytes before the first attempt.
    app_id uuid,
    org_id uuid,
    payload_sealed bytea CONSTRAINT customer_outreach_messages_payload_chk
        CHECK (octet_length(payload_sealed) BETWEEN 1 AND 19456),
    stop_token_hash bytea CONSTRAINT customer_outreach_messages_stop_credhash_chk
        CHECK (octet_length(stop_token_hash) IN (32, 33)),
    CONSTRAINT customer_outreach_messages_expiry_chk CHECK (expires_at > created_at),
    CONSTRAINT customer_outreach_messages_lease_chk
        CHECK ((status = 'sending') = (lease_id IS NOT NULL) AND (lease_id IS NULL) = (lease_until IS NULL)),
    CONSTRAINT customer_outreach_messages_finished_chk
        CHECK ((status IN ('draft', 'queued', 'sending')) = (finished_at IS NULL)),
    CONSTRAINT customer_outreach_messages_sent_chk CHECK (status <> 'sent' OR contacted_at IS NOT NULL),
    CONSTRAINT customer_outreach_messages_bytes_chk
        CHECK (payload_sealed IS NULL OR (finished_at IS NULL AND app_id IS NOT NULL AND org_id IS NOT NULL AND stop_token_hash IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS customer_outreach_messages_open_idx
    ON customer_outreach_messages (tenant_id, trigger) WHERE finished_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS customer_outreach_messages_stop_idx
    ON customer_outreach_messages (stop_token_hash) WHERE stop_token_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS customer_outreach_messages_tenant_idx
    ON customer_outreach_messages (tenant_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS customer_outreach_messages_account_idx
    ON customer_outreach_messages (account_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS customer_outreach_messages_due_idx
    ON customer_outreach_messages (account_id, next_attempt_at) WHERE status IN ('queued', 'sending');
CREATE INDEX IF NOT EXISTS customer_outreach_messages_expiry_idx
    ON customer_outreach_messages (expires_at) WHERE status IN ('draft', 'queued');
CREATE INDEX IF NOT EXISTS customer_outreach_messages_finished_idx
    ON customer_outreach_messages (finished_at) WHERE finished_at IS NOT NULL;

COMMENT ON TABLE customer_outreach_messages IS
  'Outreach emails to platform tenants and their outcome (ADR-20261224150000).';

-- +goose Down
DROP TABLE IF EXISTS customer_outreach_messages;
DROP TABLE IF EXISTS customer_outreach_opt_outs;
DROP TABLE IF EXISTS customer_outreach_keys;
DROP TABLE IF EXISTS customer_outreach_settings;
