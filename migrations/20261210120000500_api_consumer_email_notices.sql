-- filename: 20261210120000500_api_consumer_email_notices.sql
-- migration-compat: expand
-- ADR-20261209184217 §5: one row per consumer to tell about one breaking
-- production deploy. apid's sender folds a consumer's pending rows into one
-- email a day; a row is unique per (consumer, deployment, kind), so a notice
-- is queued once.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS api_consumer_email_notices (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id    uuid NOT NULL,
    app_id        uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    consumer_id   uuid NOT NULL REFERENCES api_consumers(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL,
    kind          text NOT NULL CHECK (kind IN ('contract_breaking')),
    tools         jsonb NOT NULL DEFAULT '[]'::jsonb
                  CHECK (jsonb_typeof(tools) = 'array' AND octet_length(tools::text) <= 16384),
    status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'skipped')),
    claim_until   timestamptz,
    message_id    text CHECK (message_id IS NULL OR length(message_id) BETWEEN 1 AND 128),
    created_at    timestamptz NOT NULL DEFAULT now(),
    done_at       timestamptz,
    UNIQUE (consumer_id, deployment_id, kind),
    CHECK ((status = 'pending') = (done_at IS NULL)),
    CHECK ((status = 'sent') = (message_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS api_consumer_email_notices_pending_idx
    ON api_consumer_email_notices (created_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS api_consumer_email_notices_sent_idx
    ON api_consumer_email_notices (app_id, done_at) WHERE status = 'sent';
CREATE INDEX IF NOT EXISTS api_consumer_email_notices_done_idx
    ON api_consumer_email_notices (done_at) WHERE status <> 'pending';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS api_consumer_email_notices;
