-- filename: 20261223130113100_agents_as_code.sql
-- migration-compat: expand
-- ADR-20261223120000 §2-§3: hosted agents released with an app.

-- +goose Up
--
--   * agents.app_id is the app whose gregale.yaml manages the agent; NULL is
--     an agent made through the API.
--   * agent_versions.spec_digest names a version's content, so a deploy that
--     changes nothing reuses it; NULL is a version made through the API.
--   * agent_versions.triggers holds the generated workflow of each of the
--     version's triggers (§4).
--   * deployments.agents maps agent name to version. It is set when the row
--     is inserted and never changes. An insert that does not say (an image
--     deploy, or an apid of the previous release) carries the pins of the
--     release it follows, so it never drops an app's agents.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agents ADD COLUMN IF NOT EXISTS app_id uuid;
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS spec_digest text;
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS triggers jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS agents jsonb;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass
                   AND conname = 'agent_versions_spec_digest_check') THEN
        ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_spec_digest_check
            CHECK (spec_digest IS NULL OR spec_digest ~ '^[0-9a-f]{64}$') NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass
                   AND conname = 'agent_versions_triggers_check') THEN
        ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_triggers_check
            CHECK (jsonb_typeof(triggers) = 'array') NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployments'::regclass
                   AND conname = 'deployments_agents_check') THEN
        ALTER TABLE deployments ADD CONSTRAINT deployments_agents_check
            CHECK (agents IS NULL OR jsonb_typeof(agents) = 'object') NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd

-- The deployment that serves an app in a scope. During a rollout that is
-- still the one the rollout started from.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_released_deployment(p_app uuid, p_scope text) RETURNS uuid
    LANGUAGE sql STABLE
    SET search_path FROM CURRENT
    AS $function$
    SELECT d.id FROM deployments d
    WHERE d.app_id = p_app AND d.scope = p_scope AND d.status = 'live'
      AND d.traffic_percent > 0 AND d.deleted_at IS NULL
    ORDER BY (d.rollout_state <> 'rolling_out') DESC, d.traffic_percent DESC, d.created_at DESC, d.id DESC
    LIMIT 1
$function$;
-- +goose StatementEnd

-- The agents an app has released in a scope.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_released_agents(p_app uuid, p_scope text) RETURNS jsonb
    LANGUAGE sql STABLE
    SET search_path FROM CURRENT
    AS $function$
    SELECT coalesce((SELECT d.agents FROM deployments d WHERE d.id = app_released_deployment(p_app, p_scope)), '{}'::jsonb)
$function$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION deployments_agents_guard() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $function$
DECLARE
    node text;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.agents IS DISTINCT FROM OLD.agents THEN
            RAISE EXCEPTION 'a deployment''s agent versions are recorded when it is created and never change'
                USING ERRCODE = '42501', DETAIL = format('login=%s deployment=%s', session_user, OLD.id);
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.agents IS NOT NULL THEN
        EXECUTE format('SELECT node_name FROM %I.compute_node_db_logins WHERE login = $1', TG_TABLE_SCHEMA)
            INTO node USING session_user::text;
        IF node IS NULL THEN
            RETURN NEW;
        END IF;
    END IF;
    EXECUTE format('SELECT %I.app_released_agents($1, $2)', TG_TABLE_SCHEMA)
        INTO NEW.agents USING NEW.app_id, coalesce(nullif(NEW.scope, ''), 'default');
    RETURN NEW;
END;
$function$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS deployments_agents_guard ON deployments;
CREATE TRIGGER deployments_agents_guard BEFORE INSERT OR UPDATE OF agents
    ON deployments FOR EACH ROW EXECUTE FUNCTION deployments_agents_guard();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS deployments_agents_guard ON deployments;
DROP FUNCTION IF EXISTS deployments_agents_guard();
DROP FUNCTION IF EXISTS app_released_agents(uuid, text);
DROP FUNCTION IF EXISTS app_released_deployment(uuid, text);
ALTER TABLE deployments DROP COLUMN IF EXISTS agents;
ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_triggers_check;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS triggers;
ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_spec_digest_check;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS spec_digest;
ALTER TABLE agents DROP COLUMN IF EXISTS app_id;
