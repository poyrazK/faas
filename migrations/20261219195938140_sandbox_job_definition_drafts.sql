-- filename: 20261219195938140_sandbox_job_definition_drafts.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Old readers still select the newest published revision. Keep staged
-- plans out of that table until promotion commits.
CREATE TABLE IF NOT EXISTS sandbox_job_definition_drafts (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    revision integer NOT NULL CHECK (revision > 1),
    spec jsonb NOT NULL CHECK (jsonb_typeof(spec) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, name, revision)
);

-- A pre-upgrade writer also holds the account lock, but does not know to
-- skip reserved draft numbers. Never let it overwrite a pinned revision.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_sandbox_job_draft_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM sandbox_job_definition_drafts
               WHERE account_id = NEW.account_id AND name = NEW.name AND revision = NEW.revision) THEN
        RAISE EXCEPTION 'sandbox job revision reserved for a draft' USING ERRCODE = '23505';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER sandbox_job_draft_revision_guard BEFORE INSERT ON sandbox_job_definitions
FOR EACH ROW EXECUTE FUNCTION guard_sandbox_job_draft_revision();

-- +goose Down
DROP TRIGGER IF EXISTS sandbox_job_draft_revision_guard ON sandbox_job_definitions;
DROP FUNCTION IF EXISTS guard_sandbox_job_draft_revision();
DROP TABLE IF EXISTS sandbox_job_definition_drafts;
