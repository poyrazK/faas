-- filename: 20261223202430800_agent_images.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks apps briefly.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261223120000 §6: an image built from an agent's folder, named by the
-- content of that folder. app_id is the platform-managed app that builds it
-- and deployment_id its newest build; deleting the app deletes the image.
CREATE TABLE IF NOT EXISTS agent_images (
    account_id    uuid NOT NULL,
    digest        text NOT NULL,
    app_id        uuid NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    deployment_id uuid,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_used_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, digest),
    CONSTRAINT agent_images_app_key UNIQUE (app_id),
    CONSTRAINT agent_images_digest_check CHECK (digest ~ '^[0-9a-f]{64}$')
);
CREATE INDEX IF NOT EXISTS agent_images_used_idx ON agent_images (last_used_at);
COMMENT ON TABLE agent_images IS
    'ADR-20261223120000 §6: images built from the folders of hosted agents, one platform-managed app each.';
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_images TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- §5, §6: imaged holds a finished candidate while the images of its agents
-- are built and their required test cases run. Such a deployment has not lost
-- its handoff and is not stuck.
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

-- +goose Down
DROP FUNCTION IF EXISTS deployment_waits_for_agents(uuid);
DROP TABLE IF EXISTS agent_images;
