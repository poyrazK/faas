-- migration-compat: expand
-- filename: 20261205142239180_release_event_handler_check.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_handler_checks (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    policy jsonb NOT NULL CHECK (jsonb_typeof(policy) = 'object'),
    fixtures_sha256 text NOT NULL CHECK (fixtures_sha256 ~ '^[0-9a-f]{64}$'),
    artifact jsonb CHECK (jsonb_typeof(artifact) = 'object'),
    sandbox_app_id uuid REFERENCES apps(id) ON DELETE SET NULL,
    sandbox_deployment_id uuid REFERENCES deployments(id) ON DELETE SET NULL,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','passed','failed','timed_out')),
    code text NOT NULL DEFAULT '',
    started_at timestamptz,
    deadline_at timestamptz,
    next_check_at timestamptz,
    finished_at timestamptz,
    results jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(results) = 'array'),
    CHECK ((status = 'pending') = (started_at IS NULL)),
    CHECK ((status = 'running') = (next_check_at IS NOT NULL)),
    CHECK ((status IN ('passed','failed','timed_out')) = (finished_at IS NOT NULL)),
    CHECK ((deadline_at IS NULL) = (started_at IS NULL) AND (artifact IS NULL) = (started_at IS NULL))
);

CREATE TABLE IF NOT EXISTS release_event_handler_check_fixtures (
    invocation_id uuid PRIMARY KEY,
    deployment_id uuid NOT NULL REFERENCES release_event_handler_checks(deployment_id) ON DELETE CASCADE,
    ordinal integer NOT NULL CHECK (ordinal > 0),
    name text NOT NULL CHECK (name <> ''),
    expected_result jsonb,
    require_ack boolean NOT NULL,
    UNIQUE (deployment_id, ordinal)
);

CREATE INDEX IF NOT EXISTS release_event_handler_checks_due_idx
    ON release_event_handler_checks(next_check_at, deployment_id) WHERE status = 'running';

-- Only immutable artifact and launch inputs are used. The rehearsal has its own
-- app, variables, identity and bindings and shares no production snapshot.
CREATE OR REPLACE FUNCTION release_event_handler_artifact(d deployments) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $$
SELECT jsonb_build_object('rootfs', d.rootfs_key, 'bytes', d.rootfs_bytes,
    'build', d.build_id, 'image', d.image_digest, 'runtime_base', d.runtime_base,
    'handler', d.handler, 'entrypoint', d.override_entrypoint, 'cmd', d.override_cmd,
    'port', d.override_port, 'healthcheck', d.override_healthcheck,
    'inferred_profile', d.inferred_profile, 'hosting_profile', d.api_hosting_receipt->'profile',
    'hosting_source_kind', d.api_hosting_receipt#>'{source,kind}',
    'full_rootfs', d.full_rootfs_override, 'full_rootfs_auto', d.full_rootfs_allow_auto, 'sidecars', d.sidecars)
$$;

CREATE OR REPLACE FUNCTION capture_release_event_handler_check() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE p jsonb;
BEGIN
    p := NEW.release_config->'event_handler_check';
    IF p IS NULL OR p = 'null'::jsonb THEN RETURN NEW; END IF;
    IF NOT EXISTS (SELECT 1 FROM deployments d WHERE d.id = NEW.deployment_id
        AND d.scope IN ('default','prod','production') AND d.traffic_percent = 0
        AND d.traffic_percent_explicit AND d.canary_total_steps = 0
        AND d.sidecars = '[]'::jsonb AND d.environment_workload_runtime IS NULL) THEN
        RAISE EXCEPTION 'event handler check requires a 0%% production deployment'
            USING ERRCODE = '23514', CONSTRAINT = 'release_event_handler_check_stage';
    END IF;
    INSERT INTO release_event_handler_checks(deployment_id, policy, fixtures_sha256)
    VALUES (NEW.deployment_id, p, encode(sha256(convert_to(p::text, 'UTF8')), 'hex'));
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER release_event_handler_check_policy AFTER INSERT ON deployment_event_subscription_intents
    FOR EACH ROW EXECUTE FUNCTION capture_release_event_handler_check();

CREATE OR REPLACE FUNCTION guard_release_event_handler_check() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status <> 'live' OR NEW.traffic_percent <= 0 OR NEW.scope NOT IN ('default','prod','production') THEN
        RETURN NEW;
    END IF;
    IF OLD.status = 'live' AND NEW.traffic_percent <= OLD.traffic_percent AND NEW.app_id = OLD.app_id
        AND NEW.scope = OLD.scope AND release_event_handler_artifact(NEW) = release_event_handler_artifact(OLD) THEN
        RETURN NEW;
    END IF;
    IF EXISTS (SELECT 1 FROM release_event_handler_checks c WHERE c.deployment_id = NEW.id
        AND (c.status <> 'passed' OR c.artifact IS DISTINCT FROM release_event_handler_artifact(NEW))) THEN
        RAISE EXCEPTION 'event handler check must pass for this deployment artifact'
            USING ERRCODE = '23514', CONSTRAINT = 'release_event_handler_check_required';
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER release_event_handler_check_traffic BEFORE UPDATE OF status, traffic_percent, scope, app_id,
    rootfs_key, rootfs_bytes, build_id, image_digest, runtime_base, handler, override_entrypoint,
    override_cmd, override_port, override_healthcheck, inferred_profile, api_hosting_receipt,
    full_rootfs_override, full_rootfs_allow_auto, sidecars ON deployments
    FOR EACH ROW EXECUTE FUNCTION guard_release_event_handler_check();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER release_event_handler_check_traffic ON deployments;
DROP FUNCTION guard_release_event_handler_check();
DROP TRIGGER release_event_handler_check_policy ON deployment_event_subscription_intents;
DROP FUNCTION capture_release_event_handler_check();
DROP FUNCTION release_event_handler_artifact(deployments);
DROP TABLE release_event_handler_check_fixtures;
DROP TABLE release_event_handler_checks;
-- +goose StatementEnd
