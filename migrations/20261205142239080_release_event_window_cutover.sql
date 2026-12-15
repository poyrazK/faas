-- migration-compat: expand
-- filename: 20261205142239080_release_event_window_cutover.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- Sample acceptance time inside the fence, even in a long-lived publish transaction.
ALTER TABLE event_fanout_outbox ALTER COLUMN created_at SET DEFAULT clock_timestamp();

CREATE OR REPLACE FUNCTION lock_release_event_cutover(application uuid) RETURNS void LANGUAGE plpgsql AS $$
DECLARE owner uuid;
DECLARE serving uuid;
BEGIN
    SELECT a.account_id INTO owner FROM apps a
    WHERE a.id = application AND (
        EXISTS (SELECT 1 FROM deployment_event_subscription_intents i
            WHERE i.app_id = a.id AND i.release_config IS NOT NULL)
        OR EXISTS (SELECT 1 FROM release_event_windows w WHERE w.app_id = a.id AND w.closed_at IS NULL)
    );
    IF FOUND THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('canary-event-loss:' || owner::text, 0));
        IF NOT EXISTS (SELECT 1 FROM release_event_windows w WHERE w.app_id = application AND w.closed_at IS NULL) THEN
            -- When the first declaration is deployed, capture a predecessor
            -- that was already serving before the traffic changes. Only an
            -- undeclared release can be seeded here without starting a watch.
            serving := full_production_event_release(application);
            IF serving IS NOT NULL AND NOT EXISTS (
                SELECT 1 FROM deployment_event_subscription_intents i
                WHERE i.deployment_id = serving AND i.release_config IS NOT NULL
            ) THEN
                INSERT INTO release_event_windows (app_id, deployment_id, opened_at)
                VALUES (application, serving, clock_timestamp());
            END IF;
        END IF;
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION lock_release_event_change() RETURNS trigger LANGUAGE plpgsql AS $$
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
    PERFORM lock_release_event_cutover(NEW.app_id);
    RETURN NEW;
END;
$$;
CREATE OR REPLACE TRIGGER release_event_change_fence
    BEFORE INSERT OR UPDATE OF status, traffic_percent, rollout_state, deleted_at ON deployments
    FOR EACH ROW EXECUTE FUNCTION lock_release_event_change();

-- Retain the last full release across traffic splits. End its window as soon
-- as it stops serving, even when there is no full replacement.
CREATE OR REPLACE FUNCTION reconcile_release_event_window(application uuid, graph_changed boolean) RETURNS void LANGUAGE plpgsql AS $$
DECLARE serving deployments%ROWTYPE;
DECLARE prior release_event_windows%ROWTYPE;
DECLARE boundary timestamptz;
DECLARE checked_rollback uuid;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM release_event_windows w WHERE w.app_id = application AND w.closed_at IS NULL)
       AND NOT EXISTS (SELECT 1 FROM deployment_event_subscription_intents i
           WHERE i.app_id = application AND i.release_config IS NOT NULL) THEN
        RETURN;
    END IF;
    SELECT d.* INTO serving FROM deployments d WHERE d.id = full_production_event_release(application);
    SELECT * INTO prior FROM release_event_windows
    WHERE app_id = application AND closed_at IS NULL FOR UPDATE;
    IF prior.deployment_id = serving.id THEN
        RETURN;
    END IF;
    IF serving.id IS NULL THEN
        IF prior.id IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM production_event_releases(application) r WHERE r.deployment_id = prior.deployment_id
        ) THEN
            UPDATE release_event_windows SET closed_at = greatest(clock_timestamp(), prior.opened_at)
            WHERE id = prior.id;
        END IF;
        RETURN;
    END IF;
    IF graph_changed THEN
        PERFORM apply_event_subscription_release(serving);
    END IF;
    IF EXISTS (
        SELECT 1 FROM deployment_event_subscription_intents i
        WHERE i.deployment_id = serving.id AND i.release_config IS NOT NULL AND i.status <> 'activated'
    ) THEN
        RETURN;
    END IF;
    boundary := greatest(clock_timestamp(), prior.opened_at);
    IF prior.id IS NOT NULL THEN
        IF graph_changed AND serving.id = prior.previous_deployment_id THEN
            SELECT r.id INTO checked_rollback
            FROM apps a JOIN project_release_sets r ON r.project_id = a.project_id AND r.account_id = a.account_id
            JOIN project_release_members source ON source.release_id = r.rollback_source_release_id
                AND source.app_id = a.id AND source.deployment_id = serving.id
            JOIN project_release_members replaced ON replaced.release_id = r.rollback_previous_release_id
                AND replaced.app_id = a.id AND replaced.deployment_id = prior.deployment_id
            WHERE a.id = application AND r.environment_slug = 'production' AND r.active;
        END IF;
        UPDATE release_event_windows SET closed_at = boundary, replacement_deployment_id = serving.id
        WHERE id = prior.id;
    ELSE
        SELECT * INTO prior FROM release_event_windows WHERE app_id = application
        ORDER BY opened_at DESC, id DESC LIMIT 1;
    END IF;
    INSERT INTO release_event_windows (app_id, deployment_id, previous_deployment_id, checked_project_rollback_id, opened_at)
    VALUES (application, serving.id, CASE WHEN prior.deployment_id <> serving.id THEN prior.deployment_id END, checked_rollback, boundary);
