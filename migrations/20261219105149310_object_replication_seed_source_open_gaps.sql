-- filename: 20261219105149310_object_replication_seed_source_open_gaps.sql
-- migration-compat: expand

-- +goose NO TRANSACTION
-- +goose Up
-- Seeding can cover many policies. Keep the overall replay bounded while
-- allowing a contested policy to retry beyond the default 30-second limit.
SET statement_timeout = '10min';
-- +goose StatementBegin
DO $backfill$
DECLARE
    last_policy uuid;
    next_policy uuid;
BEGIN
    LOOP
        BEGIN
            PERFORM pg_catalog.set_config('lock_timeout', '5s', true);
            SELECT p.id INTO next_policy
            FROM object_replication_policies p
            WHERE (last_policy IS NULL OR p.id>last_policy)
              AND EXISTS (
                  SELECT 1 FROM object_replication_source_audits a
                  WHERE a.policy_id=p.id AND a.completed_at IS NOT NULL
              )
            ORDER BY p.id LIMIT 1 FOR KEY SHARE;
            EXIT WHEN NOT FOUND;

            PERFORM initialize_replication_source_gaps(next_policy);
            last_policy := next_policy;
        EXCEPTION WHEN lock_not_available THEN
            -- A closing audit can hold the policy lock. Retry the same key
            -- in a fresh transaction after releasing this batch's locks.
            NULL;
        END;
        COMMIT;
    END LOOP;
END;
$backfill$;
-- +goose StatementEnd
RESET statement_timeout;

-- +goose Down
SELECT 1;
