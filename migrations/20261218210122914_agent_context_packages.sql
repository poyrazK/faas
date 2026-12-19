-- filename: 20261218210122914_agent_context_packages.sql
-- migration-compat: expand
-- ADR-20261218233807 §1: agent context packages. apid writes every row:
-- a package, its immutable numbered versions, each version's files, the
-- account's content-addressed file bytes (deduplicated across versions and
-- packages), and resolutions pinned to exact versions; then context runs
-- (§4–5, below), and the context an AI binding injects (§3). New tables
-- only, so older binaries keep working while this lands.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_context_packages (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id            uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name                  text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    description           text NOT NULL DEFAULT '' CHECK (octet_length(description) <= 280),
    live_version          integer CHECK (live_version IS NULL OR live_version >= 1),
    previous_live_version integer CHECK (previous_live_version IS NULL OR previous_live_version >= 1),
    next_version          integer NOT NULL DEFAULT 1 CHECK (next_version >= 1),
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_context_packages_name_key UNIQUE (account_id, name)
);

CREATE TABLE IF NOT EXISTS agent_context_package_versions (
    package_id    uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    version       integer NOT NULL CHECK (version >= 1),
    account_id    uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    digest        text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    manifest      jsonb NOT NULL CHECK (octet_length(manifest::text) <= 65536),
    warnings      jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(warnings) = 'array'),
    file_count    integer NOT NULL CHECK (file_count BETWEEN 1 AND 1024),
    total_bytes   bigint NOT NULL CHECK (total_bytes BETWEEN 0 AND 16777216),
    total_tokens  integer NOT NULL CHECK (total_tokens >= 0),
    note          text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 280),
    created_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (package_id, version)
);
CREATE INDEX IF NOT EXISTS agent_context_package_versions_account_idx ON agent_context_package_versions (account_id);

CREATE TABLE IF NOT EXISTS agent_context_version_files (
    package_id  uuid NOT NULL,
    version     integer NOT NULL,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    path        text NOT NULL CHECK (octet_length(path) BETWEEN 1 AND 512),
    sha256      text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size        integer NOT NULL CHECK (size >= 0),
    tokens      integer NOT NULL CHECK (tokens >= 0),
    title       text NOT NULL DEFAULT '' CHECK (octet_length(title) <= 512),
    description text NOT NULL DEFAULT '' CHECK (octet_length(description) <= 512),
    PRIMARY KEY (package_id, version, path),
    FOREIGN KEY (package_id, version) REFERENCES agent_context_package_versions (package_id, version) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_context_version_files_blob_idx ON agent_context_version_files (account_id, sha256);

CREATE TABLE IF NOT EXISTS agent_context_blobs (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sha256     text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    body       bytea NOT NULL CHECK (octet_length(body) <= 16777216),
    size       integer NOT NULL CHECK (size = octet_length(body)),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, sha256)
);

CREATE TABLE IF NOT EXISTS agent_context_resolutions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    digest          text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    root_package_id uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    root_version    integer NOT NULL CHECK (root_version >= 1),
    body            jsonb NOT NULL CHECK (octet_length(body::text) <= 1048576),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_context_resolutions_digest_key UNIQUE (account_id, digest)
);
CREATE INDEX IF NOT EXISTS agent_context_resolutions_root_idx ON agent_context_resolutions (root_package_id, root_version);

COMMENT ON TABLE agent_context_packages IS 'ADR-20261218233807 §1 agent context packages; apid only.';
COMMENT ON TABLE agent_context_blobs IS 'ADR-20261218233807 §1 content-addressed package file bytes per account; plain text, never sealed; apid only.';

