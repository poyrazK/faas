-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- Older deployments may already have run with configuration we did not
-- observe. Their next cold boot must not become their original evidence.
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS release_config_capture boolean NOT NULL DEFAULT false;
ALTER TABLE deployments ALTER COLUMN release_config_capture SET DEFAULT true;

CREATE TABLE IF NOT EXISTS deployment_runtime_config_evidence (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    recorded_at timestamptz NOT NULL,
    entries jsonb NOT NULL CHECK (jsonb_typeof(entries) IN ('object', 'null'))
);

-- A JSON null records a successful start whose original inputs were not
-- available (such as a restore). A SQL NULL skips recording.
CREATE OR REPLACE FUNCTION record_deployment_runtime_config(p_deployment_id uuid, p_started_at timestamptz, p_mode text, p_entries jsonb)
RETURNS boolean LANGUAGE sql AS $$
    WITH captured AS (
        INSERT INTO deployment_runtime_config_evidence (deployment_id, recorded_at, entries)
        SELECT id, p_started_at, p_entries FROM deployments
        WHERE id = p_deployment_id AND release_config_capture
          AND p_mode IN ('normal', 'service', 'worker') AND p_entries IS NOT NULL
        ON CONFLICT (deployment_id) DO NOTHING
        RETURNING deployment_id
    )
    SELECT EXISTS (SELECT 1 FROM captured);
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION record_deployment_runtime_config(uuid, timestamptz, text, jsonb);
DROP TABLE deployment_runtime_config_evidence;
ALTER TABLE deployments DROP COLUMN release_config_capture;
