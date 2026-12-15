-- migration-compat: expand
-- filename: 20261205142239060_cumulative_canary_event_loss_triggers.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION capture_canary_event_loss_receipt() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF coalesce(NEW.payload->>'environmentid', '') <> '' THEN
        RETURN NULL;
    END IF;
    -- Start and final cutover take the exclusive side of this fence.
    PERFORM pg_advisory_xact_lock_shared(hashtextextended('canary-event-loss:' || NEW.account_id::text, 0));
    INSERT INTO canary_event_loss_pending (deployment_id, outbox_id)
    SELECT o.deployment_id, NEW.id
    FROM canary_event_loss_observations o
    WHERE o.account_id = NEW.account_id AND o.stale_reason = ''
      AND event_app_in_producer_reach(NEW.account_id, NEW.payload->>'producer', o.app_id::text)
    FOR KEY SHARE OF o
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;
CREATE OR REPLACE TRIGGER capture_canary_event_loss_receipt AFTER INSERT ON event_fanout_outbox
    FOR EACH ROW EXECUTE FUNCTION capture_canary_event_loss_receipt();

CREATE OR REPLACE FUNCTION invalidate_canary_event_loss_matchers() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF (NOT OLD.enabled AND NOT NEW.enabled) OR
           (OLD.enabled, OLD.account_id, OLD.app_id, OLD.source, OLD.type, OLD.filter, OLD.schema_versions)
               IS NOT DISTINCT FROM
           (NEW.enabled, NEW.account_id, NEW.app_id, NEW.source, NEW.type, NEW.filter, NEW.schema_versions) THEN
            RETURN NULL;
        END IF;
    END IF;
    IF TG_OP <> 'INSERT' AND OLD.enabled AND OLD.deployment_scope = '' THEN
        UPDATE canary_event_loss_observations SET stale_reason = 'subscriptions_changed'
        WHERE app_id = OLD.app_id AND stale_reason = '';
    END IF;
    IF TG_OP <> 'DELETE' AND NEW.enabled AND NEW.deployment_scope = '' THEN
        UPDATE canary_event_loss_observations SET stale_reason = 'subscriptions_changed'
        WHERE app_id = NEW.app_id AND stale_reason = '';
    END IF;
    RETURN NULL;
END;
$$;
CREATE OR REPLACE TRIGGER invalidate_canary_event_loss_matchers
    AFTER INSERT OR DELETE OR UPDATE OF enabled, account_id, app_id, source, type, filter, schema_versions ON event_subscriptions
    FOR EACH ROW EXECUTE FUNCTION invalidate_canary_event_loss_matchers();

CREATE OR REPLACE FUNCTION close_canary_event_loss_observation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM canary_event_loss_observations WHERE deployment_id = NEW.id;
    RETURN NULL;
END;
$$;
CREATE OR REPLACE TRIGGER close_canary_event_loss_observation
    AFTER UPDATE OF status, rollout_state, deleted_at ON deployments
    FOR EACH ROW
    WHEN (OLD.canary_total_steps > 0 AND OLD.status = 'live' AND OLD.rollout_state IN ('pending', 'rolling_out')
          AND (NEW.status <> 'live' OR NEW.rollout_state NOT IN ('pending', 'rolling_out') OR NEW.deleted_at IS NOT NULL))
    EXECUTE FUNCTION close_canary_event_loss_observation();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER close_canary_event_loss_observation ON deployments;
DROP FUNCTION close_canary_event_loss_observation();
DROP TRIGGER invalidate_canary_event_loss_matchers ON event_subscriptions;
DROP FUNCTION invalidate_canary_event_loss_matchers();
DROP TRIGGER capture_canary_event_loss_receipt ON event_fanout_outbox;
DROP FUNCTION capture_canary_event_loss_receipt();
-- +goose StatementEnd
