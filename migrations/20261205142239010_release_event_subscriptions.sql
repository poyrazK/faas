-- migration-compat: expand
-- filename: 20261205142239010_release_event_subscriptions.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE deployment_event_subscription_intents
    ADD COLUMN IF NOT EXISTS release_config jsonb;
DO $$
BEGIN
    -- Replay-safe: a re-run keeps the constraint it already added.
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid = 'deployment_event_subscription_intents'::regclass
          AND conname = 'deployment_event_subscription_intents_release_status_check') THEN
        ALTER TABLE deployment_event_subscription_intents
            ADD CONSTRAINT deployment_event_subscription_intents_release_status_check
            CHECK (status IN ('prepared', 'staged', 'activated', 'discarded')) NOT VALID;
    END IF;
END $$;

-- A published production graph owns the route even when its member is dark
-- in the weighted roster. Only use the weighted lane when no graph owns it.
CREATE OR REPLACE FUNCTION production_event_releases(application uuid)
RETURNS TABLE(deployment_id uuid, full_traffic boolean)
LANGUAGE sql STABLE AS $$
    WITH graph AS (
        SELECT m.deployment_id
        FROM apps a JOIN project_release_sets r ON r.project_id = a.project_id AND r.account_id = a.account_id
        LEFT JOIN project_release_members m ON m.release_id = r.id AND m.app_id = a.id
        WHERE a.id = application AND a.status <> 'deleted' AND coalesce(a.preview_of_slug, '') = ''
          AND r.environment_slug = 'production' AND r.active
    ), weighted AS (
        SELECT d.id, d.scope, d.traffic_percent, d.canary_total_steps, d.rollout_state
        FROM deployments d
        WHERE d.app_id = application AND d.status = 'live' AND d.deleted_at IS NULL
          AND d.scope IN ('', 'default', 'production') AND d.traffic_percent > 0
          AND NOT EXISTS (SELECT 1 FROM graph)
    )
    SELECT d.id, true
    FROM graph g JOIN deployments d ON d.id = g.deployment_id AND d.app_id = application
    WHERE d.status = 'live' AND d.deleted_at IS NULL AND d.scope IN ('', 'default', 'production')
    UNION ALL
    SELECT d.id, d.traffic_percent = 100 AND (d.canary_total_steps = 0 OR d.rollout_state = 'complete')
    FROM weighted d
    WHERE d.scope = 'production' OR NOT EXISTS (SELECT 1 FROM weighted p WHERE p.scope = 'production');
$$;

CREATE OR REPLACE FUNCTION full_production_event_release(application uuid) RETURNS uuid
LANGUAGE sql STABLE AS $$
    SELECT deployment_id FROM production_event_releases(application) WHERE full_traffic
    ORDER BY deployment_id LIMIT 1;
$$;

CREATE OR REPLACE FUNCTION apply_event_subscription_release(serving deployments) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    intent deployment_event_subscription_intents%ROWTYPE;
    spec record;
    changed record;
    owner uuid;
    organization uuid;
    quota_subject uuid;
    current_plan text;
    app_limit integer;
    account_limit integer;
    ids uuid[] := '{}';
    sub_id uuid;
    active_app_count integer;
    active_production_count integer;
    active_account_count integer;
    added_count integer;
    desired_count integer;
