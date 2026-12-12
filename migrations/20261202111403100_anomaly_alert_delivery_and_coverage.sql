-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE alert_deferred_fires
    ADD COLUMN IF NOT EXISTS ordinary_due_at timestamptz,
    ADD COLUMN IF NOT EXISTS leased_until timestamptz;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('alert_deferred_fires_dispatch_due_idx') AND NOT indisvalid) THEN
        -- A cancelled concurrent build leaves an invalid index behind.
        EXECUTE 'DROP INDEX alert_deferred_fires_dispatch_due_idx';
    END IF;
END
$$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS alert_deferred_fires_dispatch_due_idx
    ON alert_deferred_fires (COALESCE(ordinary_due_at, next_attempt_at));

ALTER TABLE alert_rules
    ADD COLUMN IF NOT EXISTS observation_started_at timestamptz,
    ADD COLUMN IF NOT EXISTS observation_ended_at timestamptz,
    ADD COLUMN IF NOT EXISTS observation_interval_seconds integer NOT NULL DEFAULT 60,
    ADD COLUMN IF NOT EXISTS observation_schedule_at timestamptz;

-- The previous apid omits the session fields on creates and edits.
-- Apply its mode and condition changes before new meterd reads coverage.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION alert_rules_track_legacy_observation_session() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE condition_changed boolean;
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.observe_only AND NEW.observation_enabled AND NEW.observation_started_at IS NULL THEN
            NEW.observation_started_at = NEW.updated_at;
        END IF;
        RETURN NEW;
    END IF;

    IF (NEW.observation_started_at, NEW.observation_ended_at, NEW.observation_schedule_at)
         IS DISTINCT FROM (OLD.observation_started_at, OLD.observation_ended_at, OLD.observation_schedule_at) THEN
        RETURN NEW;
    END IF;

    condition_changed := (NEW.metric, NEW.comparison, NEW.threshold, NEW.window_spec, NEW.environment_scope)
        IS DISTINCT FROM (OLD.metric, OLD.comparison, OLD.threshold, OLD.window_spec, OLD.environment_scope);
    IF NEW.observe_only AND NEW.observation_enabled
         AND (NOT OLD.observe_only OR NOT OLD.observation_enabled OR condition_changed) THEN
        NEW.observation_started_at = NEW.updated_at;
    ELSIF OLD.observe_only AND (NOT NEW.observe_only OR condition_changed) THEN
        NEW.observation_started_at = NULL;
    ELSIF OLD.observe_only AND OLD.observation_enabled AND NOT NEW.observation_enabled THEN
        NEW.observation_ended_at = NEW.updated_at;
        RETURN NEW;
    ELSE
        RETURN NEW;
    END IF;

    NEW.observation_ended_at = NULL;
    NEW.observation_schedule_at = NULL;
    IF OLD.observe_only THEN
        DELETE FROM alert_observation_checks WHERE rule_id = OLD.id;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER alert_rules_track_legacy_observation_session
    BEFORE INSERT OR UPDATE OF observe_only, observation_enabled, metric, comparison, threshold, window_spec, environment_scope
    ON alert_rules FOR EACH ROW EXECUTE FUNCTION alert_rules_track_legacy_observation_session();

-- +goose StatementBegin
DO $$
DECLARE affected integer;
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        UPDATE alert_rules r
           SET observation_started_at = COALESCE(
                   (SELECT min(evaluated_at) FROM alert_observation_checks WHERE rule_id = r.id), r.updated_at),
               observation_ended_at = CASE WHEN NOT r.observation_enabled THEN r.updated_at END
         WHERE r.id IN (SELECT id FROM alert_rules WHERE observe_only AND observation_started_at IS NULL ORDER BY id LIMIT 1000)
           AND r.observe_only AND r.observation_started_at IS NULL;
        GET DIAGNOSTICS affected = ROW_COUNT;
        COMMIT;
        EXIT WHEN affected = 0;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_channel_stand_downs'::regclass
                   AND conname = 'alert_channel_stand_downs_reason_v2_check') THEN
        ALTER TABLE alert_channel_stand_downs ADD CONSTRAINT alert_channel_stand_downs_reason_v2_check
            CHECK (reason IN ('disabled', 'not_released', 'app_deleted', 'deleted', 'route_changed')) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE alert_channel_stand_downs VALIDATE CONSTRAINT alert_channel_stand_downs_reason_v2_check;
ALTER TABLE alert_channel_stand_downs DROP CONSTRAINT IF EXISTS alert_channel_stand_downs_reason_check;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

DELETE FROM alert_channel_stand_downs WHERE reason = 'route_changed';
ALTER TABLE alert_channel_stand_downs
    DROP CONSTRAINT alert_channel_stand_downs_reason_v2_check,
    ADD CONSTRAINT alert_channel_stand_downs_reason_check
        CHECK (reason IN ('disabled', 'not_released', 'app_deleted', 'deleted'));

DROP TRIGGER alert_rules_track_legacy_observation_session ON alert_rules;
DROP FUNCTION alert_rules_track_legacy_observation_session();
ALTER TABLE alert_rules
    DROP COLUMN observation_schedule_at,
    DROP COLUMN observation_interval_seconds,
    DROP COLUMN observation_ended_at,
    DROP COLUMN observation_started_at;

DELETE FROM alert_deferred_fires WHERE ordinary_due_at IS NOT NULL;
DROP INDEX CONCURRENTLY alert_deferred_fires_dispatch_due_idx;
ALTER TABLE alert_deferred_fires DROP COLUMN leased_until, DROP COLUMN ordinary_due_at;

RESET lock_timeout;
