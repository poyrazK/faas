-- Run as the customer database owner in a dedicated psql -f session with autocommit enabled.
-- These indexes keep relay polling and cleanup out of retained history.
\set ON_ERROR_STOP on

-- Serialize retries across the autocommit statements. An interrupted build
-- can leave an invalid index that CREATE INDEX IF NOT EXISTS would skip.
SELECT pg_catalog.pg_advisory_lock(pg_catalog.hashtextextended('gregale/outbox/polling-indexes', 0));

SELECT pg_catalog.format('DROP INDEX CONCURRENTLY %I.%I', n.nspname, c.relname)
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE i.indrelid = 'public.gregale_outbox'::regclass
  AND NOT i.indisvalid
  AND c.relname IN ('gregale_outbox_accepted_retention', 'gregale_outbox_unaccepted', 'gregale_outbox_blocked')
\gexec

CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_outbox_accepted_retention
    ON public.gregale_outbox(accepted_at,event_id)
    WHERE accepted_at IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_outbox_unaccepted
    ON public.gregale_outbox(created_at,event_id) INCLUDE (blocked_code)
    WHERE accepted_at IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_outbox_blocked
    ON public.gregale_outbox(created_at,event_id)
    WHERE accepted_at IS NULL AND blocked_code IS NOT NULL;

DO $$
BEGIN
    IF (SELECT count(*)
        FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
        WHERE i.indrelid = 'public.gregale_outbox'::regclass AND i.indisvalid
          AND c.relname IN ('gregale_outbox_accepted_retention', 'gregale_outbox_unaccepted', 'gregale_outbox_blocked')) <> 3 THEN
        RAISE EXCEPTION 'Gregale outbox polling indexes are missing or invalid';
    END IF;
END;
$$;

SELECT pg_catalog.pg_advisory_unlock(pg_catalog.hashtextextended('gregale/outbox/polling-indexes', 0));
