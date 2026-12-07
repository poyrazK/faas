-- migration-compat: expand
-- filename: 20261207174628100_mcp_consumer_credentials.sql

-- ADR-20261206150000: a seller declares the upstream credentials an app's
-- consumers must supply (consumer_credential_fields), and each consumer
-- stores its own values, sealed to the consumer seal domain that only
-- secretd opens (consumer_credentials). apid is the only writer of both.
-- Older apid and gateway builds ignore the tables.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS consumer_credential_fields (
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id      uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    name        text NOT NULL,
    label       text NOT NULL,
    help_url    text NOT NULL DEFAULT '',
    pattern     text NOT NULL DEFAULT '',
    required    boolean NOT NULL DEFAULT true,
    delivery    text NOT NULL DEFAULT 'header',
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, name),
    CONSTRAINT consumer_credential_fields_name_chk CHECK (name ~ '^[a-z][a-z0-9_]{0,31}$'),
    CONSTRAINT consumer_credential_fields_label_chk CHECK (char_length(label) BETWEEN 1 AND 80),
    CONSTRAINT consumer_credential_fields_help_url_chk CHECK (help_url = '' OR (help_url LIKE 'https://%' AND octet_length(help_url) <= 512)),
    CONSTRAINT consumer_credential_fields_pattern_chk CHECK (octet_length(pattern) <= 256),
    CONSTRAINT consumer_credential_fields_delivery_chk CHECK (delivery IN ('header', 'fetch'))
);

CREATE TABLE IF NOT EXISTS consumer_credentials (
    account_id   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id       uuid NOT NULL,
    consumer_id  uuid NOT NULL REFERENCES api_consumers(id) ON DELETE CASCADE,
    name         text NOT NULL,
    sealed_value bytea NOT NULL,
    key_id       text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer_id, name),
    -- Removing a field removes every consumer's value for it.
    CONSTRAINT consumer_credentials_field_fk FOREIGN KEY (app_id, name)
        REFERENCES consumer_credential_fields (app_id, name) ON DELETE CASCADE,
    CONSTRAINT consumer_credentials_sealed_chk CHECK (octet_length(sealed_value) BETWEEN 1 AND 16384),
    CONSTRAINT consumer_credentials_key_id_chk CHECK (char_length(key_id) <= 128)
);
CREATE INDEX IF NOT EXISTS consumer_credentials_app_name_idx
  ON consumer_credentials (app_id, name);

COMMENT ON TABLE consumer_credential_fields IS
  'Upstream credentials an app''s API consumers supply, declared by the seller (ADR-20261206150000).';
COMMENT ON TABLE consumer_credentials IS
  'A consumer''s upstream credential values, sealed to the consumer seal domain; only secretd opens them (ADR-20261206150000).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS consumer_credentials;
DROP TABLE IF EXISTS consumer_credential_fields;
