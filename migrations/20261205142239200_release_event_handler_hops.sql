-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE scenario_captured_events ADD COLUMN IF NOT EXISTS event_time text;

CREATE TABLE IF NOT EXISTS release_event_handler_check_subscribers (
    deployment_id uuid PRIMARY KEY REFERENCES release_event_handler_checks(deployment_id) ON DELETE CASCADE,
    source_deployment_id uuid NOT NULL,
    sandbox_app_id uuid REFERENCES apps(id) ON DELETE SET NULL,
    sandbox_deployment_id uuid REFERENCES deployments(id) ON DELETE SET NULL,
    artifact jsonb NOT NULL CHECK (jsonb_typeof(artifact) = 'object'),
    publisher_subscriptions jsonb NOT NULL CHECK (jsonb_typeof(publisher_subscriptions) = 'array'),
    subscriber_subscriptions jsonb NOT NULL CHECK (jsonb_typeof(subscriber_subscriptions) = 'array')
);

CREATE TABLE IF NOT EXISTS release_event_handler_check_hops (
    fixture_invocation_id uuid PRIMARY KEY REFERENCES release_event_handler_check_fixtures(invocation_id) ON DELETE CASCADE,
    invocation_id uuid NOT NULL UNIQUE,
    captured_event_id uuid NOT NULL,
    subscription_sha256 text NOT NULL CHECK (subscription_sha256 ~ '^[0-9a-f]{64}$')
);

-- Older workers cannot certify an opted-in subscriber without hop evidence.
CREATE OR REPLACE FUNCTION guard_release_event_handler_hops() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status = 'passed' AND jsonb_typeof(NEW.policy->'subscriber') = 'object' AND EXISTS (
        SELECT 1 FROM jsonb_array_elements(NEW.policy->'fixtures') WITH ORDINALITY f(declaration, ordinal)
        WHERE jsonb_typeof(f.declaration->'expect_event') = 'object' AND NOT EXISTS (
            SELECT 1 FROM release_event_handler_check_fixtures p
            JOIN release_event_handler_check_hops h ON h.fixture_invocation_id = p.invocation_id
            JOIN release_event_handler_check_subscribers s ON s.deployment_id = p.deployment_id
            JOIN invocations i ON i.id = h.invocation_id AND i.app_id = s.sandbox_app_id
            JOIN scenario_test_action_policies capture ON capture.app_id=s.sandbox_app_id
                AND capture.account_id=i.account_id AND capture.run_id=replace(NEW.deployment_id::text,'-','')
                AND capture.network_mode='contained' AND capture.sealed_at IS NOT NULL
            WHERE p.deployment_id=NEW.deployment_id AND p.ordinal=f.ordinal
              AND i.state='completed' AND i.outcome='success' AND i.replay_generation=0
              AND i.completed_at <= NEW.deadline_at
              AND NEW.results->((f.ordinal - 1)::int)->'delivery' @> jsonb_build_object(
                    'status','passed','stage','execution','invocation_id',h.invocation_id::text,
                    'subscription_sha256',h.subscription_sha256)
        )
    ) THEN
        RAISE EXCEPTION 'release event subscriber requires a successful isolated delivery'
            USING ERRCODE = '23514', CONSTRAINT = 'release_event_handler_hop_required';
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER release_event_handler_hop_gate BEFORE UPDATE OF status ON release_event_handler_checks
    FOR EACH ROW EXECUTE FUNCTION guard_release_event_handler_hops();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER release_event_handler_hop_gate ON release_event_handler_checks;
DROP FUNCTION guard_release_event_handler_hops();
DROP TABLE release_event_handler_check_hops;
DROP TABLE release_event_handler_check_subscribers;
ALTER TABLE scenario_captured_events DROP COLUMN event_time;
-- +goose StatementEnd
