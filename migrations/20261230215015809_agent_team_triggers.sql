-- filename: 20261230215015809_agent_team_triggers.sql
-- migration-compat: expand
-- migration-lint: allow index-build agent_mission_teams: agent teams are dark (flag agent_teams is off for every account), so the table holds no rows on production
-- ADR-20261229103500 §4: triggers of the agent teams an app has released.

-- +goose Up
--
--   * app_agent_triggers also returns the triggers of the released teams,
--     which each team version's definition holds, and
--     workflow_event_recipients looks at apps that have only teams.
--   * agent_mission_teams records what started the mission: the generated
--     workflow and its run, the pull request and the commit its runs get, and
--     whether its inputs are an outsider's text.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_mission_teams
    ADD COLUMN IF NOT EXISTS trigger text,
    ADD COLUMN IF NOT EXISTS workflow_run_id uuid,
    ADD COLUMN IF NOT EXISTS triggered_at timestamptz,
    ADD COLUMN IF NOT EXISTS untrusted boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS github_repository text,
    ADD COLUMN IF NOT EXISTS github_number bigint,
    ADD COLUMN IF NOT EXISTS checkout_commit text;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_mission_teams'::regclass AND conname = 'agent_mission_teams_trigger_check') THEN
        ALTER TABLE agent_mission_teams ADD CONSTRAINT agent_mission_teams_trigger_check CHECK (
            (trigger IS NULL) = (workflow_run_id IS NULL) AND (trigger IS NULL) = (triggered_at IS NULL)
            AND (github_repository IS NULL) = (github_number IS NULL) AND (github_repository IS NULL) = (checkout_commit IS NULL)
            AND (checkout_commit IS NULL OR checkout_commit ~ '^[0-9a-f]{40}$')) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd

CREATE UNIQUE INDEX IF NOT EXISTS agent_mission_teams_workflow_run ON agent_mission_teams (workflow_run_id) WHERE workflow_run_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_mission_teams_trigger_idx ON agent_mission_teams (app_id, name, triggered_at DESC) WHERE trigger IS NOT NULL;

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
    UNION ALL
    SELECT d.id, t.definition
    FROM apps a
    JOIN deployments d ON d.id = app_released_deployment(a.id, 'default')
    CROSS JOIN LATERAL jsonb_each_text(coalesce(d.agent_teams, '{}'::jsonb)) pin(name, version)
    JOIN agent_team_versions v ON v.app_id = a.id AND v.name = pin.name AND v.version = pin.version::integer
    CROSS JOIN LATERAL jsonb_array_elements(coalesce(v.definition->'triggers', '[]'::jsonb)) t(definition)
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
   AND (EXISTS (SELECT 1 FROM agents g WHERE g.account_id = target_account AND g.app_id = a.id AND g.state = 'active')
     OR EXISTS (SELECT 1 FROM agent_team_versions v WHERE v.app_id = a.id))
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

DROP INDEX IF EXISTS agent_mission_teams_trigger_idx;
DROP INDEX IF EXISTS agent_mission_teams_workflow_run;
ALTER TABLE agent_mission_teams DROP CONSTRAINT IF EXISTS agent_mission_teams_trigger_check;
ALTER TABLE agent_mission_teams DROP COLUMN IF EXISTS checkout_commit, DROP COLUMN IF EXISTS github_number, DROP COLUMN IF EXISTS github_repository,
    DROP COLUMN IF EXISTS untrusted, DROP COLUMN IF EXISTS triggered_at, DROP COLUMN IF EXISTS workflow_run_id, DROP COLUMN IF EXISTS trigger;
