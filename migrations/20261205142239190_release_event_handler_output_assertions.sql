-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE scenario_captured_events ADD COLUMN IF NOT EXISTS fixture_invocation_id uuid;

-- Workers predating event assertions cannot certify an opted-in check.
CREATE OR REPLACE FUNCTION guard_release_event_handler_output_assertions() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status = 'passed' AND EXISTS (
        SELECT 1 FROM jsonb_array_elements(NEW.policy->'fixtures') WITH ORDINALITY AS f(declaration, ordinal)
        WHERE jsonb_typeof(f.declaration->'expect_event') = 'object'
          AND (
            NEW.results->((f.ordinal - 1)::int)->>'name' IS DISTINCT FROM f.declaration->>'name'
            OR NEW.results->((f.ordinal - 1)::int)->'event_assertion' IS DISTINCT FROM jsonb_build_object(
                'source', f.declaration#>>'{expect_event,source}', 'type', f.declaration#>>'{expect_event,type}',
                'accepted_count', 1, 'status', 'passed')
            OR NOT EXISTS (
                SELECT 1 FROM scenario_test_action_policies p
                WHERE p.app_id = NEW.sandbox_app_id AND p.run_id = replace(NEW.deployment_id::text, '-', '')
                  AND p.network_mode = 'contained' AND p.sealed_at IS NOT NULL
            )
          )
    ) THEN
        RAISE EXCEPTION 'release event handler output assertions must pass against sealed capture'
            USING ERRCODE = '23514', CONSTRAINT = 'release_event_handler_output_assertions_required';
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER release_event_handler_output_assertions BEFORE UPDATE OF status ON release_event_handler_checks
    FOR EACH ROW EXECUTE FUNCTION guard_release_event_handler_output_assertions();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER release_event_handler_output_assertions ON release_event_handler_checks;
DROP FUNCTION guard_release_event_handler_output_assertions();
ALTER TABLE scenario_captured_events DROP COLUMN fixture_invocation_id;
-- +goose StatementEnd
