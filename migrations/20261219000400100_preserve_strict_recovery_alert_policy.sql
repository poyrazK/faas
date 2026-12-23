-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Legacy policy writers only update evaluate_at. Preserve strict mode and
-- let the strict evaluator pick up the newly edited policy at that time.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION managed_postgres_recovery_alert_legacy_policy_update() RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
BEGIN
    IF OLD.scheduled_evaluate_at IS NOT NULL
        AND NEW.scheduled_evaluate_at IS NOT DISTINCT FROM OLD.scheduled_evaluate_at
        AND NEW.evaluate_at <> 'infinity'::timestamptz THEN
        NEW.scheduled_evaluate_at := NEW.evaluate_at;
        NEW.evaluate_at := 'infinity'::timestamptz;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER managed_postgres_recovery_alert_legacy_policy_update
    BEFORE UPDATE OF evaluate_at ON managed_postgres_recovery_alert_policies
    FOR EACH ROW EXECUTE FUNCTION managed_postgres_recovery_alert_legacy_policy_update();

-- +goose Down
DROP TRIGGER managed_postgres_recovery_alert_legacy_policy_update ON managed_postgres_recovery_alert_policies;
DROP FUNCTION managed_postgres_recovery_alert_legacy_policy_update();
