-- migration-compat: expand
-- filename: 20261130160000000_release_event_recovery.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE release_event_windows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    previous_deployment_id uuid,
    opened_at timestamptz NOT NULL,
    closed_at timestamptz,
    replacement_deployment_id uuid,
    CHECK ((closed_at IS NULL) = (replacement_deployment_id IS NULL)),
    CHECK (closed_at IS NULL OR closed_at >= opened_at)
);
CREATE UNIQUE INDEX release_event_windows_open_idx ON release_event_windows(app_id) WHERE closed_at IS NULL;
CREATE INDEX release_event_windows_deployment_idx ON release_event_windows(deployment_id, opened_at DESC);

-- Seed the subscription owner only. No recovery window is inferred for
-- a cutover that happened before the acceptance fence was installed.
INSERT INTO release_event_windows (app_id, deployment_id, opened_at)
SELECT DISTINCT ON (d.app_id) d.app_id, d.id, clock_timestamp()
FROM deployments d JOIN deployment_event_subscription_intents i ON i.deployment_id = d.id
WHERE i.status = 'activated' AND i.release_config IS NOT NULL AND d.status = 'live'
  AND d.deleted_at IS NULL AND d.traffic_percent = 100 AND d.scope IN ('', 'default', 'production')
  AND (d.canary_total_steps = 0 OR d.rollout_state = 'complete')
ORDER BY d.app_id, (d.scope = 'production') DESC, d.created_at DESC, d.id;

-- Lock before the existing event trigger reads the original subscription
-- snapshot. Both triggers run in name order at BEFORE INSERT.
CREATE FUNCTION lock_release_event_acceptance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind = 'event.published' AND NEW.subject IS NOT NULL THEN
        PERFORM pg_advisory_xact_lock_shared(hashtextextended('canary-event-loss:' || NEW.subject::text, 0));
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER event_release_acceptance_fence BEFORE INSERT ON events
    FOR EACH ROW EXECUTE FUNCTION lock_release_event_acceptance();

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
DROP TRIGGER event_release_acceptance_fence ON events;
DROP FUNCTION lock_release_event_acceptance();
ALTER TABLE event_fanout_outbox ALTER COLUMN created_at SET DEFAULT now();
DROP TABLE release_event_windows;
-- +goose StatementEnd
