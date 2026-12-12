-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- Keyless email bindings (ADR-20261209094951 §6, amendment 1). A row lets
-- the app's instances in one environment send customer email with a
-- gregale:email workload token instead of an API key. Production scopes
-- ("production", "default") are stored as 'production'. apid is the only
-- writer.
CREATE TABLE IF NOT EXISTS customer_email_bindings (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    environment text NOT NULL CHECK (environment ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$'),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, environment)
);
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT, INSERT, DELETE ON customer_email_bindings TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE IF EXISTS customer_email_bindings;
