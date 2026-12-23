-- filename: 20261223130113300_agent_trigger_workflows.sql
-- migration-compat: expand
-- ADR-20261223120000 §4: triggers of the agents an app has released.

-- +goose Up
--
--   * agent_versions.triggers holds the generated workflow of each trigger,
--     so releasing or rolling back an app moves its triggers with it.
--   * app_agent_triggers is the live rule: the triggers of the versions the
--     serving release pins, which during a rollout is still the old one. A
--     pull request preview app has none, whatever it deploys.
--   * workflow_event_recipients also returns the matching agent triggers.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_agent_triggers(p_app uuid) RETURNS TABLE(deployment_id uuid, definition jsonb)
    LANGUAGE sql STABLE
    SET search_path FROM CURRENT
    AS $function$
    SELECT d.id, t.definition
    FROM apps a
    JOIN deployments d ON d.id = app_released_deployment(a.id, 'default')
    CROSS JOIN LATERAL jsonb_each_text(coalesce(d.agents, '{}'::jsonb)) pin(name, version)
    JOIN agents g ON g.account_id = a.account_id AND g.name = pin.name AND g.state = 'active' AND g.app_id = a.id
    JOIN agent_versions v ON v.agent_id = g.id AND v.version = pin.version::integer
    CROSS JOIN LATERAL jsonb_array_elements(v.triggers) t(definition)
    WHERE a.id = p_app AND a.status <> 'deleted' AND coalesce(a.preview_of_slug, '') = ''
      AND NOT a.maintenance_mode AND NOT a.platform_tenant_required
$function$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION workflow_event_recipients(target_account uuid, event_source text, event_type text) RETURNS TABLE(recipient jsonb)
    LANGUAGE sql STABLE
    AS $function$
 SELECT jsonb_build_object(
   'id', md5('gregale.workflow.event:' || a.id::text || ':' || (definition->>'name'))::uuid,
   'account_id', a.account_id, 'app_id', a.id, 'deployment_id', d.id,
   'source', definition->'trigger'->>'source', 'type', definition->'trigger'->>'event_type',
   'filter', coalesce(definition->'trigger'->'filter', '{}'::jsonb), 'workflow', definition)
 FROM apps a JOIN app_resource_accounts ac ON ac.app_id=a.id
 JOIN LATERAL (
   SELECT dep.id, dep.workflows FROM deployments dep
   WHERE dep.app_id = a.id AND dep.status = 'live' AND dep.scope = 'default'
   ORDER BY (dep.traffic_percent > 0) DESC, dep.created_at DESC, dep.id DESC LIMIT 1
 ) d ON true
 CROSS JOIN LATERAL jsonb_array_elements(CASE
   WHEN jsonb_typeof(d.workflows)='array' AND d.workflows <> '[]'::jsonb
     OR EXISTS(SELECT 1 FROM stored_workflows w WHERE w.app_id=a.id AND w.published IS NOT NULL)
   THEN app_workflow_definitions(a.id,d.workflows) ELSE '[]'::jsonb END) definition
 WHERE a.account_id = target_account AND a.status <> 'deleted'
   AND NOT a.maintenance_mode AND NOT a.platform_tenant_required
   AND ac.status IN ('active', 'past_due') AND ac.abuse_hold_at IS NULL AND ac.plan <> 'free'
   AND definition->'trigger'->>'type' = 'event'
   AND coalesce(definition->'trigger'->>'enabled', 'true') = 'true'
   AND event_fanout_pattern_matches(definition->'trigger'->>'source', event_source)
   AND event_fanout_pattern_matches(definition->'trigger'->>'event_type', event_type)
 UNION ALL
 SELECT jsonb_build_object(
   'id', md5('gregale.workflow.event:' || a.id::text || ':' || (t.definition->'workflow'->>'name'))::uuid,
   'account_id', a.account_id, 'app_id', a.id, 'deployment_id', t.deployment_id,
   'source', t.definition->'workflow'->'trigger'->>'source', 'type', event_type,
   'filter', coalesce(t.definition->'workflow'->'trigger'->'filter', '{}'::jsonb), 'workflow', t.definition->'workflow')
 FROM apps a JOIN app_resource_accounts ac ON ac.app_id=a.id
 CROSS JOIN LATERAL app_agent_triggers(a.id) t
 WHERE a.account_id = target_account
   AND EXISTS (SELECT 1 FROM agents g WHERE g.account_id = target_account AND g.app_id = a.id AND g.state = 'active')
   AND ac.status IN ('active', 'past_due') AND ac.abuse_hold_at IS NULL AND ac.plan <> 'free'
   AND t.definition->'workflow'->'trigger'->>'type' = 'event'
   AND event_fanout_pattern_matches(t.definition->'workflow'->'trigger'->>'source', event_source)
   AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(t.definition->'event_types') p(pattern)
               WHERE event_fanout_pattern_matches(p.pattern, event_type));
$function$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION workflow_event_recipients(target_account uuid, event_source text, event_type text) RETURNS TABLE(recipient jsonb)
    LANGUAGE sql STABLE
    AS $function$
 SELECT jsonb_build_object(
   'id', md5('gregale.workflow.event:' || a.id::text || ':' || (definition->>'name'))::uuid,
   'account_id', a.account_id, 'app_id', a.id, 'deployment_id', d.id,
   'source', definition->'trigger'->>'source', 'type', definition->'trigger'->>'event_type',
   'filter', coalesce(definition->'trigger'->'filter', '{}'::jsonb), 'workflow', definition)
 FROM apps a JOIN app_resource_accounts ac ON ac.app_id=a.id
 JOIN LATERAL (
   SELECT dep.id, dep.workflows FROM deployments dep
   WHERE dep.app_id = a.id AND dep.status = 'live' AND dep.scope = 'default'
   ORDER BY (dep.traffic_percent > 0) DESC, dep.created_at DESC, dep.id DESC LIMIT 1
 ) d ON true
 CROSS JOIN LATERAL jsonb_array_elements(CASE
   WHEN jsonb_typeof(d.workflows)='array' AND d.workflows <> '[]'::jsonb
     OR EXISTS(SELECT 1 FROM stored_workflows w WHERE w.app_id=a.id AND w.published IS NOT NULL)
   THEN app_workflow_definitions(a.id,d.workflows) ELSE '[]'::jsonb END) definition
 WHERE a.account_id = target_account AND a.status <> 'deleted'
   AND NOT a.maintenance_mode AND NOT a.platform_tenant_required
   AND ac.status IN ('active', 'past_due') AND ac.abuse_hold_at IS NULL AND ac.plan <> 'free'
   AND definition->'trigger'->>'type' = 'event'
   AND coalesce(definition->'trigger'->>'enabled', 'true') = 'true'
   AND event_fanout_pattern_matches(definition->'trigger'->>'source', event_source)
   AND event_fanout_pattern_matches(definition->'trigger'->>'event_type', event_type);
$function$;
-- +goose StatementEnd
DROP FUNCTION IF EXISTS app_agent_triggers(uuid);
