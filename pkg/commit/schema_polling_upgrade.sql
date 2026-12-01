-- Run as the customer database owner with psql autocommit enabled.
-- These indexes keep relay polling and cleanup out of retained history.
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_outbox_accepted_retention
    ON public.gregale_outbox(accepted_at,event_id)
    WHERE accepted_at IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_outbox_unaccepted
    ON public.gregale_outbox(created_at,event_id) INCLUDE (blocked_code)
    WHERE accepted_at IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS gregale_outbox_blocked
    ON public.gregale_outbox(created_at,event_id)
    WHERE accepted_at IS NULL AND blocked_code IS NOT NULL;
