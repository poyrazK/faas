-- filename: 20261229140459601_sandbox_volume_file_edits_validate.sql
-- migration-compat: expand
-- ADR-20261228053000 amendment 1: validates the checks of 20261229140459501.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_volume_uploads VALIDATE CONSTRAINT sandbox_volume_uploads_operation_chk;
ALTER TABLE sandbox_volume_uploads VALIDATE CONSTRAINT sandbox_volume_uploads_to_path_chk;

-- +goose Down
SELECT 1;
