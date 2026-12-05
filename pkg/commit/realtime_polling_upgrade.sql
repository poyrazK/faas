-- Run with psql and autocommit enabled as the realtime outbox owner.
\set ON_ERROR_STOP on
SELECT pg_catalog.pg_advisory_lock(pg_catalog.hashtextextended('gregale/realtime-outbox/polling-indexes', 0));
SELECT pg_catalog.format('DROP INDEX CONCURRENTLY IF EXISTS %I.%I', n.nspname, c.relname)
FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class c ON c.oid=i.indexrelid
JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
WHERE i.indrelid='public.gregale_realtime_outbox'::regclass AND NOT i.indisvalid
 AND c.relname IN ('gregale_realtime_outbox_pending_age','gregale_realtime_outbox_blocked_age',
                   'gregale_realtime_outbox_inspector','gregale_realtime_outbox_retention')
\gexec
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_realtime_outbox_pending_age
 ON public.gregale_realtime_outbox(created_at,event_id) WHERE published_at IS NULL AND blocked_code IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_realtime_outbox_blocked_age
 ON public.gregale_realtime_outbox(created_at,event_id) WHERE published_at IS NULL AND blocked_code IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_realtime_outbox_inspector
 ON public.gregale_realtime_outbox((blocked_code IS NULL),created_at,event_id) WHERE published_at IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_realtime_outbox_retention
 ON public.gregale_realtime_outbox(published_at,event_id) WHERE published_at IS NOT NULL;
SELECT pg_catalog.pg_advisory_unlock(pg_catalog.hashtextextended('gregale/realtime-outbox/polling-indexes', 0));
