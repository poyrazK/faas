-- adr: 20261112140000
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Stamp every full production activation with a capture intent, including a
-- restored release. Older intents stay durable when a later release opts out.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION commit_changes_note_promotion() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.commit_changes_intent IS NULL OR NEW.scope NOT IN ('','default','production')
    OR NEW.status <> 'live' OR NEW.traffic_percent <> 100
    OR NEW.rollout_state IN ('aborted','rolling_out')
    OR (NEW.canary_total_steps <> 0 AND NEW.rollout_state <> 'complete') THEN
  RETURN NEW;
 END IF;
 IF TG_OP = 'UPDATE' AND OLD.scope IN ('','default','production')
    AND OLD.status = 'live' AND OLD.traffic_percent = 100
    AND OLD.rollout_state NOT IN ('aborted','rolling_out')
    AND (OLD.canary_total_steps = 0 OR OLD.rollout_state = 'complete') THEN
  IF OLD.commit_changes_intent IS NOT NULL THEN
   RETURN NEW;
  END IF;
  -- A declaration saved after promotion still belongs to that promotion.
  NEW.promoted_at := COALESCE(OLD.promoted_at, OLD.rollout_completed_at, OLD.created_at);
 ELSE
  NEW.promoted_at := clock_timestamp();
 END IF;
 NEW.commit_changes_reconciled_at := NULL;
 NEW.commit_changes_attempt_at := NULL;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER deployments_commit_changes_note_promotion
 BEFORE INSERT OR UPDATE OF status, traffic_percent, rollout_state, scope, canary_total_steps, commit_changes_intent
 ON deployments FOR EACH ROW EXECUTE FUNCTION commit_changes_note_promotion();

-- +goose Down
DROP TRIGGER IF EXISTS deployments_commit_changes_note_promotion ON deployments;
DROP FUNCTION IF EXISTS commit_changes_note_promotion();
