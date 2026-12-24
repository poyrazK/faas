-- filename: 20261224103409455_gpu_endpoints.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks accounts briefly.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261224103256: a customer container on rented or owned GPUs.
CREATE TABLE IF NOT EXISTS gpu_endpoints (
    id                           uuid PRIMARY KEY,
    account_id                   uuid NOT NULL REFERENCES accounts (id),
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
    backend_id                   text NOT NULL CHECK (backend_id ~ '^[a-z][a-z0-9-]{0,62}$'),
    backend_fingerprint          text NOT NULL CHECK (backend_fingerprint ~ '^[a-f0-9]{64}$'),
    provider_resource_id         text NOT NULL DEFAULT '' CHECK (length(provider_resource_id) <= 512),
    state                        text NOT NULL DEFAULT 'provisioning'
        CHECK (state IN ('provisioning', 'ready', 'updating', 'deleting', 'failed', 'deleted')),
    suspended                    text NOT NULL DEFAULT '' CHECK (suspended IN ('', 'spend_cap', 'usage_stale')),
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
    compute_stopped_at           timestamptz,
    usage_through                timestamptz NOT NULL,
    created_at                   timestamptz NOT NULL,
    updated_at                   timestamptz NOT NULL,
    deleted_at                   timestamptz,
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
    endpoint_id              uuid NOT NULL REFERENCES gpu_endpoints (id),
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
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON gpu_endpoints, gpu_endpoint_usage TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS gpu_endpoint_usage;
DROP TABLE IF EXISTS gpu_endpoints;
