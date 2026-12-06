-- filename: 20261206175010200_sandbox_app_read_backfill.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
-- Follow prior grants through forks and restored snapshots.
-- +goose StatementBegin
DO $backfill$
DECLARE last_id uuid := '00000000-0000-0000-0000-000000000000';
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        WITH RECURSIVE edges AS (
            SELECT forked_from AS source_id, id FROM sandbox_sessions WHERE forked_from IS NOT NULL
            UNION ALL
            SELECT ws.sandbox_id AS source_id, sb.id
            FROM sandbox_sessions sb JOIN sandbox_workspace_snapshots ws ON ws.id=sb.workspace_snapshot_id
        ), protected AS (
            (SELECT sandbox_id AS id FROM sandbox_cli_apps
             UNION SELECT id FROM sandbox_sessions WHERE requires_app_read)
            UNION
            SELECT e.id FROM protected p JOIN edges e ON e.source_id=p.id
        ), batch AS (
            SELECT sb.id FROM sandbox_sessions sb JOIN protected p ON p.id=sb.id
            WHERE sb.id > last_id AND NOT sb.requires_app_read ORDER BY sb.id LIMIT 1000
        ), updated AS (
            UPDATE sandbox_sessions sb SET requires_app_read=true FROM batch WHERE sb.id=batch.id
        )
        SELECT id INTO last_id FROM batch ORDER BY id DESC LIMIT 1;
        EXIT WHEN last_id IS NULL;
        COMMIT;
    END LOOP;
END;
$backfill$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $backfill$
DECLARE last_id uuid := '00000000-0000-0000-0000-000000000000';
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        WITH batch AS (
            SELECT ws.id FROM sandbox_workspace_snapshots ws JOIN sandbox_sessions sb ON sb.id=ws.sandbox_id
            WHERE ws.id > last_id AND sb.requires_app_read AND NOT ws.requires_app_read ORDER BY ws.id LIMIT 1000
        ), updated AS (
            UPDATE sandbox_workspace_snapshots ws SET requires_app_read=true FROM batch WHERE ws.id=batch.id
        )
        SELECT id INTO last_id FROM batch ORDER BY id DESC LIMIT 1;
        EXIT WHEN last_id IS NULL;
        COMMIT;
    END LOOP;
END;
$backfill$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;
