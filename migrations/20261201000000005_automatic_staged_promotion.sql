-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE release_automation (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    mode text NOT NULL CHECK (mode IN ('disabled', 'enabled', 'paused')),
    generation bigint NOT NULL,
    after_revision bigint NOT NULL,
    deployment_id uuid,
    phase text NOT NULL DEFAULT '',
    blocker text NOT NULL DEFAULT '',
    message text NOT NULL DEFAULT '',
    next_check_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX release_automation_due_idx ON release_automation(next_check_at, app_id) WHERE mode = 'enabled';
ALTER TABLE deployment_promotion_receipts ADD COLUMN automatic boolean NOT NULL DEFAULT false,
    ADD COLUMN automatic_verify_after timestamptz NOT NULL DEFAULT '-infinity';
CREATE INDEX deployment_promotion_receipts_automatic_idx ON deployment_promotion_receipts(automatic_verify_after, accepted_at)
    WHERE automatic AND serving_verification->'production' IS NULL;

-- Serialize the pause with rollback admission and with forward traffic writes.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION pause_release_automation_for_rollback() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.scope = 'default' THEN
        UPDATE release_automation
        SET mode = 'paused', generation = generation + 1,
            phase = 'paused', blocker = 'rollback', message = 'Production rollback paused automatic promotion.'
        WHERE app_id = NEW.app_id AND mode = 'enabled';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER release_automation_checked_rollback
    AFTER INSERT ON deployment_rollback_operations
    FOR EACH ROW EXECUTE FUNCTION pause_release_automation_for_rollback();
CREATE TRIGGER release_automation_rollback_traffic
    AFTER UPDATE OF rollback_prepared_at, last_auto_rollback_at, status, traffic_percent ON deployments
    FOR EACH ROW
    WHEN ((NEW.rollback_prepared_at IS NOT NULL AND NEW.rollback_prepared_at IS DISTINCT FROM OLD.rollback_prepared_at)
       OR (NEW.last_auto_rollback_at IS NOT NULL AND NEW.last_auto_rollback_at IS DISTINCT FROM OLD.last_auto_rollback_at)
       OR (NEW.status = 'live' AND NEW.traffic_percent = 100
           AND OLD.traffic_percent = 0 AND OLD.serving_ended_at IS NOT NULL))
    EXECUTE FUNCTION pause_release_automation_for_rollback();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_automation_checked_rollback ON deployment_rollback_operations;
DROP TRIGGER release_automation_rollback_traffic ON deployments;
DROP FUNCTION pause_release_automation_for_rollback();
DROP INDEX deployment_promotion_receipts_automatic_idx;
ALTER TABLE deployment_promotion_receipts DROP COLUMN automatic_verify_after, DROP COLUMN automatic;
DROP TABLE release_automation;
