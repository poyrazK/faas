-- Projection of the tables secretd writes (ADR-20261110210000 §3–4),
-- from migration 20261111124927540.
CREATE TABLE secret_grants (
    app_id             uuid        NOT NULL,
    node_id            uuid        NOT NULL,
    granted_by_node_id uuid        NOT NULL,
    granted_at         timestamptz NOT NULL DEFAULT now(),
    expires_at         timestamptz NOT NULL,
    PRIMARY KEY (app_id, node_id)
);

CREATE TABLE secret_open_audit (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id   uuid        NOT NULL,
    app_id    uuid,
    job_id    uuid,
    postgres_database_task_id uuid,
    via       text        NOT NULL,
    entries   integer     NOT NULL,
    opened_at timestamptz NOT NULL DEFAULT now()
);

-- Projection of crash_captures (ADR-733), read by OpenCaptureKey: only the
-- columns secretd reads.
CREATE TABLE crash_captures (
    id         uuid  NOT NULL PRIMARY KEY,
    app_id     uuid  NOT NULL,
    status     text  NOT NULL,
    sealed_key bytea
);

-- Projection of snapshots, read by OpenCaptureKey for sealed park and warm
-- snapshots (ADR-20261110210000 slice 3d-3): only the columns secretd reads.
CREATE TABLE snapshots (
    id                uuid        NOT NULL PRIMARY KEY,
    deployment_id     uuid        NOT NULL,
    created_at        timestamptz NOT NULL,
    delete_pending    boolean     NOT NULL,
    sealed_key        bytea,
    sealed_capture_id uuid
);

-- Projection of app_secrets: the key and ciphertext OpenAppSecrets reads by
-- reference (ADR-20261110210000 slice 3d-4).
CREATE TABLE app_secrets (
    app_id     uuid  NOT NULL,
    scope      text  NOT NULL,
    key        text  NOT NULL,
    ciphertext bytea NOT NULL,
    PRIMARY KEY (app_id, scope, key)
);

-- Projection of app_log_drains: the sealed header OpenLogDrainHeader reads by
-- reference (ADR-20261110210000 slice 3f).
CREATE TABLE app_log_drains (
    id                 uuid  NOT NULL PRIMARY KEY,
    app_id             uuid  NOT NULL,
    auth_header_sealed bytea
);

-- Projection of triggers: the sealed config OpenTriggerConfig reads by
-- reference (ADR-20261110210000 slice 3g).
CREATE TABLE triggers (
    id     uuid  NOT NULL PRIMARY KEY,
    app_id uuid,
    kind   text  NOT NULL,
    config jsonb NOT NULL
);

-- Projections of edge_rule_header_secrets and edge_rules: the sealed value
-- OpenEdgeHeaderSecret reads by reference, and the rules that reference it
-- (ADR-20261110210000 slice 3i).
CREATE TABLE edge_rule_header_secrets (
    id         uuid  NOT NULL PRIMARY KEY,
    app_id     uuid  NOT NULL,
    ciphertext bytea NOT NULL
);

CREATE TABLE edge_rules (
    id     uuid  NOT NULL PRIMARY KEY,
    app_id uuid  NOT NULL,
    kind   text  NOT NULL,
    action jsonb NOT NULL
);

-- Projections of consumer_credentials and api_consumers: a consumer's
-- sealed upstream credential, opened per call for the node running the app
-- (ADR-20261206150000 §3).
CREATE TABLE consumer_credentials (
    account_id   uuid  NOT NULL,
    app_id       uuid  NOT NULL,
    consumer_id  uuid  NOT NULL,
    name         text  NOT NULL,
    sealed_value bytea NOT NULL,
    PRIMARY KEY (consumer_id, name)
);

CREATE TABLE api_consumers (
    id         uuid NOT NULL PRIMARY KEY,
    account_id uuid NOT NULL,
    app_id     uuid NOT NULL,
    status     text NOT NULL,
    revoked_at timestamptz
);