-- ADR-20261218233807 §4–5: context runs and the inspector. outboundd
-- upserts runs and appends turns when it settles a context-run call; apid
-- upserts runs and appends events on context reads, and writes outcomes.
-- Turns hold sizes, token shares and keyed digests, never text. The digest
-- key is per account, so digests cannot be compared across accounts or
-- guessed without it; it never leaves the database and the daemons.
CREATE TABLE IF NOT EXISTS agent_context_digest_keys (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    key        bytea NOT NULL CHECK (octet_length(key) = 32),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS agent_context_runs (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id          uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    run_key             text NOT NULL CHECK (run_key ~ '^[A-Za-z0-9._:@+=|-]{1,128}$'),
    source              text NOT NULL CHECK (source IN ('header', 'agent_run', 'execution')),
    resolution_id       uuid REFERENCES agent_context_resolutions(id) ON DELETE SET NULL,
    turn_count          integer NOT NULL DEFAULT 0 CHECK (turn_count >= 0),
    event_count         integer NOT NULL DEFAULT 0 CHECK (event_count >= 0),
    input_tokens        bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    cached_input_tokens bigint NOT NULL DEFAULT 0 CHECK (cached_input_tokens >= 0),
    output_tokens       bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cost_millicents     bigint NOT NULL DEFAULT 0 CHECK (cost_millicents >= 0),
    context_changes     integer NOT NULL DEFAULT 0 CHECK (context_changes >= 0),
    created_at          timestamptz NOT NULL DEFAULT now(),
    last_at             timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_context_runs_key UNIQUE (account_id, run_key)
);
CREATE INDEX IF NOT EXISTS agent_context_runs_recent_idx ON agent_context_runs (account_id, last_at DESC, id);
CREATE INDEX IF NOT EXISTS agent_context_runs_sweep_idx ON agent_context_runs (last_at);
CREATE INDEX IF NOT EXISTS agent_context_runs_resolution_idx ON agent_context_runs (resolution_id) WHERE resolution_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_context_turns (
    run_id              uuid NOT NULL REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    n                   integer NOT NULL CHECK (n >= 1),
    created_at          timestamptz NOT NULL DEFAULT now(),
    integration_id      uuid,
    call_id             text NOT NULL DEFAULT '' CHECK (octet_length(call_id) <= 128),
    model               text NOT NULL DEFAULT '' CHECK (octet_length(model) <= 256),
    usage_known         boolean NOT NULL,
    input_tokens        bigint NOT NULL CHECK (input_tokens >= 0),
    cached_input_tokens bigint NOT NULL CHECK (cached_input_tokens >= 0),
    output_tokens       bigint NOT NULL CHECK (output_tokens >= 0),
    cost_millicents     bigint NOT NULL CHECK (cost_millicents >= 0),
    content_kept        boolean NOT NULL DEFAULT false,
    segments            jsonb NOT NULL CHECK (jsonb_typeof(segments) = 'array' AND octet_length(segments::text) <= 262144),
    PRIMARY KEY (run_id, n)
);

CREATE TABLE IF NOT EXISTS agent_context_run_events (
    run_id        uuid NOT NULL REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    seq           integer NOT NULL CHECK (seq >= 1),
    created_at    timestamptz NOT NULL DEFAULT now(),
    kind          text NOT NULL CHECK (kind IN ('read', 'index', 'search', 'pin', 'context_change', 'inject', 'outcome')),
    resolution_id uuid,
    package       text NOT NULL DEFAULT '' CHECK (octet_length(package) <= 64),
    version       integer NOT NULL DEFAULT 0 CHECK (version >= 0),
    path          text NOT NULL DEFAULT '' CHECK (octet_length(path) <= 512),
    PRIMARY KEY (run_id, seq)
);

CREATE TABLE IF NOT EXISTS agent_context_run_outcomes (
    run_id      uuid PRIMARY KEY REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    result      text NOT NULL CHECK (result IN ('success', 'failure', 'abandoned')),
    score       double precision CHECK (score IS NULL OR (score >= 0 AND score <= 1)),
    note        text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 280),
    recorded_at timestamptz NOT NULL DEFAULT now()
);

-- ADR-20261218233807 §3: an app's AI binding can name a context to inject
-- into every call it makes through that integration. The row goes with the
-- binding.
CREATE TABLE IF NOT EXISTS agent_context_bindings (
    app_id         uuid NOT NULL,
    integration_id uuid NOT NULL,
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package        text NOT NULL CHECK (package ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    version        integer NOT NULL DEFAULT 0 CHECK (version >= 0),
    inject         text NOT NULL DEFAULT 'pinned' CHECK (inject IN ('pinned')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, integration_id),
    FOREIGN KEY (app_id, integration_id) REFERENCES outbound_app_bindings (app_id, integration_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_context_bindings_account_idx ON agent_context_bindings (account_id);
COMMENT ON TABLE agent_context_bindings IS 'ADR-20261218233807 §3 the context an AI binding injects (version 0 is live); apid writes, outboundd reads.';

COMMENT ON TABLE agent_context_turns IS 'ADR-20261218233807 §5 one model call of a context run: sizes, token shares and keyed digests, never text; outboundd only.';
COMMENT ON TABLE agent_context_digest_keys IS 'ADR-20261218233807 §5 per-account HMAC key for segment digests; never returned by the API.';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_bindings;
DROP TABLE IF EXISTS agent_context_run_outcomes;
DROP TABLE IF EXISTS agent_context_run_events;
DROP TABLE IF EXISTS agent_context_turns;
DROP TABLE IF EXISTS agent_context_runs;
DROP TABLE IF EXISTS agent_context_digest_keys;
DROP TABLE IF EXISTS agent_context_resolutions;
DROP TABLE IF EXISTS agent_context_blobs;
DROP TABLE IF EXISTS agent_context_version_files;
DROP TABLE IF EXISTS agent_context_package_versions;
DROP TABLE IF EXISTS agent_context_packages;
