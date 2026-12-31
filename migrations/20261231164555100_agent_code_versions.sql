-- filename: 20261231164555100_agent_code_versions.sql
-- migration-compat: expand

-- +goose Up
-- The new columns lock agent_images briefly.
SET LOCAL lock_timeout = '5s';

-- ADR-20261226200000 §3: what the build of an agent's code wrote about it.
-- imaged stores it before the build is live. The settings come from a build,
-- so apid checks them before use. bundle_digest names the program and them.
ALTER TABLE agent_images ADD COLUMN IF NOT EXISTS definition text;
ALTER TABLE agent_images ADD COLUMN IF NOT EXISTS bundle_digest text;
ALTER TABLE agent_images ADD COLUMN IF NOT EXISTS defined_at timestamptz;

-- +goose StatementBegin
-- A version of an agent written in code. A deploy pins it before its settings
-- are known; they are written once, when its image is built. While a version
-- is not ready it takes no run and is in no list.
CREATE TABLE IF NOT EXISTS agent_code_versions (
    agent_id      uuid NOT NULL,
    version       integer NOT NULL,
    account_id    uuid NOT NULL,
    -- The app and the scope that the settings' names are looked up in.
    app_id        uuid NOT NULL,
    scope         text NOT NULL,
    file          text NOT NULL,
    state         text NOT NULL DEFAULT 'pending',
    -- Why the settings were refused. The next deploy of the version tries again.
    error         text,
    pending_since timestamptz NOT NULL DEFAULT now(),
    bundle_digest text,
    -- The first version of the agent with the same program and settings. Its
    -- test results count for this one, and no rollout starts between the two.
    same_as       integer,
    -- Only previews have pinned the version, so the agent keeps the
    -- description of what is live.
    preview       boolean NOT NULL DEFAULT false,
    description   text NOT NULL DEFAULT '',
    PRIMARY KEY (agent_id, version),
    CONSTRAINT agent_code_versions_version_fkey FOREIGN KEY (agent_id, version)
        REFERENCES agent_versions (agent_id, version) ON DELETE CASCADE,
    CONSTRAINT agent_code_versions_state_check CHECK (state IN ('pending', 'ready', 'failed')),
    CONSTRAINT agent_code_versions_error_check CHECK ((state = 'failed') = (error IS NOT NULL)),
    CONSTRAINT agent_code_versions_bundle_check CHECK ((state = 'ready') = (bundle_digest IS NOT NULL)),
    CONSTRAINT agent_code_versions_same_check CHECK (same_as < version)
);
CREATE INDEX IF NOT EXISTS agent_code_versions_pending_idx ON agent_code_versions (pending_since) WHERE state = 'pending';
COMMENT ON TABLE agent_code_versions IS
    'ADR-20261226200000 §3: versions of agents written in code, whose settings come from their build.';
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_code_versions TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- The first version of an agent with the same program and settings as a
-- version: itself, unless an unrelated change to its repository made it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION agent_version_content(p_agent uuid, p_version integer) RETURNS integer
    LANGUAGE sql STABLE
    SET search_path FROM CURRENT
    AS $function$
    SELECT coalesce((SELECT c.same_as FROM agent_code_versions c WHERE c.agent_id = p_agent AND c.version = p_version), p_version)
$function$;
-- +goose StatementEnd

-- A release also waits while apid reads the settings of a built agent. apid
-- needs seconds; after 15 minutes the deployment counts as stuck.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION deployment_waits_for_agents(p_deployment uuid) RETURNS boolean
    LANGUAGE sql STABLE
    SET search_path FROM CURRENT
    AS $function$
    SELECT EXISTS (SELECT 1 FROM deployment_agent_tests t
                    WHERE t.deployment_id = p_deployment AND NOT t.advisory AND t.finished_at IS NULL)
        OR EXISTS (SELECT 1 FROM deployments d
                     JOIN apps a ON a.id = d.app_id
                    CROSS JOIN LATERAL jsonb_each_text(coalesce(d.agents, '{}'::jsonb)) pin
                     JOIN agents g ON g.account_id = a.account_id AND g.name = pin.key AND g.state = 'active'
                     JOIN agent_versions v ON v.agent_id = g.id AND v.version = pin.value::integer
                     JOIN agent_images i ON i.account_id = a.account_id AND v.harness_image = 'build:sha256:' || i.digest
                     JOIN deployments b ON b.id = i.deployment_id
                     LEFT JOIN agent_code_versions c ON c.agent_id = v.agent_id AND c.version = v.version AND c.state = 'pending'
                    WHERE d.id = p_deployment
                      AND (b.status IN ('pending', 'building', 'imaging', 'snapshot_prepare', 'snapshotting')
                           OR c.version IS NOT NULL AND greatest(c.pending_since, i.defined_at) > now() - interval '15 minutes'))
$function$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION deployment_waits_for_agents(p_deployment uuid) RETURNS boolean
    LANGUAGE sql STABLE
    SET search_path FROM CURRENT
    AS $function$
    SELECT EXISTS (SELECT 1 FROM deployment_agent_tests t
                    WHERE t.deployment_id = p_deployment AND NOT t.advisory AND t.finished_at IS NULL)
        OR EXISTS (SELECT 1 FROM deployments d
                     JOIN apps a ON a.id = d.app_id
                    CROSS JOIN LATERAL jsonb_each_text(coalesce(d.agents, '{}'::jsonb)) pin
                     JOIN agents g ON g.account_id = a.account_id AND g.name = pin.key AND g.state = 'active'
                     JOIN agent_versions v ON v.agent_id = g.id AND v.version = pin.value::integer
                     JOIN agent_images i ON i.account_id = a.account_id AND v.harness_image = 'build:sha256:' || i.digest
                     JOIN deployments b ON b.id = i.deployment_id
                    WHERE d.id = p_deployment
                      AND b.status IN ('pending', 'building', 'imaging', 'snapshot_prepare', 'snapshotting'))
$function$;
-- +goose StatementEnd
DROP FUNCTION IF EXISTS agent_version_content(uuid, integer);
DROP TABLE IF EXISTS agent_code_versions;
ALTER TABLE agent_images DROP COLUMN IF EXISTS defined_at;
ALTER TABLE agent_images DROP COLUMN IF EXISTS bundle_digest;
ALTER TABLE agent_images DROP COLUMN IF EXISTS definition;
