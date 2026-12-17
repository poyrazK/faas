-- filename: 20261217110500000_object_replication_seed_source_open_gaps.sql
-- migration-compat: expand

-- +goose NO TRANSACTION
-- +goose Up
-- +goose StatementBegin
DO $backfill$
DECLARE
    last_policy uuid;
    next_policy uuid;
BEGIN
    LOOP
        PERFORM pg_catalog.set_config('lock_timeout', '5s', true);
        SELECT p.id INTO next_policy
        FROM public.object_replication_policies p
        WHERE (last_policy IS NULL OR p.id>last_policy)
          AND EXISTS (
              SELECT 1 FROM public.object_replication_source_audits a
              WHERE a.policy_id=p.id AND a.completed_at IS NOT NULL
          )
        ORDER BY p.id LIMIT 1 FOR KEY SHARE;
        EXIT WHEN NOT FOUND;

        PERFORM public.initialize_replication_source_gaps(next_policy);
        last_policy := next_policy;
        COMMIT;
    END LOOP;
END;
$backfill$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;
