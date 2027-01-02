-- filename: 20270102090000100_sandbox_template_versions.sql
-- migration-compat: expand
-- ADR-20270102090000 §1: tags name a template's builds, and each build keeps
-- the start and ready commands it was built with. Every step is guarded, so a
-- rerun converges.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- build_id is a deployment of the template's build app. It has no foreign
-- key: one would lock deployments to add, and a build is deleted only with
-- its app, which deletes the template.
CREATE TABLE IF NOT EXISTS sandbox_template_tags (
    template_id uuid NOT NULL REFERENCES sandbox_templates(id) ON DELETE CASCADE,
    tag         text NOT NULL CHECK (tag ~ '^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$'),
    build_id    uuid NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (template_id, tag)
);
-- The commands a template had from created_at on. A build runs the last ones
-- saved before it.
CREATE TABLE IF NOT EXISTS sandbox_template_commands (
    template_id     uuid NOT NULL REFERENCES sandbox_templates(id) ON DELETE CASCADE,
    created_at      timestamptz NOT NULL DEFAULT clock_timestamp(),
    start_cmd       text,
    ready_cmd       text,
    ready_timeout_s integer NOT NULL CHECK (ready_timeout_s BETWEEN 1 AND 600),
    PRIMARY KEY (template_id, created_at)
);
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS sandbox_template_tags_build_idx ON sandbox_template_tags (build_id);

-- A trigger, so an apid of the previous release records them too. Commands
-- over an hour old that no build used are dropped.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_sandbox_template_commands() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND (OLD.start_cmd, OLD.ready_cmd, OLD.ready_timeout_s) IS NOT DISTINCT FROM (NEW.start_cmd, NEW.ready_cmd, NEW.ready_timeout_s) THEN
        RETURN NULL;
    END IF;
    DELETE FROM sandbox_template_commands c
     WHERE c.template_id = NEW.id AND c.created_at < now() - interval '1 hour'
       AND NOT EXISTS (SELECT 1 FROM deployments d WHERE d.app_id = NEW.app_id AND d.created_at >= c.created_at
         AND d.created_at < coalesce((SELECT min(n.created_at) FROM sandbox_template_commands n
           WHERE n.template_id = c.template_id AND n.created_at > c.created_at), 'infinity'));
    INSERT INTO sandbox_template_commands (template_id, start_cmd, ready_cmd, ready_timeout_s)
    VALUES (NEW.id, NEW.start_cmd, NEW.ready_cmd, NEW.ready_timeout_s);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER sandbox_template_commands_record AFTER INSERT OR UPDATE OF start_cmd, ready_cmd, ready_timeout_s
    ON sandbox_templates FOR EACH ROW EXECUTE FUNCTION record_sandbox_template_commands();

-- Older builds of a template run the commands it has now: nothing recorded
-- the ones they were built with.
INSERT INTO sandbox_template_commands (template_id, created_at, start_cmd, ready_cmd, ready_timeout_s)
SELECT t.id, t.created_at, t.start_cmd, t.ready_cmd, t.ready_timeout_s FROM sandbox_templates t
 WHERE NOT EXISTS (SELECT 1 FROM sandbox_template_commands c WHERE c.template_id = t.id)
ON CONFLICT DO NOTHING;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS sandbox_template_commands_record ON sandbox_templates;
DROP FUNCTION IF EXISTS record_sandbox_template_commands();
DROP TABLE IF EXISTS sandbox_template_commands;
DROP TABLE IF EXISTS sandbox_template_tags;
