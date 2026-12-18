-- filename: 20261218143908000_secret_syncs.sql

-- ADR-20261218082208: ongoing secret sync from Doppler and 1Password. A sync
-- belongs to one resource namespace (account_id), holds one provider token
-- sealed as an account value (ADR 20261022111812; re-sealed with the other
-- account values) and targets exactly one app scope, project environment or
-- secret group. secret_sync_keys records the keys a sync owns: only those
-- are ever updated or removed by it, and a key has at most one owning sync
-- per target. Nothing reads these tables until apid's secret_sync capability
-- is on.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS secret_syncs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    provider text NOT NULL,
    source_ref text NOT NULL,
    target_kind text NOT NULL,
    app_id uuid REFERENCES apps(id) ON DELETE CASCADE,
    scope text,
    project_environment_id uuid REFERENCES project_environments(id) ON DELETE CASCADE,
    secret_group_id uuid REFERENCES secret_groups(id) ON DELETE CASCADE,
    key_prefix text NOT NULL DEFAULT '',
    only_keys text[] NOT NULL DEFAULT '{}',
    restart_on_change boolean NOT NULL DEFAULT false,
    token_sealed bytea NOT NULL,
    webhook_secret_sealed bytea,
    interval_seconds integer NOT NULL DEFAULT 300,
    status text NOT NULL DEFAULT 'active',
    applied_digest text NOT NULL DEFAULT '',
    last_error_code text NOT NULL DEFAULT '',
    last_changed_keys text[] NOT NULL DEFAULT '{}',
    last_run_at timestamptz,
    last_success_at timestamptz,
    failing_since timestamptz,
    next_run_at timestamptz NOT NULL DEFAULT now(),
    lease_owner text,
    lease_until timestamptz,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT secret_syncs_provider_check CHECK (provider IN ('doppler', '1password')),
    CONSTRAINT secret_syncs_source_ref_shape CHECK (length(source_ref) BETWEEN 1 AND 512),
    CONSTRAINT secret_syncs_target_kind_check CHECK (target_kind IN ('app', 'project_environment', 'secret_group')),
    CONSTRAINT secret_syncs_one_target CHECK (
        (target_kind = 'app' AND app_id IS NOT NULL AND scope IS NOT NULL AND project_environment_id IS NULL AND secret_group_id IS NULL)
        OR (target_kind = 'project_environment' AND project_environment_id IS NOT NULL AND app_id IS NULL AND scope IS NULL AND secret_group_id IS NULL)
        OR (target_kind = 'secret_group' AND secret_group_id IS NOT NULL AND app_id IS NULL AND scope IS NULL AND project_environment_id IS NULL)
    ),
    CONSTRAINT secret_syncs_scope_shape CHECK (scope IS NULL OR (length(scope) BETWEEN 1 AND 64)),
    CONSTRAINT secret_syncs_key_prefix_shape CHECK (key_prefix = '' OR (key_prefix ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key_prefix) <= 64)),
    CONSTRAINT secret_syncs_only_keys_count CHECK (cardinality(only_keys) <= 200),
    CONSTRAINT secret_syncs_token_present CHECK (octet_length(token_sealed) BETWEEN 1 AND 8192),
    CONSTRAINT secret_syncs_webhook_secret_size CHECK (webhook_secret_sealed IS NULL OR octet_length(webhook_secret_sealed) BETWEEN 1 AND 8192),
    CONSTRAINT secret_syncs_interval_range CHECK (interval_seconds BETWEEN 300 AND 3600),
    CONSTRAINT secret_syncs_status_check CHECK (status IN ('active', 'failing', 'paused_large_removal', 'disabled')),
    CONSTRAINT secret_syncs_last_error_code_check CHECK (last_error_code IN ('', 'provider_auth_failed', 'provider_not_found', 'provider_rate_limited', 'provider_unavailable', 'source_invalid', 'target_limit')),
    CONSTRAINT secret_syncs_applied_digest_shape CHECK (applied_digest = '' OR applied_digest ~ '^[0-9a-f]{64}$'),
    CONSTRAINT secret_syncs_failing_since_status CHECK ((status = 'failing') = (failing_since IS NOT NULL)),
    CONSTRAINT secret_syncs_lease_pair CHECK ((lease_owner IS NULL) = (lease_until IS NULL))
);

CREATE INDEX IF NOT EXISTS secret_syncs_account_idx ON secret_syncs (account_id);
CREATE INDEX IF NOT EXISTS secret_syncs_due_idx ON secret_syncs (next_run_at) WHERE status <> 'disabled';

-- target names the synced target ('app:<id>:<scope>', 'project_environment:<id>',
-- 'secret_group:<id>') so a key has one owning sync per target.
CREATE TABLE IF NOT EXISTS secret_sync_keys (
    sync_id uuid NOT NULL REFERENCES secret_syncs(id) ON DELETE CASCADE,
    target text NOT NULL,
    key text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (sync_id, key),
    CONSTRAINT secret_sync_keys_target_key_unique UNIQUE (target, key),
    CONSTRAINT secret_sync_keys_target_shape CHECK (target ~ '^(app:[0-9a-f-]{36}:.{1,64}|project_environment:[0-9a-f-]{36}|secret_group:[0-9a-f-]{36})$'),
    CONSTRAINT secret_sync_keys_key_shape CHECK (key ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key) <= 128)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS secret_sync_keys;
DROP TABLE IF EXISTS secret_syncs;
