-- Compile-time projection of the web agent tables. The migration
-- *_web_agent_live_settings.sql, *_web_agent_tests.sql and
-- *_web_agent_services.sql own them; this never runs against a database.
CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL);
CREATE TABLE web_agents (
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
    updated_at     timestamptz NOT NULL DEFAULT now(),
    tests          jsonb NOT NULL DEFAULT '[]',
    services       jsonb NOT NULL DEFAULT '[]'
);
CREATE TABLE web_agent_versions (
    app_id     uuid NOT NULL REFERENCES web_agents (app_id) ON DELETE CASCADE,
    revision   bigint NOT NULL CHECK (revision >= 1),
    settings   jsonb NOT NULL CHECK (jsonb_typeof(settings) = 'object' AND octet_length(settings::text) <= 400000),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, revision)
);
CREATE TABLE web_agent_pages (
    app_id   uuid NOT NULL REFERENCES web_agents (app_id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    url      text NOT NULL CHECK (octet_length(url) BETWEEN 1 AND 2048),
    title    text NOT NULL CHECK (octet_length(title) <= 4096),
    text     text NOT NULL CHECK (octet_length(text) BETWEEN 1 AND 100000),
    PRIMARY KEY (app_id, position)
);
CREATE TABLE web_agent_test_runs (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id             uuid NOT NULL REFERENCES web_agents (app_id) ON DELETE CASCADE,
    state              text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'passed', 'failed', 'error')),
    revision           bigint NOT NULL CHECK (revision >= 1),
    settings           jsonb NOT NULL CHECK (jsonb_typeof(settings) = 'object' AND octet_length(settings::text) <= 400000),
    tests              jsonb NOT NULL CHECK (jsonb_typeof(tests) = 'array' AND octet_length(tests::text) <= 400000),
    results            jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(results) = 'object' AND octet_length(results::text) <= 2000000),
    url                text NOT NULL CHECK (octet_length(url) <= 2048),
    publish            boolean NOT NULL DEFAULT false,
    published_revision bigint,
    invocation_id      text NOT NULL DEFAULT '' CHECK (octet_length(invocation_id) <= 128),
    detail             text NOT NULL DEFAULT '' CHECK (octet_length(detail) <= 2000),
    created_at         timestamptz NOT NULL DEFAULT now(),
    active_at          timestamptz NOT NULL DEFAULT now(),
    finished_at        timestamptz
);
