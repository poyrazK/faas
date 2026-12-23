-- filename: 20261223122714200_agent_run_issue_erasure.sql
-- migration-compat: expand

-- +goose Up
-- The triggers lock agent_run_issues and agent_run_outputs briefly.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- Updating the run first waits for a finish in progress, so the outputs that
-- finish wrote are visible to the second statement.
CREATE OR REPLACE FUNCTION erase_agent_run_issue() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    PERFORM set_config('search_path', format('pg_catalog, %I, pg_temp', TG_TABLE_SCHEMA), true);
    UPDATE agent_runs SET inputs = '{}'::jsonb, prompt = NULL, updated_at = now(),
        cancel_requested_at = CASE WHEN finished_at IS NULL THEN coalesce(cancel_requested_at, now()) ELSE cancel_requested_at END
     WHERE id = NEW.run_id;
    UPDATE agent_run_outputs SET result = NULL, files = '[]'::jsonb, log_tail = '' WHERE run_id = NEW.run_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS agent_run_issues_erase ON agent_run_issues;
CREATE TRIGGER agent_run_issues_erase AFTER UPDATE OF issue_id ON agent_run_issues
    FOR EACH ROW WHEN (OLD.issue_id IS NOT NULL AND NEW.issue_id IS NULL) EXECUTE FUNCTION erase_agent_run_issue();

-- +goose StatementBegin
-- A run that ends after its issue was erased stores no answer.
CREATE OR REPLACE FUNCTION blank_erased_agent_run_outputs() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    PERFORM set_config('search_path', format('pg_catalog, %I, pg_temp', TG_TABLE_SCHEMA), true);
    IF EXISTS (SELECT 1 FROM agent_run_issues l WHERE l.run_id = NEW.run_id AND l.issue_id IS NULL) THEN
        NEW.result := NULL;
        NEW.files := '[]'::jsonb;
        NEW.log_tail := '';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS agent_run_outputs_blank_erased ON agent_run_outputs;
CREATE TRIGGER agent_run_outputs_blank_erased BEFORE INSERT ON agent_run_outputs
    FOR EACH ROW EXECUTE FUNCTION blank_erased_agent_run_outputs();

-- +goose Down
DROP TRIGGER IF EXISTS agent_run_outputs_blank_erased ON agent_run_outputs;
DROP FUNCTION IF EXISTS blank_erased_agent_run_outputs();
DROP TRIGGER IF EXISTS agent_run_issues_erase ON agent_run_issues;
DROP FUNCTION IF EXISTS erase_agent_run_issue();