-- Projection of app_registry_credentials: the sealed password RegistryFetch
-- opens on the control plane (ADR-20261110210000 slice 3j).
CREATE TABLE app_registry_credentials (
    app_id             uuid  NOT NULL,
    registry           text  NOT NULL,
    username           text  NOT NULL,
    password_encrypted bytea NOT NULL
);

-- Projection of project_registry_credentials: the credential an app pulls
-- with when it holds none of its own for the host (ADR-20261205140000).
CREATE TABLE project_registry_credentials (
    account_id         uuid  NOT NULL,
    project_id         uuid  NOT NULL,
    registry           text  NOT NULL,
    username           text  NOT NULL,
    password_encrypted bytea NOT NULL
);

-- Projection of deployment_image_preparations: the node a deployment's image
-- preparation runs on, which may pull the app's private images
-- (ADR-20261110210000 slice 3j-2).
CREATE TABLE deployment_image_preparations (
    deployment_id uuid        NOT NULL PRIMARY KEY,
    node_name     text        NOT NULL,
    phase         text        NOT NULL,
    updated_at    timestamptz NOT NULL
);

-- Projection of deployments: which app a deployment belongs to
-- (ADR-20261110210000 slice 3j-2), and the registry repositories its builds
-- may pull (slice 3j-4).
CREATE TABLE deployments (
    id                   uuid NOT NULL PRIMARY KEY,
    app_id               uuid NOT NULL,
    build_registry_scope text[],
    inferred_profile     jsonb,
    status               text NOT NULL,
    scope                text NOT NULL,
    agents               jsonb,
    serving_ended_at     timestamptz
);

-- Projections of job_registry_credentials and jobs: a job's registry
-- credential and the node holding its materialization lease
-- (ADR-20261110210000 slice 3j-2b).
CREATE TABLE job_registry_credentials (
    job_id             uuid  NOT NULL,
    registry           text  NOT NULL,
    username           text  NOT NULL,
    password_encrypted bytea NOT NULL
);

CREATE TABLE jobs (
    id                                uuid NOT NULL PRIMARY KEY,
    image_materialization_lease_owner text,
    image_materialization_lease_until timestamptz
);

-- Projection of builds: the node running a build, recorded when it was
-- claimed (ADR-20261110210000 slice 3j-3).
CREATE TABLE builds (
    id                uuid NOT NULL PRIMARY KEY,
    deployment_id     uuid NOT NULL,
    status            text NOT NULL,
    started_at        timestamptz,
    builder_node_name text
);

CREATE TABLE managed_postgres_cutovers (
 id uuid PRIMARY KEY, account_id uuid NOT NULL, app_id uuid NOT NULL,
 target_database_id uuid NOT NULL, target_backend_id text NOT NULL,
 target_backend_fingerprint text NOT NULL, target_resource_id text NOT NULL,
 target_generation bigint NOT NULL, state text NOT NULL,
 lease_token text, lease_until timestamptz
);
CREATE TABLE managed_postgres_cutover_credentials (
 id uuid PRIMARY KEY, cutover_id uuid NOT NULL, environment_key text NOT NULL,
 access text NOT NULL, state text NOT NULL, provider_identity_id text,
 credential_ref text, ciphertext bytea, kid text, value_hash text
);
CREATE TABLE managed_postgres_databases (
 id uuid PRIMARY KEY, account_id uuid NOT NULL, state text NOT NULL,
 backend_id text NOT NULL, backend_fingerprint text NOT NULL,
 provider_resource_id text, desired_generation bigint NOT NULL, postgres_major smallint NOT NULL
);
CREATE TABLE secret_verification_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 account_id uuid NOT NULL, app_id uuid NOT NULL, cutover_id uuid NOT NULL,
 credential_id uuid NOT NULL, verified_at timestamptz NOT NULL DEFAULT now()
);

-- Projections for storage grants (ADR-20261117190000 slice 2): where an
-- app's or a job's instances run, and which node runs an account's sandbox
-- sessions.
CREATE TABLE instances (
    id            uuid NOT NULL PRIMARY KEY,
    app_id        uuid,
    job_id        uuid,
    node_id       uuid NOT NULL,
    state         text NOT NULL
);

