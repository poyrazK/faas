-- filename: 20261216190816582_isolate_rollback_upgrade_work.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE deployment_rollback_operations ADD COLUMN rollback_health_after timestamptz;
UPDATE deployment_rollback_operations
SET rollback_health_after = production_verify_after, production_verify_after = NULL
WHERE status = 'complete' AND production_verify_after IS NOT NULL AND receipt ? 'verification';
CREATE INDEX deployment_rollback_operations_health_due
    ON deployment_rollback_operations (rollback_health_after, id)
    WHERE status = 'complete' AND rollback_health_after IS NOT NULL;

ALTER TABLE gateway_traffic_runtime_observations ADD COLUMN progressive_rollback_boot uuid;

-- A timestamp comparison can establish that a publication happened during the
-- fence. It cannot identify its publisher. Drop inferred ownership for any
-- still-fenced legacy switches that an earlier catalog may have stamped.
DROP TRIGGER capture_legacy_database_switch_promotion ON release_database_switches;
UPDATE release_database_switches sw SET release_promotion_epoch = NULL
FROM apps a
WHERE sw.app_id = a.id AND a.managed_postgres_admission_cutover_id = sw.cutover_id
  AND sw.activated_at IS NULL AND sw.phase IN ('switching', 'aborting')
  AND sw.release_promotion_epoch IS NOT NULL AND cardinality(sw.undone_deployment_ids) > 0
  AND NOT EXISTS (SELECT FROM release_database_switch_recoveries WHERE switch_id = sw.id)
  AND NOT EXISTS (SELECT FROM managed_postgres_cutovers c WHERE c.id = sw.cutover_id AND c.state = 'activated');

-- Old workers can finish preparing an existing switch. Take over before
-- publication or compensation, where release ownership must be durable.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_reserved_database_switch_lease() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.lease_token IS NOT NULL AND NEW.lease_token IS DISTINCT FROM OLD.lease_token
       AND current_setting('faas.database_switch_recovery_worker', true) IS DISTINCT FROM 'on'
       AND (EXISTS (SELECT FROM release_database_switch_recoveries WHERE switch_id = OLD.id)
            OR (OLD.phase IN ('switching', 'aborting') AND cardinality(OLD.undone_deployment_ids) > 0))
    THEN
        RETURN NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- An old worker might already hold the lease. Only the current lease holder
-- using the atomic publication path may route the fenced rollback target.
-- +goose StatementBegin
CREATE FUNCTION guard_database_switch_release_publication() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    switch_lease text;
    lease_expires timestamptz;
    switch_phase text;
    cutover_state text;
BEGIN
    IF NEW.status <> 'live' OR NEW.traffic_percent <= 0 OR NEW.deleted_at IS NOT NULL
       OR (OLD.status = 'live' AND OLD.traffic_percent = NEW.traffic_percent
           AND OLD.deleted_at IS NULL AND greatest(OLD.promoted_at, OLD.rollout_completed_at)
               IS NOT DISTINCT FROM greatest(NEW.promoted_at, NEW.rollout_completed_at))
    THEN
        RETURN NEW;
    END IF;

    SELECT sw.lease_token, sw.lease_until, sw.phase, c.state
      INTO switch_lease, lease_expires, switch_phase, cutover_state
    FROM apps a JOIN release_database_switches sw ON sw.app_id = a.id
    JOIN managed_postgres_cutovers c ON c.id = sw.cutover_id
    WHERE a.id = NEW.app_id AND a.managed_postgres_admission_cutover_id = c.id
      AND sw.target_deployment_id = NEW.id AND cardinality(sw.undone_deployment_ids) > 0
    FOR SHARE OF c;
    IF FOUND AND cutover_state <> 'activated'
       AND (cutover_state IN ('cancelling', 'cancelled') OR switch_phase <> 'switching'
            OR switch_lease IS NULL OR lease_expires IS NULL OR lease_expires <= clock_timestamp()
            OR switch_lease IS DISTINCT FROM current_setting('faas.database_switch_publisher', true))
    THEN
        RAISE check_violation USING CONSTRAINT = 'guard_database_switch_release_publication',
            MESSAGE = 'the fenced rollback target must be published by its database switch';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER guard_database_switch_release_publication
    BEFORE UPDATE OF status, traffic_percent, promoted_at, rollout_completed_at ON deployments
    FOR EACH ROW EXECUTE FUNCTION guard_database_switch_release_publication();

-- Protect both ends of the old worker's crash window. An ambiguous release
-- can neither activate a restored database nor reopen traffic on the source.
-- +goose StatementBegin
CREATE FUNCTION guard_database_switch_cutover_release() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state = OLD.state THEN
        RETURN NEW;
    END IF;

    IF NEW.state = 'activated' AND EXISTS (
        SELECT FROM release_database_switches sw
        WHERE sw.app_id = NEW.app_id AND sw.cutover_id = NEW.id
          AND cardinality(sw.undone_deployment_ids) > 0 AND NOT database_switch_owns_release(sw.id)
    ) THEN
        RAISE check_violation USING CONSTRAINT = 'guard_database_switch_release_activation',
            MESSAGE = 'database switch must own the published release before activating the database';
    END IF;
    IF NEW.state IN ('cancelling', 'cancelled') AND EXISTS (
        SELECT FROM release_database_switches sw
        JOIN apps a ON a.id = sw.app_id
        JOIN deployments d ON d.id = sw.target_deployment_id AND d.app_id = a.id
        WHERE sw.app_id = NEW.app_id AND sw.cutover_id = NEW.id AND cardinality(sw.undone_deployment_ids) > 0
          AND a.status <> 'deleted' AND a.managed_postgres_admission_cutover_id = NEW.id
          AND d.deleted_at IS NULL AND d.status = 'live' AND d.traffic_percent > 0
          AND (greatest(d.promoted_at, d.rollout_completed_at) < a.managed_postgres_admission_fenced_at) IS NOT TRUE
    ) THEN
        RAISE check_violation USING CONSTRAINT = 'guard_database_switch_cancellation',
            MESSAGE = 'the rollback target still serves and cancellation cannot lift the database fence';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER guard_database_switch_cutover_release
    BEFORE UPDATE OF state ON managed_postgres_cutovers
    FOR EACH ROW EXECUTE FUNCTION guard_database_switch_cutover_release();

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TRIGGER guard_database_switch_cutover_release ON managed_postgres_cutovers;
DROP FUNCTION guard_database_switch_cutover_release();
DROP TRIGGER guard_database_switch_release_publication ON deployments;
DROP FUNCTION guard_database_switch_release_publication();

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

CREATE TRIGGER capture_legacy_database_switch_promotion
    BEFORE UPDATE OF lease_token, release_switched_at ON release_database_switches
    FOR EACH ROW EXECUTE FUNCTION capture_legacy_database_switch_promotion();

ALTER TABLE gateway_traffic_runtime_observations DROP COLUMN progressive_rollback_boot;
DROP INDEX deployment_rollback_operations_health_due;
UPDATE deployment_rollback_operations SET production_verify_after = rollback_health_after
WHERE rollback_health_after IS NOT NULL;
ALTER TABLE deployment_rollback_operations DROP COLUMN rollback_health_after;
