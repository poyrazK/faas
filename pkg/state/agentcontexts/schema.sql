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

