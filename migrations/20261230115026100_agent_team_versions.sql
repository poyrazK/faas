-- filename: 20261230115026100_agent_team_versions.sql
-- migration-compat: expand
-- ADR-20261229103500 §3: agent teams released with an app.

-- +goose Up
--
--   * agent_team_versions holds each distinct definition of a team in an
--     app's gregale.yaml. A version never changes.
--   * deployments.agent_teams maps team name to version. As for
--     deployments.agents, it is set when the row is inserted and never
--     changes, and an insert that does not say carries the pins of the
--     release it follows.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS agent_team_versions (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,62}$'),
    version integer NOT NULL CHECK (version >= 1),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    definition jsonb NOT NULL CHECK (jsonb_typeof(definition) = 'object'),
    created_at timestamptz NOT NULL,
    PRIMARY KEY (app_id, name, version),
    UNIQUE (app_id, name, digest)
);

ALTER TABLE deployments ADD COLUMN IF NOT EXISTS agent_teams jsonb;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployments'::regclass
                   AND conname = 'deployments_agent_teams_check') THEN
        ALTER TABLE deployments ADD CONSTRAINT deployments_agent_teams_check
            CHECK (agent_teams IS NULL OR jsonb_typeof(agent_teams) = 'object') NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd

-- The teams an app has released in a scope.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_released_agent_teams(p_app uuid, p_scope text) RETURNS jsonb
    LANGUAGE sql STABLE
    SET search_path FROM CURRENT
    AS $function$
    SELECT coalesce((SELECT d.agent_teams FROM deployments d WHERE d.id = app_released_deployment(p_app, p_scope)), '{}'::jsonb)
$function$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION deployments_agent_teams_guard() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path = pg_catalog, pg_temp
    AS $function$
DECLARE
    node text;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.agent_teams IS DISTINCT FROM OLD.agent_teams THEN
            RAISE EXCEPTION 'a deployment''s agent teams are recorded when it is created and never change'
                USING ERRCODE = '42501', DETAIL = format('login=%s deployment=%s', session_user, OLD.id);
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.agent_teams IS NOT NULL THEN
        EXECUTE format('SELECT node_name FROM %I.compute_node_db_logins WHERE login = $1', TG_TABLE_SCHEMA)
            INTO node USING session_user::text;
        IF node IS NULL THEN
            RETURN NEW;
        END IF;
    END IF;
    EXECUTE format('SELECT %I.app_released_agent_teams($1, $2)', TG_TABLE_SCHEMA)
        INTO NEW.agent_teams USING NEW.app_id, coalesce(nullif(NEW.scope, ''), 'default');
    RETURN NEW;
END;
$function$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS deployments_agent_teams_guard ON deployments;
CREATE TRIGGER deployments_agent_teams_guard BEFORE INSERT OR UPDATE OF agent_teams
    ON deployments FOR EACH ROW EXECUTE FUNCTION deployments_agent_teams_guard();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS deployments_agent_teams_guard ON deployments;
DROP FUNCTION IF EXISTS deployments_agent_teams_guard();
DROP FUNCTION IF EXISTS app_released_agent_teams(uuid, text);
ALTER TABLE deployments DROP COLUMN IF EXISTS agent_teams;
DROP TABLE IF EXISTS agent_team_versions;
