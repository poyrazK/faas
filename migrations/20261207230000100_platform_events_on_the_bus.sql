-- filename: 20261207230000100_platform_events_on_the_bus.sql
-- migration-compat: expand

-- ADR-20261207230000 slice 1: Gregale publishes platform events to the
-- account's event bus in the transaction of the change. publish_platform_event
-- inserts the event.published row the fanout trigger routes;
-- platform_event_drops_unreceived names the sources kept only when received
-- (gregale.storage before, now also gregale.deployments). Deployments publish
-- deployment.live, deployment.failed, rollout.completed and rollout.aborted
-- with IDs and small facts only. Outbound webhooks are unchanged.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments') $$;

CREATE OR REPLACE FUNCTION publish_platform_event(
    p_account uuid, p_source text, p_type text, p_data jsonb,
    p_environment uuid, p_producer text) RETURNS void
    LANGUAGE plpgsql
    AS $$
BEGIN
    INSERT INTO events (actor, kind, subject, data, at)
    VALUES ('platform', 'event.published', p_account,
            jsonb_strip_nulls(jsonb_build_object(
                'specversion', '1.0',
                'id', gen_random_uuid()::text,
                'source', p_source,
                'type', p_type,
                'time', now(),
                'datacontenttype', 'application/json',
                'accountid', p_account::text,
                'producer', p_producer,
                'environmentid', p_environment::text))
            || jsonb_build_object('data', p_data),
            now());
END;
$$;

