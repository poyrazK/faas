-- filename: 20261130205501100_idle_saving_digests.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Weekly idle-savings email (ADR-20261107122928 amendment 10). meterd
-- records one row per billing subject (an account or a resource-owning
-- organization) and ISO week once it has looked: app_count is how many apps
-- it listed, 0 when none would save enough and nothing was sent. A sent
-- email's one-click unsubscribe token is kept only as its sha256. apid
-- records a subject's opt-out from that token or from the account's email
-- preferences; meterd only reads it.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS idle_saving_digests (
    subject_id               uuid NOT NULL,
    week                     date NOT NULL CHECK (extract(isodow FROM week) = 1),
    app_count                integer NOT NULL CHECK (app_count >= 0),
    unsubscribe_token_sha256 bytea UNIQUE CHECK (octet_length(unsubscribe_token_sha256) = 32),
    recorded_at              timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (subject_id, week),
    CHECK ((app_count = 0) = (unsubscribe_token_sha256 IS NULL))
);
CREATE TABLE IF NOT EXISTS idle_saving_digest_opt_outs (
    subject_id    uuid PRIMARY KEY,
    opted_out_at  timestamptz NOT NULL DEFAULT now()
);
-- +goose StatementEnd

COMMENT ON TABLE idle_saving_digests IS
    'Weekly idle-savings email per billing subject and ISO week (Monday): apps listed, 0 when none was sent, and the sha256 of its unsubscribe token. Written by meterd (ADR-20261107122928 amendment 10).';
COMMENT ON TABLE idle_saving_digest_opt_outs IS
    'Billing subjects that turned the weekly idle-savings email off. Written by apid (ADR-20261107122928 amendment 10).';

-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON idle_saving_digests TO faas_runtime;
        GRANT SELECT, INSERT, UPDATE, DELETE ON idle_saving_digest_opt_outs TO faas_runtime;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS idle_saving_digest_opt_outs;
DROP TABLE IF EXISTS idle_saving_digests;
