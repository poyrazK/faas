-- Compile-time projection of the tables the agent context queries read.
-- Runtime schema is owned by migration 20261218210122914 (and, for
-- accounts, earlier migrations). This file never executes against a database.
CREATE TABLE accounts (
 id uuid NOT NULL,
 plan text NOT NULL
);

CREATE TABLE agent_context_packages (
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

CREATE TABLE agent_context_package_versions (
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

CREATE TABLE agent_context_version_files (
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

CREATE TABLE agent_context_blobs (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sha256     text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    body       bytea NOT NULL CHECK (octet_length(body) <= 16777216),
    size       integer NOT NULL CHECK (size = octet_length(body)),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, sha256)
);

CREATE TABLE agent_context_resolutions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    digest          text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    root_package_id uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    root_version    integer NOT NULL CHECK (root_version >= 1),
    body            jsonb NOT NULL CHECK (octet_length(body::text) <= 1048576),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_context_resolutions_digest_key UNIQUE (account_id, digest)
);


CREATE TABLE agent_context_digest_keys (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    key        bytea NOT NULL CHECK (octet_length(key) = 32),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_context_runs (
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

CREATE TABLE agent_context_turns (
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

CREATE TABLE agent_context_run_events (
    run_id        uuid NOT NULL REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    seq           integer NOT NULL CHECK (seq >= 1),
    created_at    timestamptz NOT NULL DEFAULT now(),
    kind          text NOT NULL CHECK (kind IN ('read', 'index', 'search', 'pin', 'context_change', 'inject', 'outcome', 'need')),
    resolution_id uuid,
    package       text NOT NULL DEFAULT '' CHECK (octet_length(package) <= 64),
    version       integer NOT NULL DEFAULT 0 CHECK (version >= 0),
    path          text NOT NULL DEFAULT '' CHECK (octet_length(path) <= 512),
    PRIMARY KEY (run_id, seq)
);

CREATE TABLE agent_context_run_outcomes (
    run_id      uuid PRIMARY KEY REFERENCES agent_context_runs(id) ON DELETE CASCADE,
    result      text NOT NULL CHECK (result IN ('success', 'failure', 'abandoned')),
    score       double precision CHECK (score IS NULL OR (score >= 0 AND score <= 1)),
    note        text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 280),
    recorded_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE apps (
 id uuid NOT NULL,
 account_id uuid NOT NULL,
 slug text NOT NULL,
 status text NOT NULL
);

CREATE TABLE outbound_integrations (
 id uuid NOT NULL,
 account_id uuid,
 name text NOT NULL,
 ai_provider text
);

CREATE TABLE outbound_app_bindings (
 account_id uuid NOT NULL,
 app_id uuid NOT NULL,
 integration_id uuid NOT NULL
);

CREATE TABLE agent_context_bindings (
    app_id         uuid NOT NULL,
    integration_id uuid NOT NULL,
    account_id     uuid NOT NULL,
    package        text NOT NULL,
    version        integer NOT NULL DEFAULT 0,
    inject         text NOT NULL DEFAULT 'pinned',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, integration_id)
);

CREATE TABLE agent_context_needs (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL,
    run_id          uuid,
    run_key         text NOT NULL,
    resolution_id   uuid,
    topic           text NOT NULL,
    topic_key       text NOT NULL,
    question        text NOT NULL,
    reason          text NOT NULL DEFAULT '',
    status          text NOT NULL,
    hits            jsonb NOT NULL DEFAULT '[]',
    answer_package  text NOT NULL DEFAULT '',
    answer_version  integer NOT NULL DEFAULT 0,
    answer_path     text NOT NULL DEFAULT '',
    answered_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_context_proposals (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         uuid NOT NULL,
    package_id         uuid NOT NULL,
    base_version       integer NOT NULL,
    version            integer,
    status             text NOT NULL,
    run_key            text NOT NULL DEFAULT '',
    correction         text NOT NULL,
    path               text NOT NULL DEFAULT '',
    draft_with         uuid,
    model              text NOT NULL DEFAULT '',
    draft_diff         text NOT NULL DEFAULT '',
    error_code         text NOT NULL DEFAULT '',
    claimed_until      timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
