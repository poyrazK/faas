-- filename: 20261208094833400_sandbox_job_template_build.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Preserve a job's build identity even after the deployment is pruned.
ALTER TABLE sandbox_sessions
    ADD COLUMN IF NOT EXISTS template_build_id uuid,
    ADD COLUMN IF NOT EXISTS template_start_cmd text,
    ADD COLUMN IF NOT EXISTS template_ready_cmd text,
    ADD COLUMN IF NOT EXISTS template_ready_timeout_s integer;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions
    DROP COLUMN template_ready_timeout_s,
    DROP COLUMN template_ready_cmd,
    DROP COLUMN template_start_cmd,
    DROP COLUMN template_build_id;
