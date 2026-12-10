-- filename: 20261210120000100_mcp_listings_show_status.sql
-- migration-compat: expand
-- ADR-20261209184217 §3: a seller opts a listing into the public status
-- block. A constant default adds the column without rewriting the table.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE mcp_listings ADD COLUMN IF NOT EXISTS show_status boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE mcp_listings DROP COLUMN IF EXISTS show_status;
