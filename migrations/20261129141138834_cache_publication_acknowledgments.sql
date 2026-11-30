-- filename: 20261129141138834_cache_publication_acknowledgments.sql

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS response_cache_publication_gateways (
    publication_id uuid NOT NULL REFERENCES response_cache_publications(id) ON DELETE CASCADE,
    node_name text NOT NULL,
    boot_id uuid NOT NULL,
    generation bigint NOT NULL,
    PRIMARY KEY (publication_id, node_name)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE response_cache_publication_gateways;
-- +goose StatementEnd
