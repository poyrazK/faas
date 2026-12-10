-- filename: 20261210130741100_analytics_cohort_refresh_claim.sql
-- migration-compat: expand

-- Cohort refreshes are claimed (ADR 20261119102741 §3): every apid replica
-- polls for due cohorts every 15 seconds, and a replica takes a cohort only
-- when no other replica holds it. NULL means unclaimed; a claim that outlives
-- its lease (the replica died) is taken over.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE analytics_cohorts
    ADD COLUMN IF NOT EXISTS refresh_claimed_until timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE analytics_cohorts DROP COLUMN IF EXISTS refresh_claimed_until;
