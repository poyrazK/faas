-- filename: 20261215112128987_publish_startup_cpu_boost.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-1741: retain the original signature for rolling upgrades. A boosted
-- boot shortens its provisional reservation only if publication commits.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_instance_on_generation(
    p_instance_id uuid, p_app_id uuid, p_deployment_id uuid, p_node_id uuid, p_wake_id uuid,
    p_expected_state text, p_target_state text, p_netns text, p_host_ip inet, p_guest_uid integer,
    p_config_fingerprint text, p_environment_id uuid, p_scope text, p_secret_fingerprint text,
    p_event_kind text, p_event_data jsonb, p_notify_channel text, p_notify_payload text,
    p_record_receipt boolean, p_receipt_scope text, p_boundary_at timestamptz, p_variables jsonb,
    p_secret_versions jsonb, p_all_secrets boolean, p_secret_refs jsonb, p_sidecar_secret_versions jsonb,
    p_guard_generation bigint, p_startup_cpu_boost_until timestamptz,
    OUT published instances, OUT snapshot_backoff_recorded boolean
) LANGUAGE plpgsql AS $$
DECLARE
    receipts integer;
    current_generation bigint;
BEGIN
    UPDATE instances SET netns = p_netns, host_ip = p_host_ip, guest_uid = p_guest_uid,
           started_at = clock_timestamp(), state = p_target_state,
           startup_cpu_boost_until = COALESCE(p_startup_cpu_boost_until, startup_cpu_boost_until)
     WHERE id = p_instance_id AND app_id = p_app_id AND deployment_id = p_deployment_id
       AND node_id = p_node_id AND wake_id = p_wake_id AND state = p_expected_state
       AND p_expected_state NOT IN ('warm', 'frozen')
    RETURNING * INTO published;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'instance is not in its admitted state'
            USING ERRCODE = '23514', CONSTRAINT = 'instance_publication_current';
    END IF;
    INSERT INTO runtime_instance_config_proofs(instance_id, wake_id, node_id, deployment_id, environment_id, scope,
                                               secret_fingerprint, config_fingerprint)
    VALUES (published.id, published.wake_id, published.node_id, published.deployment_id, p_environment_id, p_scope,
            p_secret_fingerprint, p_config_fingerprint)
    ON CONFLICT (instance_id) DO UPDATE SET wake_id = excluded.wake_id, node_id = excluded.node_id,
        deployment_id = excluded.deployment_id, environment_id = excluded.environment_id, scope = excluded.scope,
        secret_fingerprint = excluded.secret_fingerprint, config_fingerprint = excluded.config_fingerprint;
    IF p_event_kind IS NOT NULL THEN
        INSERT INTO events(actor, kind, subject, data) VALUES ('schedd', p_event_kind, p_instance_id, p_event_data);
    END IF;
    IF p_notify_channel IS NOT NULL THEN
        PERFORM pg_notify(p_notify_channel, p_notify_payload);
    END IF;
    SELECT EXISTS (SELECT 1 FROM deployments d WHERE d.id = published.deployment_id
                     AND (d.snapshot_miss_count <> 0 OR d.snapshot_miss_last_at IS NOT NULL
                          OR d.snapshot_miss_backoff_until IS NOT NULL))
      INTO snapshot_backoff_recorded;
    IF p_record_receipt THEN
        INSERT INTO instance_runtime_config_receipts(instance_id, wake_id, scope, boundary_at, variables, secret_versions,
                                                     all_secrets, secret_refs, sidecar_secret_versions)
        SELECT i.id, i.wake_id, d.scope, p_boundary_at, p_variables, p_secret_versions, p_all_secrets, p_secret_refs,
               p_sidecar_secret_versions
          FROM instances i JOIN deployments d ON d.id = i.deployment_id
         WHERE i.id = p_instance_id AND i.wake_id = p_wake_id AND i.state = 'running' AND d.scope = p_receipt_scope
        FOR UPDATE OF i
        ON CONFLICT (instance_id) DO UPDATE SET wake_id = excluded.wake_id, scope = excluded.scope,
            boundary_at = excluded.boundary_at, variables = excluded.variables, secret_versions = excluded.secret_versions,
            all_secrets = excluded.all_secrets, secret_refs = excluded.secret_refs,
            sidecar_secret_versions = excluded.sidecar_secret_versions, acknowledged_at = now()
        WHERE instance_runtime_config_receipts.wake_id <> excluded.wake_id OR
            (instance_runtime_config_receipts.scope = excluded.scope AND instance_runtime_config_receipts.boundary_at = excluded.boundary_at
             AND instance_runtime_config_receipts.variables = excluded.variables AND instance_runtime_config_receipts.secret_versions = excluded.secret_versions
             AND instance_runtime_config_receipts.all_secrets = excluded.all_secrets AND instance_runtime_config_receipts.secret_refs = excluded.secret_refs
             AND instance_runtime_config_receipts.sidecar_secret_versions = excluded.sidecar_secret_versions);
        GET DIAGNOSTICS receipts = ROW_COUNT;
        IF receipts <> 1 THEN
            RAISE EXCEPTION 'runtime config receipt does not match the instance'
                USING ERRCODE = '23514', CONSTRAINT = 'instance_runtime_config_receipt_current';
        END IF;
    END IF;
    -- Taken last, after every row lock above (ADR-1741 lock order).
    SELECT generation INTO current_generation FROM app_runtime_generations WHERE app_id = p_app_id FOR SHARE;
    IF NOT FOUND OR current_generation <> p_guard_generation THEN
        RAISE EXCEPTION 'app runtime generation moved'
            USING ERRCODE = '23514', CONSTRAINT = 'app_runtime_generation_current';
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DROP FUNCTION IF EXISTS publish_instance_on_generation(uuid, uuid, uuid, uuid, uuid, text, text, text, inet, integer, text, uuid, text, text, text, jsonb, text, text, boolean, text, timestamptz, jsonb, jsonb, boolean, jsonb, jsonb, bigint, timestamptz);
-- +goose StatementEnd
