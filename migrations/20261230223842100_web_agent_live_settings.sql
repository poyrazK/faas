-- filename: 20261230223842100_web_agent_live_settings.sql
-- migration-compat: expand
-- ADR-20261223163000 decisions 14 and 15: settings and site pages of web
-- agents, which a running agent reads without a deploy.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- One row per agent whose settings are kept here instead of in its files.
-- hosted marks an agent Gregale deployed itself, from the starter.
-- reads and reads_hour count how often its site was read in that hour.
-- seen_revision and seen_at say what the running agent last picked up.
CREATE TABLE IF NOT EXISTS web_agents (
    app_id         uuid PRIMARY KEY REFERENCES apps (id) ON DELETE CASCADE,
    hosted         boolean NOT NULL DEFAULT false,
    revision       bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
    settings       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object' AND octet_length(settings::text) <= 400000),
    pages_revision bigint NOT NULL DEFAULT 0 CHECK (pages_revision >= 0),
    site_url       text NOT NULL DEFAULT '' CHECK (octet_length(site_url) <= 2048),
    site_more      boolean NOT NULL DEFAULT false,
    site_read_at   timestamptz,
    reads_hour     timestamptz,
    reads          integer NOT NULL DEFAULT 0 CHECK (reads >= 0),
    seen_revision  bigint,
    seen_at        timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- Earlier settings, to go back to.
CREATE TABLE IF NOT EXISTS web_agent_versions (
    app_id     uuid NOT NULL REFERENCES web_agents (app_id) ON DELETE CASCADE,
    revision   bigint NOT NULL CHECK (revision >= 1),
    settings   jsonb NOT NULL CHECK (jsonb_typeof(settings) = 'object' AND octet_length(settings::text) <= 400000),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, revision)
);

-- What Gregale read of the agent's site.
CREATE TABLE IF NOT EXISTS web_agent_pages (
    app_id   uuid NOT NULL REFERENCES web_agents (app_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    url      text NOT NULL CHECK (octet_length(url) BETWEEN 1 AND 2048),
    title    text NOT NULL CHECK (octet_length(title) <= 4096),
    text     text NOT NULL CHECK (octet_length(text) BETWEEN 1 AND 100000),
    PRIMARY KEY (app_id, position)
);

-- +goose Down
DROP TABLE IF EXISTS web_agent_pages;
DROP TABLE IF EXISTS web_agent_versions;
DROP TABLE IF EXISTS web_agents;
