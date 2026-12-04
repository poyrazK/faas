-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS project_release_activation_receipts (
    activation_id uuid NOT NULL,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    project_id uuid NOT NULL,
    release_id uuid NOT NULL,
    previous_release_id uuid,
    previous_deployment_id uuid,
    previous_activation_id uuid,
    environment text NOT NULL,
    recorded_at timestamptz NOT NULL,
    serving_before jsonb NOT NULL CHECK (jsonb_typeof(serving_before) = 'array'),
    flag_environment_id uuid,
    flag_version bigint,
    PRIMARY KEY (activation_id, deployment_id),
    CONSTRAINT project_release_activation_flags_check CHECK (
        (flag_environment_id IS NULL AND flag_version IS NULL)
        OR (flag_environment_id IS NOT NULL AND flag_version IS NOT NULL AND flag_version >= 0)
    )
);
CREATE INDEX IF NOT EXISTS project_release_activation_deployment_idx
    ON project_release_activation_receipts (deployment_id, recorded_at, activation_id);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION finalize_project_release_activation_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- Staging a progressive release can restore the old graph in the same
    -- transaction. Keep only receipts for the graph that is actually active.
    IF NOT EXISTS (SELECT 1 FROM project_release_sets r WHERE r.id = NEW.release_id AND r.active) THEN
        DELETE FROM project_release_activation_receipts
         WHERE activation_id = NEW.activation_id;
        RETURN NULL;
    END IF;

    -- Promotions can publish flag versions in the same transaction. Pin one
    -- version for the entire activation, even if another writer publishes
    -- between the deferred trigger calls for individual workloads.
    UPDATE project_release_activation_receipts receipt
       SET flag_environment_id = e.id, flag_version = coalesce(f.version, 0)
      FROM project_release_sets r
      JOIN project_environments e ON e.project_id = r.project_id AND e.account_id = r.account_id
       AND e.slug = r.environment_slug
      LEFT JOIN LATERAL (
          SELECT v.version FROM feature_flag_versions v
           WHERE v.account_id = r.account_id AND v.project_id = r.project_id AND v.environment_id = e.id
           ORDER BY v.version DESC LIMIT 1
      ) f ON true
     WHERE r.id = NEW.release_id AND receipt.activation_id = NEW.activation_id
       AND receipt.flag_version IS NULL;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'project_release_activation_receipts'::regclass AND tgname = 'finalize_project_release_activation_receipt') THEN
        CREATE CONSTRAINT TRIGGER finalize_project_release_activation_receipt
            AFTER INSERT ON project_release_activation_receipts DEFERRABLE INITIALLY DEFERRED
            FOR EACH ROW EXECUTE FUNCTION finalize_project_release_activation_receipt();
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER finalize_project_release_activation_receipt ON project_release_activation_receipts;
DROP FUNCTION finalize_project_release_activation_receipt();
DROP TABLE project_release_activation_receipts;
