-- filename: 20261225223117300_agent_seller_pages.sql
-- migration-compat: expand
-- ADR-20261222164500 amendment 8: the seller's name, colors, logo and domain
-- for its customers' agents page. apid writes it; the edge reads the domain.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- domain is one of the account's verified custom domains; the edge gives it
-- to the page. Removing the custom domain takes it off the page.
CREATE TABLE IF NOT EXISTS agent_seller_pages (
    account_id    uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    seller_name   text NOT NULL DEFAULT '' CHECK (char_length(seller_name) <= 100),
    home_url      text NOT NULL DEFAULT '' CHECK (octet_length(home_url) <= 2048),
    accent_color  text NOT NULL DEFAULT '' CHECK (accent_color ~ '^(#[0-9a-f]{6})?$'),
    domain        citext UNIQUE REFERENCES custom_domains(domain) ON DELETE SET NULL,
    logo          bytea CHECK (octet_length(logo) BETWEEN 1 AND 262144),
    logo_type     text CHECK (logo_type IN ('image/png', 'image/jpeg')),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_seller_pages_logo CHECK ((logo IS NULL) = (logo_type IS NULL))
);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_seller_pages;