END;
$$;

CREATE OR REPLACE FUNCTION record_release_event_window() RETURNS trigger LANGUAGE plpgsql AS $$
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
    PERFORM reconcile_release_event_window(NEW.app_id, false);
    RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS release_event_window_cutover ON deployments;
CREATE CONSTRAINT TRIGGER release_event_window_cutover
    AFTER INSERT OR UPDATE OF status, traffic_percent, rollout_state, deleted_at ON deployments
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION record_release_event_window();

CREATE OR REPLACE FUNCTION reconcile_production_graph_event_windows(project uuid, owner uuid) RETURNS void LANGUAGE plpgsql AS $$
DECLARE application uuid;
BEGIN
    FOR application IN
        SELECT a.id FROM apps a
        WHERE a.project_id = project AND a.account_id = owner
          AND a.status <> 'deleted' AND coalesce(a.preview_of_slug, '') = ''
        -- Free subscription slots before admitting increases.
        ORDER BY coalesce((
            SELECT coalesce(jsonb_array_length(i.release_config->'subscriptions'), (
                       SELECT count(*) FROM event_subscriptions s
                       WHERE s.app_id = a.id AND s.deployment_scope = '' AND s.id = ANY(i.declared_subscription_ids)
                   )) - (
                       SELECT count(*) FROM event_subscriptions s
                       WHERE s.app_id = a.id AND s.deployment_scope = '' AND s.enabled
                   )
            FROM deployment_event_subscription_intents i
            LEFT JOIN release_event_windows w ON w.app_id = a.id AND w.closed_at IS NULL
            WHERE i.deployment_id = full_production_event_release(a.id)
              AND i.deployment_id IS DISTINCT FROM w.deployment_id
              AND (i.release_config IS NOT NULL OR i.status <> 'prepared')
        ), 0), a.id
    LOOP
        PERFORM reconcile_release_event_window(application, true);
    END LOOP;
END;
$$;

-- The deferred trigger reads the final graph after the transaction has
-- inserted its members and retired the previous graph.
CREATE OR REPLACE FUNCTION sync_production_graph_event_cutover() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE application uuid;
BEGIN
    IF NEW.environment_slug <> 'production' THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NOT NEW.active THEN
            RETURN NEW;
        END IF;
    ELSIF NEW.active = OLD.active THEN
        RETURN NEW;
    END IF;
    IF TG_WHEN = 'BEFORE' THEN
        FOR application IN
            SELECT a.id FROM apps a
            WHERE a.project_id = NEW.project_id AND a.account_id = NEW.account_id
              AND a.status <> 'deleted' AND coalesce(a.preview_of_slug, '') = ''
            ORDER BY a.id
        LOOP
            PERFORM lock_release_event_cutover(application);
        END LOOP;
    ELSE
        PERFORM reconcile_production_graph_event_windows(NEW.project_id, NEW.account_id);
    END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_graph_change_fence
    BEFORE INSERT OR UPDATE OF active ON project_release_sets
    FOR EACH ROW EXECUTE FUNCTION sync_production_graph_event_cutover();
DROP TRIGGER IF EXISTS release_event_graph_cutover ON project_release_sets;
CREATE CONSTRAINT TRIGGER release_event_graph_cutover
    AFTER INSERT OR UPDATE OF active ON project_release_sets
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION sync_production_graph_event_cutover();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_graph_cutover ON project_release_sets;
DROP TRIGGER release_event_graph_change_fence ON project_release_sets;
DROP FUNCTION sync_production_graph_event_cutover();
DROP FUNCTION reconcile_production_graph_event_windows(uuid, uuid);
DROP TRIGGER release_event_window_cutover ON deployments;
DROP FUNCTION record_release_event_window();
DROP FUNCTION reconcile_release_event_window(uuid, boolean);
DROP TRIGGER release_event_change_fence ON deployments;
DROP FUNCTION lock_release_event_change();
DROP FUNCTION lock_release_event_cutover(uuid);
ALTER TABLE event_fanout_outbox ALTER COLUMN created_at SET DEFAULT now();
-- +goose StatementEnd
