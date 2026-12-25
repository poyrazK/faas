-- filename: 20261225145449100_shared_image_layers.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261225133000: one prepared copy of a public image, shared by every
-- account's runner job that resolves to it. A row is inserted before its
-- artifact is built (ready_at NULL) and published once the artifact is stored
-- and signed.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS shared_image_layers (
    id                uuid PRIMARY KEY,
    storage_key       text NOT NULL UNIQUE CHECK (storage_key = 'jobs/shared-' || id::text || '.ext4'),
    repository        text NOT NULL CHECK (repository <> '' AND length(repository) <= 2048),
    image_digest      text NOT NULL CHECK (image_digest ~ '^sha256:[0-9a-f]{64}$'),
    plan              text NOT NULL CHECK (plan IN ('free', 'hobby', 'pro', 'scale')),
    format            integer NOT NULL CHECK (format > 0),
    guest_init_digest text NOT NULL CHECK (guest_init_digest <> ''),
    image_entrypoint  text[] NOT NULL DEFAULT '{}'::text[],
    image_cmd         text[] NOT NULL DEFAULT '{}'::text[],
    builder_node      text NOT NULL DEFAULT '',
    created_at        timestamptz NOT NULL DEFAULT now(),
    ready_at          timestamptz,
    last_used_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS shared_image_layers_identity_uniq
    ON shared_image_layers (repository, image_digest, plan, format, guest_init_digest) WHERE ready_at IS NOT NULL;
COMMENT ON TABLE shared_image_layers IS 'ADR-20261225133000: prepared copies of public images shared across accounts; imaged is the only writer. A copy with ready_at NULL is still being built.';

-- +goose StatementBegin
-- shared_image_layer_in_use is the one rule for keeping a shared copy: it was
-- used or prepared recently, or a runner job, an unfinished run or an open
-- sandbox session still names it.
CREATE OR REPLACE FUNCTION shared_image_layer_in_use(key text, idle interval, build_ttl interval) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
SELECT EXISTS (SELECT 1 FROM shared_image_layers l WHERE l.storage_key = key
        AND CASE WHEN l.ready_at IS NULL THEN l.created_at > now() - build_ttl ELSE l.last_used_at > now() - idle END)
    OR EXISTS (SELECT 1 FROM jobs j WHERE j.image_storage_key = key AND j.status <> 'deleted')
    OR EXISTS (SELECT 1 FROM job_runs r WHERE r.image_storage_key_snapshot = key AND r.aggregate_status IN ('queued', 'running'))
    OR EXISTS (SELECT 1 FROM sandbox_sessions s LEFT JOIN jobs j ON j.id = s.image_job_id
        WHERE s.state NOT IN ('closed', 'failed', 'expired')
          AND (s.pinned_registry_rootfs_key = key OR j.image_storage_key = key));
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP FUNCTION IF EXISTS shared_image_layer_in_use(text, interval, interval);
DROP TABLE IF EXISTS shared_image_layers;