BEGIN
    SELECT * INTO intent FROM deployment_event_subscription_intents
    WHERE deployment_id = serving.id AND app_id = serving.app_id FOR UPDATE;
    IF NOT FOUND OR (intent.release_config IS NULL AND intent.status = 'prepared') THEN
        RETURN; -- The existing apid worker finishes pre-upgrade prepared intents.
    END IF;

    SELECT a.account_id, a.org_id INTO owner, organization FROM apps a
    WHERE a.id = serving.app_id AND a.status <> 'deleted';
    IF NOT FOUND THEN
        RETURN;
    END IF;

    IF intent.release_config IS NULL THEN
        ids := intent.declared_subscription_ids;
        SELECT count(*) INTO desired_count FROM event_subscriptions
        WHERE app_id = serving.app_id AND deployment_scope = '' AND id = ANY(ids);
    ELSE
        desired_count := jsonb_array_length(intent.release_config->'subscriptions');
    END IF;

    IF desired_count > 0 THEN
        -- Lock the billing owner while deciding against its current plan.
        SELECT plan INTO current_plan
        FROM orgs WHERE id = organization AND NOT personal_org AND resource_ownership_enabled
        FOR SHARE;
        IF FOUND THEN
            quota_subject := organization;
        ELSE
            quota_subject := owner;
            SELECT plan INTO STRICT current_plan FROM accounts WHERE id = owner FOR SHARE;
        END IF;
        -- Keep these limits in sync with api.MustLimitsFor.
        SELECT limits.app_limit, limits.account_limit INTO app_limit, account_limit
        FROM (VALUES ('free', 0, 0), ('hobby', 5, 10), ('pro', 20, 50), ('scale', 100, 500))
            AS limits(plan, app_limit, account_limit)
        WHERE limits.plan = current_plan;

        PERFORM pg_advisory_xact_lock(hashtextextended('event-subscription-quota:' || quota_subject::text, 0));
        SELECT count(*) FILTER (WHERE a.id = serving.app_id),
               count(*) FILTER (WHERE a.id = serving.app_id AND s.deployment_scope = ''),
               count(*)
        INTO active_app_count, active_production_count, active_account_count
        FROM apps a LEFT JOIN orgs o ON o.id = a.org_id
        JOIN event_subscriptions s ON s.app_id = a.id AND s.enabled
        WHERE a.status <> 'deleted' AND (a.account_id = quota_subject OR a.org_id = quota_subject)
          AND CASE WHEN NOT o.personal_org AND o.resource_ownership_enabled THEN o.id ELSE a.account_id END = quota_subject;
        added_count := desired_count - active_production_count;
        IF added_count > 0 THEN
            IF active_app_count + added_count > coalesce(app_limit, 0) THEN
                RAISE EXCEPTION 'release would exceed the app event subscription quota'
                    USING ERRCODE = '23514', CONSTRAINT = 'release_event_subscription_quota',
                        DETAIL = jsonb_build_object('plan', current_plan, 'scope', 'app',
                            'limit', coalesce(app_limit, 0), 'observed', active_app_count + added_count)::text;
            END IF;
            IF active_account_count + added_count > coalesce(account_limit, 0) THEN
                RAISE EXCEPTION 'release would exceed the account event subscription quota'
                    USING ERRCODE = '23514', CONSTRAINT = 'release_event_subscription_quota',
                        DETAIL = jsonb_build_object('plan', current_plan, 'scope', 'account',
                            'limit', coalesce(account_limit, 0), 'observed', active_account_count + added_count)::text;
            END IF;
        END IF;
    END IF;

    IF intent.release_config IS NOT NULL THEN
        FOR spec IN SELECT * FROM jsonb_to_recordset(intent.release_config->'subscriptions') AS cfg(
            source text, type text, filter jsonb, schema_versions text[], routing_retry_policy jsonb,
            work_policy text, work_key text, work_fairness_key text, work_action text, ordered boolean
        )
        LOOP
            -- A subscription keeps its identity and operational controls across releases.
            INSERT INTO event_subscriptions (account_id, app_id, source, type, filter, enabled)
            VALUES (owner, serving.app_id, spec.source, spec.type, spec.filter, false)
            ON CONFLICT (app_id, deployment_scope, source, type, filter) DO UPDATE SET app_id = EXCLUDED.app_id
            RETURNING id INTO sub_id;

            -- Remove an old ordered binding before changing the age limit.
            IF NOT coalesce(spec.ordered, false) THEN
                DELETE FROM event_subscription_work_bindings WHERE subscription_id = sub_id AND ordered;
            END IF;
            UPDATE event_subscriptions SET schema_versions = coalesce(spec.schema_versions, '{}'),
                routing_retry_policy = spec.routing_retry_policy, updated_at = now()
            WHERE id = sub_id AND (schema_versions, routing_retry_policy)
                IS DISTINCT FROM (coalesce(spec.schema_versions, '{}'), spec.routing_retry_policy);

            IF spec.work_policy IS NULL OR spec.work_policy = '' THEN
                DELETE FROM event_subscription_work_bindings WHERE subscription_id = sub_id;
            ELSE
                IF coalesce(spec.ordered, false) AND NOT EXISTS (
                    SELECT 1 FROM app_work_policies p WHERE p.app_id = serving.app_id AND p.name = spec.work_policy
                      AND p.max_running_per_key = 1 AND p.pending_updates = 'all' AND p.debounce_ms = 0 AND p.expires_after_ms = 0
                ) THEN
                    RAISE EXCEPTION 'work policy % does not support ordered event delivery', spec.work_policy
                        USING ERRCODE = '23514', CONSTRAINT = 'release_event_subscription_work_policy';
                END IF;
                INSERT INTO event_subscription_work_bindings
                    (subscription_id, app_id, policy_name, key_selector, fairness_key_selector, action, ordered)
                VALUES (sub_id, serving.app_id, spec.work_policy, spec.work_key, coalesce(spec.work_fairness_key, ''),
                    coalesce(spec.work_action, 'invoke'), coalesce(spec.ordered, false))
                ON CONFLICT (subscription_id) DO UPDATE SET policy_name = EXCLUDED.policy_name,
                    key_selector = EXCLUDED.key_selector, fairness_key_selector = EXCLUDED.fairness_key_selector,
                    action = EXCLUDED.action, ordered = EXCLUDED.ordered;
            END IF;
            ids := array_append(ids, sub_id);
        END LOOP;
    END IF;

    FOR changed IN
        UPDATE event_subscriptions SET enabled = (id = ANY(ids)), clone_paused = false, updated_at = now()
        WHERE app_id = serving.app_id AND deployment_scope = '' AND enabled IS DISTINCT FROM (id = ANY(ids))
        RETURNING id, enabled
    LOOP
        PERFORM pg_notify('event_subscription_changed', jsonb_build_object(
            'kind', CASE WHEN changed.enabled THEN 'enabled' ELSE 'disabled' END,
            'app_id', serving.app_id, 'subscription_id', changed.id
        )::text);
    END LOOP;
    UPDATE deployment_event_subscription_intents SET declared_subscription_ids = ids, status = 'activated',
        reason = '', updated_at = now() WHERE deployment_id = serving.id;
    RETURN;