CREATE OR REPLACE FUNCTION enqueue_event_fanout() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE existing_type text;
DECLARE existing_data jsonb;
DECLARE existing_schema_version text;
DECLARE recipients jsonb;
DECLARE target_app uuid;
DECLARE target_tenant uuid;
DECLARE event_environment uuid;
BEGIN
    IF NEW.kind <> 'event.published' THEN
        RETURN NEW;
    END IF;
    IF NEW.subject IS NULL OR NEW.data->>'source' IS NULL OR
       NEW.data->>'id' IS NULL OR NEW.data->>'type' IS NULL OR
       NEW.data->'data' IS NULL THEN
        RAISE EXCEPTION 'event.published requires account, source, id, type and data'
            USING ERRCODE = '23514';
    END IF;

    -- ADR-20261104120000: an event belongs to one project environment of
    -- its account; none is production. Subscriptions receive only their own
    -- environment's events, and only production events reach workflows.
    IF coalesce(NEW.data->>'environmentid', '') <> '' THEN
        BEGIN
            event_environment := (NEW.data->>'environmentid')::uuid;
        EXCEPTION WHEN invalid_text_representation THEN
            RAISE EXCEPTION 'event environment must be a UUID' USING ERRCODE = '23514';
        END;
        IF NOT EXISTS (SELECT 1 FROM project_environments e
                       WHERE e.id = event_environment AND e.account_id = NEW.subject) THEN
            RAISE EXCEPTION 'event environment is not a project environment of its account'
                USING ERRCODE = '23514';
        END IF;
    END IF;

    IF NEW.data ? 'platformtenantid' THEN
        BEGIN
            target_app := (NEW.data->>'appid')::uuid;
            target_tenant := (NEW.data->>'platformtenantid')::uuid;
        EXCEPTION WHEN invalid_text_representation THEN
            RAISE EXCEPTION 'tenant event identity must be UUIDs' USING ERRCODE = '23514';
        END;
        recipients := coalesce((SELECT jsonb_agg(w.recipient ORDER BY w.recipient->>'id')
            FROM workflow_tenant_event_recipients(NEW.subject, target_app, target_tenant,
                NEW.data->>'source', NEW.data->>'type') AS w(recipient)
            WHERE NOT EXISTS (SELECT 1 FROM scenario_test_action_policies x
                WHERE x.app_id = (w.recipient->>'app_id')::uuid)), '[]'::jsonb);
    ELSE
        SELECT coalesce(jsonb_agg(jsonb_build_object(
            'id', s.id, 'account_id', s.account_id, 'app_id', s.app_id,
            'source', s.source, 'type', s.type, 'filter', s.filter,
            'routing_retry_policy', s.routing_retry_policy,
            'acknowledgment_lease_seconds', s.acknowledgment_lease_seconds,
            'schema_versions', s.schema_versions,
            'deployment_scope', s.deployment_scope, 'environment_id', s.environment_id,
            'work_snapshot_captured', true,
            'work', CASE WHEN b.subscription_id IS NULL THEN NULL
                ELSE jsonb_build_object(
                    'policy_name', b.policy_name, 'key_selector', b.key_selector,
                    'fairness_selector', b.fairness_key_selector, 'action', b.action,
                    'ordered', b.ordered,
                    'policy', CASE WHEN p.name IS NULL THEN NULL
                        ELSE jsonb_build_object(
                            'revision', p.revision,
                            'max_running_per_key', p.max_running_per_key,
                            'max_running_per_fairness_key', p.max_running_per_fairness_key,
                            'pending_updates', p.pending_updates,
                            'debounce_ms', p.debounce_ms,
                            'expires_after_ms', p.expires_after_ms) END)
                END)
            ORDER BY s.created_at, s.id), '[]'::jsonb)
        INTO recipients
        FROM event_subscriptions s
        JOIN apps a ON a.id = s.app_id AND a.account_id = s.account_id
        LEFT JOIN event_subscription_work_bindings b
          ON b.subscription_id = s.id AND b.app_id = s.app_id
        LEFT JOIN app_work_policies p
          ON p.app_id = b.app_id AND p.name = b.policy_name
        WHERE s.account_id = NEW.subject AND s.enabled AND a.status <> 'deleted'
          AND event_fanout_pattern_matches(s.source, NEW.data->>'source')
          AND event_fanout_pattern_matches(s.type, NEW.data->>'type')
          AND s.environment_id IS NOT DISTINCT FROM event_environment
          AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies x WHERE x.app_id = s.app_id);

        IF event_environment IS NULL THEN
            recipients := recipients || coalesce((SELECT jsonb_agg(w.recipient ORDER BY w.recipient->>'id')
                FROM workflow_event_recipients(NEW.subject, NEW.data->>'source', NEW.data->>'type') AS w(recipient)
                WHERE NOT EXISTS (SELECT 1 FROM scenario_test_action_policies x
                    WHERE x.app_id = (w.recipient->>'app_id')::uuid)), '[]'::jsonb);
        END IF;
        -- ADR-20261025211616: keep the event inside its producer's company.
        recipients := event_recipients_in_producer_reach(NEW.subject, NEW.data->>'producer', recipients);
    END IF;

    -- Platform events nobody receives are not kept: an object write loop
    -- or a busy deploy pipeline must not grow the outbox (ADR-614
    -- amendment 2026-11-13, ADR-20261207230000 §2). gregale.github, .api,
    -- .send and .commit.* keep their row: publish acceptance and receipts
    -- read it.
    -- Object notifications add their recipients after this trigger and
    -- insert the row themselves when it is missing.
    IF jsonb_array_length(recipients) = 0 AND platform_event_drops_unreceived(NEW.data->>'source') THEN
        RETURN NULL;
    END IF;

    INSERT INTO event_fanout_outbox
        (account_id, source, event_id, event_type, schema_version, event_data, payload, recipient_snapshot)
    VALUES (NEW.subject, NEW.data->>'source', NEW.data->>'id',
            NEW.data->>'type', NEW.data->>'schemaversion', NEW.data->'data', NEW.data, recipients)
    ON CONFLICT (account_id, source, event_id) DO NOTHING;
    IF NOT FOUND THEN
        SELECT event_type, schema_version, event_data INTO existing_type, existing_schema_version, existing_data
        FROM event_fanout_outbox WHERE account_id = NEW.subject
          AND source = NEW.data->>'source' AND event_id = NEW.data->>'id';
        IF existing_type IS DISTINCT FROM NEW.data->>'type' OR
           existing_schema_version IS DISTINCT FROM NEW.data->>'schemaversion' OR
           existing_data IS DISTINCT FROM NEW.data->'data' THEN
            RAISE EXCEPTION 'event identity already has different content'
                USING ERRCODE = '23505', CONSTRAINT = 'event_fanout_identity_uniq';
        END IF;
    END IF;
    RETURN NULL;
END;
$$;

CREATE OR REPLACE FUNCTION publish_deployment_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    app_account uuid;
    app_project uuid;
    environment uuid;
    production boolean := COALESCE(NULLIF(NEW.scope, ''), 'default') IN ('default', 'production');
    base jsonb;
    rollout_type text;