CREATE TABLE sandbox_sessions (
    id         uuid NOT NULL PRIMARY KEY,
    account_id uuid NOT NULL,
    node_id    text,
    placed_node_id text,
    state      text NOT NULL,
    kind       text NOT NULL,
    paused_at  timestamptz,
    template_id  uuid,
    image_job_id uuid,
    requires_app_read boolean NOT NULL,
    pinned_template_rootfs_key text,
    pinned_registry_rootfs_key text,
    close_requested_at timestamptz,
    lease_expires_at timestamptz,
    browser_profile_id uuid,
    browser_profile_mode text
);

-- Projections of the tables that place a profile's, an agent run's and an
-- agent context's files on a node (ADR-20261117190000 amendment 4).
CREATE TABLE sandbox_browser_profiles (
    id         uuid NOT NULL PRIMARY KEY,
    account_id uuid NOT NULL
);

CREATE TABLE agent_runs (
    id            uuid    NOT NULL PRIMARY KEY,
    account_id    uuid    NOT NULL,
    agent_id      uuid    NOT NULL,
    agent_version integer NOT NULL,
    state         text    NOT NULL,
    node_id       text,
    trigger       text    NOT NULL,
    lease_token   text,
    lease_expires_at timestamptz,
    workflow_run_id  uuid
);

CREATE TABLE agent_versions (
    agent_id      uuid    NOT NULL,
    version       integer NOT NULL,
    harness_image text,
    egress        jsonb,
    PRIMARY KEY (agent_id, version)
);

CREATE TABLE agent_images (
    account_id uuid NOT NULL,
    digest     text NOT NULL,
    app_id     uuid NOT NULL,
    PRIMARY KEY (account_id, digest)
);

CREATE TABLE agent_context_versions (
    id                uuid NOT NULL PRIMARY KEY,
    account_id        uuid NOT NULL,
    status            text NOT NULL,
    build_owner       text NOT NULL,
    build_lease_until timestamptz
);

-- Projection of agent_setups: the node building one of an account's agent
-- setups (ADR-20261231150500 §4).
CREATE TABLE agent_setups (
    id               uuid NOT NULL PRIMARY KEY,
    account_id       uuid NOT NULL,
    state            text NOT NULL,
    lease_owner      text,
    lease_expires_at timestamptz
);

-- Projection of sandbox_volume_uploads: the nodes writing an account's volume
-- files now (ADR-20261117190000 amendment 3).
CREATE TABLE sandbox_volume_uploads (
    id              uuid NOT NULL PRIMARY KEY,
    account_id      uuid NOT NULL,
    state           text NOT NULL,
    claimed_until   timestamptz,
    writer_node_ids text[] NOT NULL
);

CREATE TABLE sandbox_templates (
    id     uuid NOT NULL PRIMARY KEY,
    app_id uuid NOT NULL
);

-- Projection of shared_image_layers: the node building a shared image copy
-- (ADR-20261225133000).
CREATE TABLE shared_image_layers (
    id           uuid NOT NULL PRIMARY KEY,
    builder_node text NOT NULL,
    ready_at     timestamptz
);

CREATE TABLE storage_grant_audit (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id       uuid        NOT NULL,
    subject_class text        NOT NULL,
    subject_id    uuid        NOT NULL,
    app_id        uuid,
    access        text        NOT NULL,
    objects       integer     NOT NULL,
    granted_at    timestamptz NOT NULL DEFAULT now()
);

-- Projections of deployment_verification_leases and app_verification_contracts:
-- the node verifying a deployment and the contract whose header secret
-- references OpenVerificationSecrets opens (ADR-20261122220000 amendment 2).
CREATE TABLE deployment_verification_leases (
    deployment_id uuid        NOT NULL PRIMARY KEY,
    app_id        uuid        NOT NULL,
    node_name     text        NOT NULL,
    expires_at    timestamptz NOT NULL
);

