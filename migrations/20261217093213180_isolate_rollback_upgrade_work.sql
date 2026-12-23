-- filename: 20261217093213180_isolate_rollback_upgrade_work.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Old workers can finish preparing an existing switch. Take over before
-- publication, compensation or serving verification.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_reserved_database_switch_lease() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.lease_token IS NOT NULL AND NEW.lease_token IS DISTINCT FROM OLD.lease_token
       AND current_setting('faas.database_switch_recovery_worker', true) IS DISTINCT FROM 'on'
       AND (EXISTS (SELECT FROM release_database_switch_recoveries WHERE switch_id = OLD.id)
            OR (OLD.phase IN ('switching', 'aborting') AND cardinality(OLD.undone_deployment_ids) > 0)
            OR OLD.health_status = 'checking')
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
CREATE OR REPLACE FUNCTION guard_database_switch_release_publication() RETURNS trigger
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
CREATE OR REPLACE TRIGGER guard_database_switch_release_publication
    BEFORE UPDATE OF status, traffic_percent, promoted_at, rollout_completed_at ON deployments
    FOR EACH ROW EXECUTE FUNCTION guard_database_switch_release_publication();

-- Protect both ends of the old worker's crash window. An ambiguous release
-- can neither activate a restored database nor reopen traffic on the source.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_database_switch_cutover_release() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    owner_delete_pending boolean;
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
    IF NEW.state IN ('cancelling', 'cancelled') THEN
        SELECT coalesce(o.deleted_pending OR
            ((o.personal_org OR NOT coalesce(o.resource_ownership_enabled, false)) AND owner.status = 'deleted_pending'), false)
          INTO owner_delete_pending
        FROM release_database_switches sw
        JOIN apps a ON a.id = sw.app_id
        JOIN deployments d ON d.id = sw.target_deployment_id AND d.app_id = a.id
        LEFT JOIN orgs o ON o.id = a.org_id
        LEFT JOIN accounts owner ON owner.id = a.account_id
        WHERE sw.app_id = NEW.app_id AND sw.cutover_id = NEW.id AND cardinality(sw.undone_deployment_ids) > 0
          AND a.status <> 'deleted' AND a.managed_postgres_admission_cutover_id = NEW.id
          AND d.deleted_at IS NULL AND d.status = 'live' AND d.traffic_percent > 0
          AND (greatest(d.promoted_at, d.rollout_completed_at) < a.managed_postgres_admission_fenced_at) IS NOT TRUE;
        IF FOUND THEN
            -- Owner cleanup shares one UPDATE across apps, including on
            -- older workers. Leave only the unsafe row in place.
            IF owner_delete_pending THEN
                RETURN NULL;
            END IF;
            RAISE check_violation USING CONSTRAINT = 'guard_database_switch_cancellation',
                MESSAGE = 'the rollback target still serves and cancellation cannot lift the database fence';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER guard_database_switch_cutover_release
    BEFORE UPDATE OF state ON managed_postgres_cutovers
    FOR EACH ROW EXECUTE FUNCTION guard_database_switch_cutover_release();

-- These trigger definitions hold write locks on the two tables through
-- commit. If legacy traffic is already published, roll back the migration
-- and let the running worker finish activation or compensation before retry.
-- A legacy release_switched_at checkpoint does not identify its publisher.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT FROM release_database_switches sw
        JOIN managed_postgres_cutovers c ON c.id = sw.cutover_id AND c.app_id = sw.app_id
        JOIN apps a ON a.id = sw.app_id AND a.managed_postgres_admission_cutover_id = c.id
        JOIN deployments d ON d.id = sw.target_deployment_id AND d.app_id = a.id
        WHERE sw.phase IN ('switching', 'aborting') AND cardinality(sw.undone_deployment_ids) > 0
          AND c.state NOT IN ('activated', 'cancelled') AND a.status <> 'deleted'
          AND d.deleted_at IS NULL AND d.status = 'live' AND d.traffic_percent > 0
          AND (greatest(d.promoted_at, d.rollout_completed_at) < a.managed_postgres_admission_fenced_at) IS NOT TRUE
          AND NOT database_switch_owns_release(sw.id)
    ) THEN
        RAISE object_not_in_prerequisite_state USING CONSTRAINT = 'legacy_database_switch_release_pending',
            MESSAGE = 'a legacy database rollback is still publishing its release',
            HINT = 'Keep the existing rollback workers running and retry the migration after the database rollback finishes activation or compensation.';
    END IF;
END;
$$;
-- +goose StatementEnd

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
