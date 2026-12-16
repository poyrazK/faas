-- filename: 20261216163441140_guard_rollback_worker_compatibility.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_database_switches ADD COLUMN IF NOT EXISTS release_promotion_epoch timestamptz;

-- The epoch changes when traffic leaves and later returns to the same revision.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION database_switch_owns_release(uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM release_database_switches sw JOIN deployments d ON d.id = sw.target_deployment_id
        WHERE sw.id = $1 AND d.app_id = sw.app_id AND d.deleted_at IS NULL
          AND d.status = 'live' AND d.traffic_percent = 100
          AND greatest(d.promoted_at, d.rollout_completed_at) = sw.release_promotion_epoch
    )
$$;
-- +goose StatementEnd

-- Old apid replicas may still run the previous claim query during an upgrade.
-- Skip just the reserved switch so those replicas can keep working on legacy jobs.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_reserved_database_switch_lease() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.lease_token IS NOT NULL AND NEW.lease_token IS DISTINCT FROM OLD.lease_token
       AND current_setting('faas.database_switch_recovery_worker', true) IS DISTINCT FROM 'on'
       AND EXISTS (SELECT 1 FROM release_database_switch_recoveries WHERE switch_id = OLD.id)
    THEN
        RETURN NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER guard_reserved_database_switch_lease
    BEFORE UPDATE OF lease_token ON release_database_switches
    FOR EACH ROW EXECUTE FUNCTION guard_reserved_database_switch_lease();

-- Catch a stale worker that acquired a lease before the migration. The
-- upgraded worker writes the recovery activation in this same transaction.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_reserved_database_switch_activation() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    recovery_activated_at timestamptz;
BEGIN
    IF NEW.state = 'activated' AND OLD.state IS DISTINCT FROM NEW.state THEN
        SELECT activated_at INTO recovery_activated_at
        FROM release_database_switch_recoveries WHERE switch_id = NEW.id;
        IF FOUND AND (recovery_activated_at IS NULL OR NOT database_switch_owns_release(NEW.id)) THEN
            RAISE check_violation USING CONSTRAINT = 'guard_reserved_database_switch_activation',
                MESSAGE = 'the reserved database switch must own the live release and finalize its reservation';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER guard_reserved_database_switch_activation
    BEFORE UPDATE OF state ON managed_postgres_cutovers
    FOR EACH ROW EXECUTE FUNCTION guard_reserved_database_switch_activation();

-- Older checked rollback workers replace the entire receipt. Reject their
-- writes so any traffic changes made in the same transaction roll back.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION preserve_progressive_rollback() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.receipt->'progressive' = 'true'::jsonb
       AND NEW.receipt->'progressive' IS DISTINCT FROM 'true'::jsonb
    THEN
        RAISE check_violation USING CONSTRAINT = 'preserve_progressive_rollback',
            MESSAGE = 'cannot remove the progressive rollback mode';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER preserve_progressive_rollback
    BEFORE UPDATE OF receipt ON deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION preserve_progressive_rollback();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER preserve_progressive_rollback ON deployment_rollback_operations;
DROP FUNCTION preserve_progressive_rollback();
DROP TRIGGER guard_reserved_database_switch_activation ON managed_postgres_cutovers;
DROP FUNCTION guard_reserved_database_switch_activation();
DROP TRIGGER guard_reserved_database_switch_lease ON release_database_switches;
DROP FUNCTION guard_reserved_database_switch_lease();
DROP FUNCTION database_switch_owns_release(uuid);
ALTER TABLE release_database_switches DROP COLUMN release_promotion_epoch;