CREATE TABLE app_verification_contracts (
    app_id   uuid  NOT NULL PRIMARY KEY,
    contract jsonb NOT NULL
);

-- Projection of mcp_listings: the probe secret the MCP tool contract gate
-- opens (ADR-20261127191645).
CREATE TABLE mcp_listings (
    app_id       uuid  NOT NULL PRIMARY KEY,
    contract     jsonb,
    probe_secret text  NOT NULL DEFAULT ''
);

-- Projections for `gregale env exec` (ADR-20261128195037 §3): an app's
-- project, whether that project's environment is protected, and secretd's
-- record of every developer open.
CREATE TABLE apps (
    id              uuid  NOT NULL PRIMARY KEY,
    account_id      uuid,
    project_id      uuid,
    manifest        jsonb NOT NULL,
    preview_of_slug text
);

CREATE TABLE project_environments (
    project_id uuid    NOT NULL,
    slug       text    NOT NULL,
    protected  boolean NOT NULL DEFAULT false
);

CREATE TABLE secret_developer_open_audit (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id uuid        NOT NULL,
    app_id     uuid        NOT NULL,
    scope      text        NOT NULL,
    user_id    uuid        NOT NULL,
    entries    integer     NOT NULL,
    opened_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE secret_groups (
    id         uuid        NOT NULL,
    account_id uuid        NOT NULL,
    name       text        NOT NULL
);

CREATE TABLE secret_group_values (
    group_id   uuid  NOT NULL,
    account_id uuid  NOT NULL,
    key        text  NOT NULL,
    ciphertext bytea NOT NULL
);

CREATE TABLE sandbox_credential_seal_audit (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id     uuid        NOT NULL,
    group_id       uuid        NOT NULL,
    key            text        NOT NULL,
    credential_set uuid        NOT NULL,
    created_by     text        NOT NULL,
    sealed_at      timestamptz NOT NULL DEFAULT now()
);

-- Projection of postgres_database_tasks (ADR-20261204214006 amendment 2),
-- read by OpenPostgresDatabaseTaskLogin.
CREATE TABLE postgres_database_tasks (
    id                    uuid PRIMARY KEY,
    account_id            uuid        NOT NULL,
    database_id           uuid        NOT NULL,
    status                text        NOT NULL,
    lease_token           uuid,
    lease_owner           text,
    lease_expires_at      timestamptz,
    cancel_requested_at   timestamptz,
    credential_ciphertext bytea,
    login_disabled_at     timestamptz
);

CREATE TABLE sandbox_registry_credential_seal_audit (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id     uuid        NOT NULL,
    project_id     uuid        NOT NULL,
    registry       text        NOT NULL,
    credential_set uuid        NOT NULL,
    created_by     text        NOT NULL,
    sealed_at      timestamptz NOT NULL DEFAULT now()
);

-- What secretd reads to seal an agent run's secrets (ADR-20261226200000 §6),
-- beside agent_runs and agent_versions above.
CREATE TABLE secret_group_links (
    group_id   uuid NOT NULL,
    account_id uuid NOT NULL,
    project_id uuid,
    app_id     uuid
);

CREATE TABLE agents (
    id     uuid NOT NULL,
    app_id uuid,
    name   text NOT NULL,
    state  text NOT NULL
);

CREATE TABLE agent_run_fanout_members (
    run_id        uuid NOT NULL PRIMARY KEY,
    fanout_run_id uuid NOT NULL
);

CREATE TABLE workflow_runs (
    id            uuid NOT NULL PRIMARY KEY,
    app_id        uuid NOT NULL,
    deployment_id uuid
);

CREATE TABLE agent_rollouts (
    agent_id   uuid    NOT NULL,
    to_version integer NOT NULL,
    state      text    NOT NULL
);

CREATE FUNCTION agent_version_content(p_agent uuid, p_version integer) RETURNS integer LANGUAGE sql AS $$ SELECT 1 $$;
