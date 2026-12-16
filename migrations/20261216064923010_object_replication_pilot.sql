-- filename: 20261216064923010_object_replication_pilot.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS object_replication_policies (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    source_bucket_id uuid NOT NULL UNIQUE REFERENCES object_buckets(id) ON DELETE CASCADE,
    target_bucket_id uuid NOT NULL UNIQUE REFERENCES object_buckets(id) ON DELETE CASCADE,
    source_fingerprint text NOT NULL,
    target_fingerprint text NOT NULL,
    api_base text NOT NULL,
    prefix text NOT NULL CHECK (octet_length(prefix) BETWEEN 1 AND 1024),
    enabled boolean NOT NULL DEFAULT true,
    lease_token uuid,
    lease_until timestamptz,
    CHECK (source_bucket_id <> target_bucket_id),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL))
);

-- A bucket participates in only one direction, even when its policy is paused.
CREATE TABLE IF NOT EXISTS object_replication_bucket_roles (
    bucket_id uuid PRIMARY KEY REFERENCES object_buckets(id) ON DELETE CASCADE,
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS object_replication_bucket_roles_policy_idx ON object_replication_bucket_roles (policy_id);

CREATE TABLE IF NOT EXISTS object_replication_work (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    event_id text NOT NULL,
    object_key text NOT NULL CHECK (octet_length(object_key) BETWEEN 1 AND 1024),
    source_version_id uuid NOT NULL,
    source_etag text NOT NULL CHECK (octet_length(source_etag) BETWEEN 3 AND 256),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'completed', 'superseded', 'blocked')),
    enqueued_at timestamptz NOT NULL DEFAULT now(),
    available_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    error_code text NOT NULL DEFAULT '',
    upload_id uuid,
    payload_proof jsonb,
    target_version_id uuid,
    UNIQUE (policy_id, source_version_id),
    CHECK ((upload_id IS NULL) = (payload_proof IS NULL)),
    CHECK ((state = 'completed') = (target_version_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS object_replication_due_idx ON object_replication_work (policy_id, available_at, id)
    WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS object_replication_key_queue_idx ON object_replication_work (policy_id, object_key, id)
    WHERE state IN ('pending', 'blocked');

CREATE TABLE IF NOT EXISTS object_replication_heads (
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    object_key text NOT NULL,
    source_version_id uuid NOT NULL,
    target_version_id uuid NOT NULL,
    target_etag text NOT NULL CHECK (octet_length(target_etag) BETWEEN 3 AND 256),
    PRIMARY KEY (policy_id, object_key)
);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_policies) THEN
        RAISE EXCEPTION 'cannot discard configured replication policies or their work';
    END IF;
END $$;
DROP TABLE object_replication_heads;
DROP TABLE object_replication_work;
DROP TABLE object_replication_bucket_roles;
DROP TABLE object_replication_policies;
-- +goose StatementEnd
