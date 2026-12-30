-- filename: 20261229191105100_agent_customer_ratings.sql
-- migration-compat: expand
-- ADR-20261228160000: a seller may show its customers' ratings on its page.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_public_pages ADD COLUMN IF NOT EXISTS show_ratings boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_public_pages DROP COLUMN IF EXISTS show_ratings;
