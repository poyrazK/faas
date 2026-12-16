-- filename: 20261216163441010_release_database_switch_recoveries.sql
-- migration-compat: expand
-- Each coordinated rollback owns the exact reviewed database. An extra
-- replacement has no restore-slot deadline that could revoke live bindings.
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS release_database_switch_recoveries (
 switch_id uuid PRIMARY KEY REFERENCES release_database_switches(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
 subject_id uuid NOT NULL,
 source_id uuid NOT NULL,
 source_provider_id text NOT NULL CHECK (source_provider_id <> ''),
 source_resource_id text NOT NULL CHECK (source_resource_id <> ''),
 target_id uuid NOT NULL CHECK (target_id <> source_id),
 target_resource_id text NOT NULL,
 restore_point timestamptz NOT NULL,
 plan_hash text NOT NULL CHECK (plan_hash ~ '^[0-9a-f]{64}$'),
 capacity_mode text NOT NULL CHECK (capacity_mode IN ('plan','replacement','reuse')),
 grace_seconds bigint NOT NULL CHECK (grace_seconds BETWEEN 0 AND 2592000),
 activated_at timestamptz,
 released_at timestamptz,
 CHECK ((capacity_mode = 'reuse') = (target_resource_id <> '')),
 CHECK ((capacity_mode = 'replacement') = (grace_seconds > 0)),
 CHECK (activated_at IS NULL OR released_at IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS switch_recovery_pending_target
 ON release_database_switch_recoveries(target_id)
 WHERE activated_at IS NULL AND released_at IS NULL;
CREATE INDEX IF NOT EXISTS switch_recovery_replacement_owner
 ON release_database_switch_recoveries(subject_id)
 WHERE capacity_mode = 'replacement' AND released_at IS NULL;
-- +goose Down
DROP TABLE IF EXISTS release_database_switch_recoveries;
