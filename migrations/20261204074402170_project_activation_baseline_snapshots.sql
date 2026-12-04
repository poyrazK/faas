-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_release_activation_receipts
    ADD COLUMN IF NOT EXISTS baseline_snapshot jsonb
    CHECK (baseline_snapshot IS NULL OR jsonb_typeof(baseline_snapshot) = 'object');

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION capture_project_activation_baseline_snapshot() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    baseline_id uuid := NEW.previous_deployment_id;
BEGIN
    IF baseline_id IS NULL AND jsonb_array_length(NEW.serving_before) = 1 THEN
        baseline_id := (NEW.serving_before->0->>'deployment_id')::uuid;
    END IF;
    IF baseline_id IS NULL OR baseline_id = NEW.deployment_id THEN
        RETURN NEW;
    END IF;

    -- Keep only the fields used by the retained comparison. Startup
    -- configuration already contains bounded, opaque comparison tokens.
    SELECT jsonb_build_object(
        'version', 1,
        'deployment_id', prior.id,
        'revision', prior.revision,
        'created_at', prior.created_at,
        'scope', prior.scope,
        'commit_sha', coalesce(prior.commit_sha, ''),
        'source_sha256', coalesce(prior.source_sha256, ''),
        'image_digest', prior.image_digest,
        'kind', prior.kind,
        'runtime_base', coalesce(prior.runtime_base, ''),
        'has_build_artifact', coalesce(prior.runtime_base, '') <> '' OR
            coalesce(prior.rootfs_path, '') <> '' OR prior.image_digest <> '',
        'port', coalesce(prior.override_port, 0),
        'min_instances', prior.min_instances,
        'env_override_keys', ARRAY(
            SELECT jsonb_object_keys(CASE WHEN jsonb_typeof(prior.override_env) = 'object'
                THEN prior.override_env ELSE '{}'::jsonb END)
        ),
        'config_recorded_at', cfg.recorded_at,
        'config', CASE WHEN cfg.deployment_id IS NOT NULL THEN jsonb_build_object(
            'variables', cfg.entries->'variables', 'secrets', cfg.entries->'secrets') END
    ) INTO NEW.baseline_snapshot
    FROM deployments target
    JOIN apps a ON a.id = target.app_id AND a.project_id = NEW.project_id
    JOIN deployments prior ON prior.id = baseline_id AND prior.app_id = a.id AND prior.deleted_at IS NULL
    LEFT JOIN deployment_runtime_config_evidence cfg ON cfg.deployment_id = prior.id
        AND cfg.recorded_at <= NEW.recorded_at
        AND jsonb_typeof(cfg.entries->'variables') = 'object'
        AND jsonb_typeof(cfg.entries->'secrets') = 'object'
    WHERE target.id = NEW.deployment_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER capture_project_activation_baseline_snapshot
    BEFORE INSERT ON project_release_activation_receipts FOR EACH ROW
    EXECUTE FUNCTION capture_project_activation_baseline_snapshot();

-- +goose Down
DROP TRIGGER capture_project_activation_baseline_snapshot ON project_release_activation_receipts;
DROP FUNCTION capture_project_activation_baseline_snapshot();
ALTER TABLE project_release_activation_receipts DROP COLUMN baseline_snapshot;
