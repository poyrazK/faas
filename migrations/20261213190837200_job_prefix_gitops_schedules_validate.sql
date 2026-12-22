-- migration-compat: expand
-- ADR-20261211103408 amendment 1: validate the scheduled listing occurrence
-- check. Rows written before it have neither column set, so they pass.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE job_prefix_listings VALIDATE CONSTRAINT job_prefix_listings_occurrence_check;

-- +goose Down
SELECT 1;
