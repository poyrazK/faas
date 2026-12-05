-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_first_traffic
    ADD COLUMN IF NOT EXISTS flag_project_id uuid,
    ADD COLUMN IF NOT EXISTS flag_environment_id uuid,
    ADD COLUMN IF NOT EXISTS flag_version bigint;

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployment_first_traffic'::regclass AND conname = 'deployment_first_traffic_flags_check') THEN
        ALTER TABLE deployment_first_traffic
            ADD CONSTRAINT deployment_first_traffic_flags_check CHECK (
                (flag_project_id IS NULL AND flag_environment_id IS NULL AND flag_version IS NULL)
                OR (flag_project_id IS NOT NULL AND flag_environment_id IS NOT NULL
                    AND flag_version IS NOT NULL AND flag_version >= 0)
            );
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION capture_deployment_first_traffic_flags() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- This runs in the transaction that records first traffic. Version zero
    -- records a known empty environment. Existing receipts remain untouched.
    SELECT a.project_id, e.id, coalesce(f.version, 0)
      INTO NEW.flag_project_id, NEW.flag_environment_id, NEW.flag_version
      FROM deployments d
      JOIN apps a ON a.id = d.app_id AND coalesce(a.preview_of_slug, '') = ''
      JOIN project_environments e ON e.project_id = a.project_id AND e.account_id = a.account_id
       AND e.slug = CASE WHEN d.scope = 'default' THEN 'production' ELSE d.scope END
      LEFT JOIN LATERAL (
          SELECT v.version FROM feature_flag_versions v
           WHERE v.account_id = a.account_id AND v.project_id = e.project_id AND v.environment_id = e.id
           ORDER BY v.version DESC LIMIT 1
      ) f ON true
     WHERE d.id = NEW.deployment_id;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER deployment_first_traffic_capture_flags
    BEFORE INSERT ON deployment_first_traffic
    FOR EACH ROW EXECUTE FUNCTION capture_deployment_first_traffic_flags();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER deployment_first_traffic_capture_flags ON deployment_first_traffic;
DROP FUNCTION capture_deployment_first_traffic_flags();
ALTER TABLE deployment_first_traffic
    DROP CONSTRAINT deployment_first_traffic_flags_check,
    DROP COLUMN flag_version,
    DROP COLUMN flag_environment_id,
    DROP COLUMN flag_project_id;
