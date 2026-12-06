-- filename: 20261206184223971_sandbox_profile_app_read_backfill.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
-- A previously linked writer may have saved this profile. Keep it protected
-- even if its most recent generation was saved by a different session.
-- +goose StatementBegin
DO $backfill$
DECLARE last_id uuid := '00000000-0000-0000-0000-000000000000';
BEGIN
    LOOP
        PERFORM set_config('lock_timeout', '5s', true);
        WITH batch AS (
            SELECT p.id FROM sandbox_browser_profiles p
            WHERE p.id > last_id AND NOT p.requires_app_read AND EXISTS (
                SELECT 1 FROM sandbox_sessions sb WHERE sb.browser_profile_id=p.id
                AND sb.requires_app_read AND sb.browser_profile_mode='read_write'
            )
            ORDER BY p.id LIMIT 1000
        ), updated AS (
            UPDATE sandbox_browser_profiles p SET requires_app_read=true FROM batch WHERE p.id=batch.id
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
