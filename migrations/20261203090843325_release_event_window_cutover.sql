-- migration-compat: expand
-- filename: 20261203090843325_release_event_window_cutover.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- Sample acceptance time inside the fence, even in a long-lived publish transaction.
ALTER TABLE event_fanout_outbox ALTER COLUMN created_at SET DEFAULT clock_timestamp();

CREATE FUNCTION lock_release_event_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE owner uuid;
BEGIN
    IF NEW.scope NOT IN ('', 'default', 'production') THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NEW.status <> 'live' THEN
            RETURN NEW;
        END IF;
    ELSIF (NEW.status <> 'live' AND OLD.status <> 'live') OR
        (OLD.status, OLD.traffic_percent, OLD.rollout_state, OLD.deleted_at)
            IS NOT DISTINCT FROM (NEW.status, NEW.traffic_percent, NEW.rollout_state, NEW.deleted_at) THEN
        RETURN NEW;
    END IF;
    SELECT a.account_id INTO owner FROM apps a
    WHERE a.id = NEW.app_id AND EXISTS (
        SELECT 1 FROM deployment_event_subscription_intents i WHERE i.app_id = a.id AND i.release_config IS NOT NULL
    );
    IF FOUND THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('canary-event-loss:' || owner::text, 0));
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER release_event_change_fence
    BEFORE INSERT OR UPDATE OF status, traffic_percent, rollout_state, deleted_at ON deployments
    FOR EACH ROW EXECUTE FUNCTION lock_release_event_change();

-- The existing deferred activation settles the intent after applying its
-- subscriptions. This trigger tracks the actual subscription owner changes.
CREATE FUNCTION record_release_event_window() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE prior release_event_windows%ROWTYPE;
DECLARE boundary timestamptz;
BEGIN
    IF NEW.status <> 'activated' THEN
        RETURN NULL;
    END IF;
    SELECT * INTO prior FROM release_event_windows WHERE app_id = NEW.app_id AND closed_at IS NULL FOR UPDATE;
    IF prior.deployment_id = NEW.deployment_id THEN
        RETURN NULL;
    END IF;
    boundary := greatest(clock_timestamp(), prior.opened_at);
    UPDATE release_event_windows SET closed_at = boundary, replacement_deployment_id = NEW.deployment_id
    WHERE id = prior.id;
    -- A legacy ID-only activation can end an interval. Wait for a new
    -- full declaration before opening a recoverable interval again.
    IF NEW.release_config IS NOT NULL THEN
        INSERT INTO release_event_windows (app_id, deployment_id, previous_deployment_id, opened_at)
        VALUES (NEW.app_id, NEW.deployment_id, prior.deployment_id, boundary);
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER release_event_window AFTER UPDATE OF status ON deployment_event_subscription_intents
    FOR EACH ROW EXECUTE FUNCTION record_release_event_window();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_window ON deployment_event_subscription_intents;
DROP FUNCTION record_release_event_window();
DROP TRIGGER release_event_change_fence ON deployments;
DROP FUNCTION lock_release_event_change();
ALTER TABLE event_fanout_outbox ALTER COLUMN created_at SET DEFAULT now();
-- +goose StatementEnd
