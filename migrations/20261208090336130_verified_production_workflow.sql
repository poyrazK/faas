-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE github_check_updates ADD COLUMN IF NOT EXISTS production_workflow_delivered_at timestamptz;

-- Keep this release's workflow opt-in across stage writes by older daemons.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION preserve_staged_verification_workflow() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb),
        '{staged_verification_workflow}', 'true'::jsonb);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER deployments_staged_verification_workflow
    BEFORE UPDATE OF stage_state ON deployments FOR EACH ROW
    WHEN (OLD.stage_state->'staged_verification_workflow' = 'true'::jsonb)
    EXECUTE FUNCTION preserve_staged_verification_workflow();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER deployments_staged_verification_workflow ON deployments;
DROP FUNCTION preserve_staged_verification_workflow();
ALTER TABLE github_check_updates DROP COLUMN production_workflow_delivered_at;
