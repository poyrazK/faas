-- filename: 20261231094246200_release_notes_delivery_widen.sql
-- migration-compat: expand

-- ADR-20261229180000: webhooks may name release.notes.ready, and a channel
-- notice may carry release notes. The CHECKs are added NOT VALID and the next
-- migration validates them.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('release.notes.ready' IN definition) = 0 THEN
        widened := replace(definition, '''rollout.aborted''::text',
            '''rollout.aborted''::text, ''release.notes.ready''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        ALTER TABLE app_webhooks DROP CONSTRAINT app_webhooks_scope_chk;
        EXECUTE 'ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_scope_chk ' || widened || ' NOT VALID';
    END IF;

    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'release_approval_events'::regclass AND conname = 'release_approval_events_env_change_event_check';
    IF position('release_notes' IN definition) = 0 THEN
        widened := replace(definition, '''schedule_blocked''::text',
            '''schedule_blocked''::text, ''release_notes''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'release_approval_events_env_change_event_check has an unexpected shape: %', definition;
        END IF;
        ALTER TABLE release_approval_events DROP CONSTRAINT release_approval_events_env_change_event_check;
        EXECUTE 'ALTER TABLE release_approval_events ADD CONSTRAINT release_approval_events_env_change_event_check ' || widened || ' NOT VALID';
    END IF;
END;
$do$;
-- +goose StatementEnd

-- +goose Down
-- Receivers that name the event keep it, and queued notices stay.
SELECT 1;
