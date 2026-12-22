-- filename: 20261222132013020_agent_cards.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 2: a hosted agent's card, declared in
-- gregale.yaml, stored with the production deployment that declared it. The
-- directory serves the card of the app's live production release, so a card
-- changes when the release that declares it goes live and follows a
-- rollback. search is the lowercase text a directory query matches.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_cards (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    card jsonb NOT NULL CHECK (jsonb_typeof(card) = 'object' AND octet_length(card::text) <= 80000),
    search text NOT NULL CHECK (char_length(search) <= 80000),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS agent_cards_app_idx ON agent_cards (app_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_cards;
-- +goose StatementEnd