BEGIN
    -- One UPDATE can change both columns (going live completes a pending
    -- rollout), and each change is its own event, as each has its own
    -- outbound webhook trigger.
    IF NEW.rollout_state IS DISTINCT FROM OLD.rollout_state
       AND OLD.rollout_state IN ('pending', 'rolling_out') THEN
        IF NEW.rollout_state = 'complete' AND NEW.status = 'live' THEN
            rollout_type := 'rollout.completed';
        ELSIF NEW.rollout_state = 'aborted' AND OLD.status = 'live'
              AND NEW.status IN ('live', 'superseded') THEN
            rollout_type := 'rollout.aborted';
        END IF;
    END IF;
    IF NOT (NEW.status IS DISTINCT FROM OLD.status AND NEW.status IN ('live', 'failed'))
       AND rollout_type IS NULL THEN
        RETURN NULL;
    END IF;

    SELECT a.account_id, a.project_id INTO app_account, app_project FROM apps a WHERE a.id = NEW.app_id;
    IF app_account IS NULL THEN
        RETURN NULL;
    END IF;
    -- The environment an in-guest publish of this deployment gets
    -- (DeploymentEventEnvironment): its stage, or none for production.
    IF NOT production THEN
        SELECT e.id INTO environment FROM project_environments e
         WHERE e.project_id = app_project AND e.slug = NEW.scope;
        -- A stage scope with no project environment (a project-less app's
        -- staging or preview) has no subscriptions of its own; publishing it
        -- unstamped would reach production's (ADR-20261207230000 §5).
        IF environment IS NULL THEN
            RETURN NULL;
        END IF;
    END IF;
    base := jsonb_build_object(
        'app_id', NEW.app_id,
        'deployment_id', NEW.id,
        'environment', CASE WHEN production THEN 'production' ELSE NEW.scope END);

    IF NEW.status IS DISTINCT FROM OLD.status AND NEW.status IN ('live', 'failed') THEN
        PERFORM publish_platform_event(app_account, 'gregale.deployments', 'deployment.' || NEW.status,
            base || jsonb_build_object('status', NEW.status)
                 || CASE WHEN NEW.status = 'failed'
                         THEN jsonb_strip_nulls(jsonb_build_object('error_code', NULLIF(NEW.error_code, '')))
                         ELSE '{}'::jsonb END,
            environment, 'app:' || NEW.app_id::text);
    END IF;
    IF rollout_type IS NOT NULL THEN
        PERFORM publish_platform_event(app_account, 'gregale.deployments', rollout_type,
            base || jsonb_build_object('rollout_state', NEW.rollout_state,
                                       'traffic_percent', NEW.traffic_percent),
            environment, 'app:' || NEW.app_id::text);
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS deployments_platform_events ON deployments;
CREATE TRIGGER deployments_platform_events
AFTER UPDATE OF status, rollout_state ON deployments
FOR EACH ROW EXECUTE FUNCTION publish_deployment_platform_events();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS deployments_platform_events ON deployments;
DROP FUNCTION IF EXISTS publish_deployment_platform_events();
CREATE OR REPLACE FUNCTION enqueue_event_fanout() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE existing_type text;
DECLARE existing_data jsonb;
DECLARE existing_schema_version text;
DECLARE recipients jsonb;
DECLARE target_app uuid;
DECLARE target_tenant uuid;
DECLARE event_environment uuid;
BEGIN
    IF NEW.kind <> 'event.published' THEN
        RETURN NEW;
    END IF;
    IF NEW.subject IS NULL OR NEW.data->>'source' IS NULL OR
       NEW.data->>'id' IS NULL OR NEW.data->>'type' IS NULL OR
       NEW.data->'data' IS NULL THEN
        RAISE EXCEPTION 'event.published requires account, source, id, type and data'
            USING ERRCODE = '23514';
    END IF;

    -- ADR-20261104120000: an event belongs to one project environment of
    -- its account; none is production. Subscriptions receive only their own
    -- environment's events, and only production events reach workflows.
    IF coalesce(NEW.data->>'environmentid', '') <> '' THEN
        BEGIN
            event_environment := (NEW.data->>'environmentid')::uuid;
        EXCEPTION WHEN invalid_text_representation THEN
            RAISE EXCEPTION 'event environment must be a UUID' USING ERRCODE = '23514';
        END;
        IF NOT EXISTS (SELECT 1 FROM project_environments e
                       WHERE e.id = event_environment AND e.account_id = NEW.subject) THEN
            RAISE EXCEPTION 'event environment is not a project environment of its account'
                USING ERRCODE = '23514';
        END IF;
    END IF;

    IF NEW.data ? 'platformtenantid' THEN
        BEGIN
            target_app := (NEW.data->>'appid')::uuid;
            target_tenant := (NEW.data->>'platformtenantid')::uuid;
        EXCEPTION WHEN invalid_text_representation THEN
            RAISE EXCEPTION 'tenant event identity must be UUIDs' USING ERRCODE = '23514';
        END;
        recipients := coalesce((SELECT jsonb_agg(w.recipient ORDER BY w.recipient->>'id')
            FROM workflow_tenant_event_recipients(NEW.subject, target_app, target_tenant,
                NEW.data->>'source', NEW.data->>'type') AS w(recipient)
            WHERE NOT EXISTS (SELECT 1 FROM scenario_test_action_policies x
                WHERE x.app_id = (w.recipient->>'app_id')::uuid)), '[]'::jsonb);
    ELSE
        SELECT coalesce(jsonb_agg(jsonb_build_object(
            'id', s.id, 'account_id', s.account_id, 'app_id', s.app_id,
            'source', s.source, 'type', s.type, 'filter', s.filter,
            'routing_retry_policy', s.routing_retry_policy,
            'acknowledgment_lease_seconds', s.acknowledgment_lease_seconds,
            'schema_versions', s.schema_versions,
            'deployment_scope', s.deployment_scope, 'environment_id', s.environment_id,
            'work_snapshot_captured', true,
            'work', CASE WHEN b.subscription_id IS NULL THEN NULL
                ELSE jsonb_build_object(
                    'policy_name', b.policy_name, 'key_selector', b.key_selector,
                    'fairness_selector', b.fairness_key_selector, 'action', b.action,
                    'ordered', b.ordered,
                    'policy', CASE WHEN p.name IS NULL THEN NULL
                        ELSE jsonb_build_object(
                            'revision', p.revision,
                            'max_running_per_key', p.max_running_per_key,
                            'max_running_per_fairness_key', p.max_running_per_fairness_key,
                            'pending_updates', p.pending_updates,
                            'debounce_ms', p.debounce_ms,
                            'expires_after_ms', p.expires_after_ms) END)
                END)
            ORDER BY s.created_at, s.id), '[]'::jsonb)
        INTO recipients
        FROM event_subscriptions s
        JOIN apps a ON a.id = s.app_id AND a.account_id = s.account_id
        LEFT JOIN event_subscription_work_bindings b
          ON b.subscription_id = s.id AND b.app_id = s.app_id
        LEFT JOIN app_work_policies p
          ON p.app_id = b.app_id AND p.name = b.policy_name
        WHERE s.account_id = NEW.subject AND s.enabled AND a.status <> 'deleted'
          AND event_fanout_pattern_matches(s.source, NEW.data->>'source')
          AND event_fanout_pattern_matches(s.type, NEW.data->>'type')
          AND s.environment_id IS NOT DISTINCT FROM event_environment
          AND NOT EXISTS (SELECT 1 FROM scenario_test_action_policies x WHERE x.app_id = s.app_id);

        IF event_environment IS NULL THEN
            recipients := recipients || coalesce((SELECT jsonb_agg(w.recipient ORDER BY w.recipient->>'id')
                FROM workflow_event_recipients(NEW.subject, NEW.data->>'source', NEW.data->>'type') AS w(recipient)
                WHERE NOT EXISTS (SELECT 1 FROM scenario_test_action_policies x
                    WHERE x.app_id = (w.recipient->>'app_id')::uuid)), '[]'::jsonb);
        END IF;
        -- ADR-20261025211616: keep the event inside its producer's company.
        recipients := event_recipients_in_producer_reach(NEW.subject, NEW.data->>'producer', recipients);
    END IF;

    -- Object storage events nobody receives are not kept: an object
    -- write loop must not grow the outbox (ADR-614 amendment 2026-11-13).
    -- Other platform events keep their row: publish acceptance and
    -- receipts read it.
    -- Object notifications add their recipients after this trigger and
    -- insert the row themselves when it is missing.
    IF jsonb_array_length(recipients) = 0 AND NEW.data->>'source' = 'gregale.storage' THEN
        RETURN NULL;
    END IF;

    INSERT INTO event_fanout_outbox
        (account_id, source, event_id, event_type, schema_version, event_data, payload, recipient_snapshot)
    VALUES (NEW.subject, NEW.data->>'source', NEW.data->>'id',
            NEW.data->>'type', NEW.data->>'schemaversion', NEW.data->'data', NEW.data, recipients)
    ON CONFLICT (account_id, source, event_id) DO NOTHING;
    IF NOT FOUND THEN
        SELECT event_type, schema_version, event_data INTO existing_type, existing_schema_version, existing_data
        FROM event_fanout_outbox WHERE account_id = NEW.subject
          AND source = NEW.data->>'source' AND event_id = NEW.data->>'id';
        IF existing_type IS DISTINCT FROM NEW.data->>'type' OR
           existing_schema_version IS DISTINCT FROM NEW.data->>'schemaversion' OR
           existing_data IS DISTINCT FROM NEW.data->'data' THEN
            RAISE EXCEPTION 'event identity already has different content'
                USING ERRCODE = '23505', CONSTRAINT = 'event_fanout_identity_uniq';
        END IF;
    END IF;
    RETURN NULL;
END;
$$;

DROP FUNCTION IF EXISTS publish_platform_event(uuid, text, text, jsonb, uuid, text);
DROP FUNCTION IF EXISTS platform_event_drops_unreceived(text);
-- +goose StatementEnd
