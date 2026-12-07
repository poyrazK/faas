-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE project_environment_promotion_writer_evidence (
    promotion_id uuid PRIMARY KEY REFERENCES project_environment_promotions(id) ON DELETE CASCADE,
    payload jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object')
);

-- +goose StatementBegin
CREATE FUNCTION protect_promotion_writer_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM project_environment_promotion_writer_evidence
        WHERE promotion_id = OLD.promotion_id AND (
            payload #>> '{receipt,dispatch,verdict,status}' IS DISTINCT FROM 'passed'
            OR coalesce(current_setting('faas.promotion_writer_dispatch', true), '') <>
                OLD.promotion_id::text || ':' || OLD.generation::text || ':' || coalesce(OLD.lease_token::text, '')
        )
    ) THEN
        RAISE EXCEPTION 'queued promotion requires current PostgreSQL writer evidence' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER promotion_writer_dispatch_gate
    BEFORE UPDATE OF phase ON project_environment_promotion_health
    FOR EACH ROW WHEN (OLD.phase = 'queued' AND NEW.phase IN ('preflight', 'migrating'))
    EXECUTE FUNCTION protect_promotion_writer_dispatch();

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM project_environment_promotion_writer_evidence) THEN
        RAISE EXCEPTION 'cannot remove promotion writer evidence while receipts exist';
    END IF;
END
$$;
-- +goose StatementEnd

DROP TRIGGER promotion_writer_dispatch_gate ON project_environment_promotion_health;
DROP FUNCTION protect_promotion_writer_dispatch();
DROP TABLE project_environment_promotion_writer_evidence;