END;
$$;

-- The deployment trigger runs after the whole traffic transaction settles.
CREATE OR REPLACE FUNCTION apply_serving_event_subscription_release() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE serving deployments%ROWTYPE;
BEGIN
    IF NEW.scope NOT IN ('', 'default', 'production') THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF (OLD.status, OLD.traffic_percent, OLD.rollout_state, OLD.deleted_at)
           IS NOT DISTINCT FROM (NEW.status, NEW.traffic_percent, NEW.rollout_state, NEW.deleted_at) THEN
            RETURN NULL;
        END IF;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM deployment_event_subscription_intents i WHERE i.app_id = NEW.app_id) THEN
        RETURN NULL;
    END IF;

    SELECT d.* INTO serving FROM deployments d WHERE d.id = full_production_event_release(NEW.app_id);
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;
    IF serving.id <> NEW.id THEN
        IF TG_OP <> 'UPDATE' THEN
            RETURN NULL;
        END IF;
        -- Named production may relinquish the route to an already-live default release.
        IF OLD.scope <> 'production' OR OLD.status <> 'live' OR OLD.traffic_percent = 0
           OR serving.scope = 'production' THEN
            RETURN NULL;
        END IF;
    ELSIF TG_OP = 'UPDATE' THEN
        IF OLD.status = 'live' AND OLD.traffic_percent = 100 AND OLD.deleted_at IS NULL
           AND (OLD.canary_total_steps = 0 OR OLD.rollout_state = 'complete') THEN
            RETURN NULL;
        END IF;
    END IF;

    PERFORM apply_event_subscription_release(serving);
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS deployment_event_subscriptions_cutover ON deployments;
CREATE CONSTRAINT TRIGGER deployment_event_subscriptions_cutover
AFTER INSERT OR UPDATE OF status, traffic_percent, rollout_state, deleted_at ON deployments
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION apply_serving_event_subscription_release();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER deployment_event_subscriptions_cutover ON deployments;
DROP FUNCTION apply_serving_event_subscription_release();
DROP FUNCTION apply_event_subscription_release(deployments);
DROP FUNCTION full_production_event_release(uuid);
DROP FUNCTION production_event_releases(uuid);
DELETE FROM deployment_event_subscription_intents WHERE status = 'staged';
ALTER TABLE deployment_event_subscription_intents
    DROP COLUMN release_config,
    DROP CONSTRAINT deployment_event_subscription_intents_release_status_check;
ALTER TABLE deployment_event_subscription_intents
    VALIDATE CONSTRAINT deployment_event_subscription_intents_status_check;
-- +goose StatementEnd
