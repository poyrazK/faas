-- filename: 20261222094942200_analytics_subject_profiles.sql
-- ADR-20261220100138 §4: a user's profile is a few current string
-- properties (plan, company, role) that subject queries filter and break
-- down by. The user is stored as an analytics subject hash, never as the
-- identifier. analytics_profile_keys bounds the distinct profile keys of an
-- environment, as analytics_property_keys bounds event property keys.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS analytics_subject_profiles (
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    subject_hash bytea NOT NULL,
    properties jsonb NOT NULL DEFAULT '{}'::jsonb,
    first_seen timestamptz NOT NULL DEFAULT now(),
    last_seen timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (environment_id, subject_hash),
    CONSTRAINT analytics_subject_profiles_chk CHECK (
        length(subject_hash) = 32 AND jsonb_typeof(properties) = 'object')
);
CREATE INDEX IF NOT EXISTS analytics_subject_profiles_last_seen_idx ON analytics_subject_profiles (last_seen);

CREATE TABLE IF NOT EXISTS analytics_profile_keys (
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    key text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (environment_id, key),
    CONSTRAINT analytics_profile_keys_chk CHECK (key ~ '^[a-z][a-z0-9_]{0,63}$')
);

-- +goose Down
DROP TABLE IF EXISTS analytics_profile_keys;
DROP TABLE IF EXISTS analytics_subject_profiles;
