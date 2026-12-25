-- filename: 20261224103409455_gpu_endpoints.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks accounts briefly.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261224103256: a customer container on rented or owned GPUs.
CREATE TABLE IF NOT EXISTS gpu_endpoints (
    id                           uuid PRIMARY KEY,
    account_id                   uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    name                         text NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,62}$'),
    region                       text NOT NULL CHECK (region ~ '^[a-z][a-z0-9-]{0,62}$'),
    gpu_class                    text NOT NULL CHECK (gpu_class IN ('gpu-16gb', 'gpu-24gb', 'gpu-48gb', 'gpu-80gb')),
    image                        text NOT NULL CHECK (length(image) <= 512 AND image ~ '@sha256:[a-f0-9]{64}$'),
    port                         integer NOT NULL CHECK (port BETWEEN 1 AND 65535),
    health_path                  text NOT NULL CHECK (health_path LIKE '/%' AND length(health_path) <= 255),
    max_workers                  integer NOT NULL CHECK (max_workers BETWEEN 1 AND 100),
    idle_timeout_seconds         integer NOT NULL CHECK (idle_timeout_seconds BETWEEN 5 AND 3600),
    request_timeout_seconds      integer NOT NULL CHECK (request_timeout_seconds BETWEEN 1 AND 3600),
    monthly_spend_cap_millicents bigint NOT NULL CHECK (monthly_spend_cap_millicents > 0),
    -- Sealed environment values and registry login, bound to the account. The
    -- names are kept apart so they can be shown without opening it.
    secrets_sealed               bytea CHECK (octet_length(secrets_sealed) BETWEEN 1 AND 262144),
    secret_names                 text[] NOT NULL DEFAULT '{}' CHECK (cardinality(secret_names) <= 100),
    -- The newest provider price, in millicents per GPU-hour. It prices usage
    -- when an operator has withdrawn the class.
    provider_rate_millicents     bigint NOT NULL CHECK (provider_rate_millicents BETWEEN 1 AND 1000000000),
    backend_id                   text NOT NULL CHECK (backend_id ~ '^[a-z][a-z0-9-]{0,62}$'),
    backend_fingerprint          text NOT NULL CHECK (backend_fingerprint ~ '^[a-f0-9]{64}$'),
    provider_resource_id         text NOT NULL DEFAULT '' CHECK (length(provider_resource_id) <= 512),
    -- Every resource the endpoint ever had: a provider may report the usage of
    -- a deleted one by its own ID only.
    provider_resource_ids        text[] NOT NULL DEFAULT '{}',
    state                        text NOT NULL DEFAULT 'provisioning'
        CHECK (state IN ('provisioning', 'ready', 'updating', 'deleting', 'failed', 'deleted')),
    suspended                    text NOT NULL DEFAULT '' CHECK (suspended IN ('', 'spend_cap', 'usage_stale', 'account')),
    suspended_at                 timestamptz,
    desired_generation           bigint NOT NULL DEFAULT 1 CHECK (desired_generation >= 1),
    observed_generation          bigint NOT NULL DEFAULT 0
        CHECK (observed_generation >= 0 AND observed_generation <= desired_generation),
    last_error_code              text NOT NULL DEFAULT '' CHECK (last_error_code ~ '^([a-z][a-z0-9_]{0,62})?$'),
    attempts                     integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at              timestamptz,
    lease_token                  uuid,
    lease_until                  timestamptz,
    provision_started_at         timestamptz,
    verified_at                  timestamptz,
    compute_stopped_at           timestamptz,
    usage_through                timestamptz NOT NULL,
    created_at                   timestamptz NOT NULL,
    updated_at                   timestamptz NOT NULL,
    deleted_at                   timestamptz,
    CONSTRAINT gpu_endpoints_secrets_check CHECK (secrets_sealed IS NOT NULL OR secret_names = '{}'),
    CONSTRAINT gpu_endpoints_lease_check CHECK ((lease_token IS NULL) = (lease_until IS NULL)),
    CONSTRAINT gpu_endpoints_suspended_at_check CHECK ((suspended = '') = (suspended_at IS NULL)),
    CONSTRAINT gpu_endpoints_ready_check
        CHECK (state <> 'ready' OR (provider_resource_id <> '' AND observed_generation = desired_generation)),
    CONSTRAINT gpu_endpoints_deleted_check CHECK ((state = 'deleted') = (deleted_at IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS gpu_endpoints_name_idx ON gpu_endpoints (account_id, name) WHERE state <> 'deleted';
CREATE INDEX IF NOT EXISTS gpu_endpoints_due_idx ON gpu_endpoints (next_attempt_at) WHERE state <> 'deleted';
COMMENT ON TABLE gpu_endpoints IS
    'ADR-20261224103256: customer containers served on GPUs through a provider-neutral boundary.';

-- GPU time per UTC hour. Rates are millicents per GPU-hour, fixed when the
-- hour is first recorded, so a price change never rewrites past usage. The
-- cost columns round up like gpuendpoints.Charge.
CREATE TABLE IF NOT EXISTS gpu_endpoint_usage (
    endpoint_id              uuid NOT NULL REFERENCES gpu_endpoints (id) ON DELETE CASCADE,
    hour                     timestamptz NOT NULL CHECK (date_trunc('hour', hour, 'UTC') = hour),
    gpu_milliseconds         bigint NOT NULL CHECK (gpu_milliseconds BETWEEN 0 AND 360000000),
    provider_rate_millicents bigint NOT NULL CHECK (provider_rate_millicents BETWEEN 1 AND 1000000000),
    customer_rate_millicents bigint NOT NULL
        CHECK (customer_rate_millicents BETWEEN provider_rate_millicents AND 2000000000),
    provider_cost_millicents bigint NOT NULL
        GENERATED ALWAYS AS ((gpu_milliseconds * provider_rate_millicents + 3599999) / 3600000) STORED,
    customer_cost_millicents bigint NOT NULL
        GENERATED ALWAYS AS ((gpu_milliseconds * customer_rate_millicents + 3599999) / 3600000) STORED,
    PRIMARY KEY (endpoint_id, hour)
);
COMMENT ON TABLE gpu_endpoint_usage IS
    'ADR-20261224103256: provider-reported GPU time and its cost per endpoint and UTC hour.';

-- The highest cap an endpoint had in each UTC month. A month is never billed
-- above it, whatever the provider reports later.
CREATE TABLE IF NOT EXISTS gpu_endpoint_months (
    endpoint_id    uuid NOT NULL REFERENCES gpu_endpoints (id) ON DELETE CASCADE,
    month          timestamptz NOT NULL CHECK (date_trunc('month', month, 'UTC') = month),
    cap_millicents bigint NOT NULL CHECK (cap_millicents > 0),
    PRIMARY KEY (endpoint_id, month)
);
COMMENT ON TABLE gpu_endpoint_months IS
    'ADR-20261224103256: the most an endpoint may be billed per UTC month.';
-- +goose StatementEnd

-- +goose StatementBegin
-- What the billing provider was already charged per account and UTC month.
CREATE TABLE IF NOT EXISTS gpu_endpoint_charges (
    account_id           uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    month                timestamptz NOT NULL CHECK (date_trunc('month', month, 'UTC') = month),
    delivered_millicents bigint NOT NULL CHECK (delivered_millicents > 0),
    updated_at           timestamptz NOT NULL,
    PRIMARY KEY (account_id, month)
);
COMMENT ON TABLE gpu_endpoint_charges IS
    'ADR-20261224103256: GPU endpoint charges delivered to the billing provider.';
-- +goose StatementEnd

-- +goose StatementBegin
-- A token calls one endpoint and nothing else. Only its keyed hash is kept.
CREATE TABLE IF NOT EXISTS gpu_endpoint_tokens (
    id          uuid PRIMARY KEY,
    endpoint_id uuid NOT NULL REFERENCES gpu_endpoints (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,62}$'),
    token_hash  bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) IN (32, 33)),
    created_at  timestamptz NOT NULL,
    CONSTRAINT gpu_endpoint_tokens_name_key UNIQUE (endpoint_id, name)
);
COMMENT ON TABLE gpu_endpoint_tokens IS
    'ADR-20261224103256: bearer tokens that call one GPU endpoint; deleting the row revokes it.';
-- +goose StatementEnd

-- Deleting an account removes its finished endpoints. One that may still run
-- at a provider blocks the deletion, or nothing would ever stop it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_gpu_endpoint_removal() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.state <> 'deleted' THEN
        RAISE EXCEPTION 'gpu endpoint % is not deleted at its provider', OLD.id
            USING ERRCODE = '23514', CONSTRAINT = 'gpu_endpoint_not_deleted';
    END IF;
    RETURN OLD;
END;
$$;
CREATE OR REPLACE TRIGGER gpu_endpoint_removal_guard
    BEFORE DELETE ON gpu_endpoints FOR EACH ROW EXECUTE FUNCTION guard_gpu_endpoint_removal();
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON gpu_endpoints, gpu_endpoint_usage, gpu_endpoint_months, gpu_endpoint_tokens, gpu_endpoint_charges TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS gpu_endpoint_charges;
DROP TABLE IF EXISTS gpu_endpoint_tokens;
DROP TABLE IF EXISTS gpu_endpoint_months;
DROP TABLE IF EXISTS gpu_endpoint_usage;
DROP TABLE IF EXISTS gpu_endpoints;
DROP FUNCTION IF EXISTS guard_gpu_endpoint_removal();
