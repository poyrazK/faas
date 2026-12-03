-- migration-compat: expand
-- filename: 20261203090843325_release_event_window_cutover.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- Sample acceptance time inside the fence, even in a long-lived publish transaction.
ALTER TABLE event_fanout_outbox ALTER COLUMN created_at SET DEFAULT clock_timestamp();

CREATE FUNCTION lock_release_event_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE owner uuid;
DECLARE serving uuid;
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
    WHERE a.id = NEW.app_id AND (
        EXISTS (SELECT 1 FROM deployment_event_subscription_intents i
            WHERE i.app_id = a.id AND i.release_config IS NOT NULL)
        OR EXISTS (SELECT 1 FROM release_event_windows w WHERE w.app_id = a.id AND w.closed_at IS NULL)
    );
    IF FOUND THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('canary-event-loss:' || owner::text, 0));
        IF NOT EXISTS (SELECT 1 FROM release_event_windows w WHERE w.app_id = NEW.app_id AND w.closed_at IS NULL) THEN
            -- When the first declaration is deployed, capture a predecessor
            -- that was already serving before the traffic changes. Only an
            -- undeclared release can be seeded here without starting a watch.
            serving := full_production_event_release(NEW.app_id);
            IF serving IS NOT NULL AND NOT EXISTS (
                SELECT 1 FROM deployment_event_subscription_intents i
                WHERE i.deployment_id = serving AND i.release_config IS NOT NULL
            ) THEN
                INSERT INTO release_event_windows (app_id, deployment_id, opened_at)
                VALUES (NEW.app_id, serving, clock_timestamp());
            END IF;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER release_event_change_fence
    BEFORE INSERT OR UPDATE OF status, traffic_percent, rollout_state, deleted_at ON deployments
    FOR EACH ROW EXECUTE FUNCTION lock_release_event_change();

-- Observe the final traffic roster and include releases that left
-- subscriptions alone. A declared release opens its window after its
-- subscription intent has settled.
CREATE FUNCTION record_release_event_window() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE serving uuid;
DECLARE prior release_event_windows%ROWTYPE;
DECLARE boundary timestamptz;
BEGIN
    IF NEW.scope NOT IN ('', 'default', 'production') THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NEW.status <> 'live' THEN
            RETURN NULL;
        END IF;
    ELSIF (NEW.status <> 'live' AND OLD.status <> 'live') OR
        (OLD.status, OLD.traffic_percent, OLD.rollout_state, OLD.deleted_at)
            IS NOT DISTINCT FROM (NEW.status, NEW.traffic_percent, NEW.rollout_state, NEW.deleted_at) THEN
        RETURN NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM release_event_windows w WHERE w.app_id = NEW.app_id AND w.closed_at IS NULL)
       AND NOT EXISTS (SELECT 1 FROM deployment_event_subscription_intents i
           WHERE i.app_id = NEW.app_id AND i.release_config IS NOT NULL) THEN
        RETURN NULL;
    END IF;
    serving := full_production_event_release(NEW.app_id);
    IF serving IS NULL OR EXISTS (
        SELECT 1 FROM deployment_event_subscription_intents i
        WHERE i.deployment_id = serving AND i.release_config IS NOT NULL AND i.status <> 'activated'
    ) THEN
        RETURN NULL;
    END IF;
    SELECT * INTO prior FROM release_event_windows WHERE app_id = NEW.app_id AND closed_at IS NULL FOR UPDATE;
    IF prior.deployment_id = serving THEN
        RETURN NULL;
    END IF;
    boundary := greatest(clock_timestamp(), prior.opened_at);
    UPDATE release_event_windows SET closed_at = boundary, replacement_deployment_id = serving
    WHERE id = prior.id;
    INSERT INTO release_event_windows (app_id, deployment_id, previous_deployment_id, opened_at)
    VALUES (NEW.app_id, serving, prior.deployment_id, boundary);
    RETURN NULL;
END;
$$;
CREATE CONSTRAINT TRIGGER release_event_window_cutover
    AFTER INSERT OR UPDATE OF status, traffic_percent, rollout_state, deleted_at ON deployments
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION record_release_event_window();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_window_cutover ON deployments;
DROP FUNCTION record_release_event_window();
DROP TRIGGER release_event_change_fence ON deployments;
DROP FUNCTION lock_release_event_change();
ALTER TABLE event_fanout_outbox ALTER COLUMN created_at SET DEFAULT now();
-- +goose StatementEnd
