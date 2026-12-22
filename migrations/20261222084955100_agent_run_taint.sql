-- filename: 20261222084955100_agent_run_taint.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261027090016 §4, amendment 5: a run is tainted once it has read
-- content an outsider may have written. outboundd writes the mark before the
-- run sees that content; apid reads it when it admits a call.
ALTER TABLE agent_run_capability_summaries ADD COLUMN IF NOT EXISTS tainted_at timestamptz;
ALTER TABLE agent_run_capability_summaries ADD COLUMN IF NOT EXISTS taint_source text;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS input_untrusted boolean NOT NULL DEFAULT false;
ALTER TABLE agent_run_approvals ADD COLUMN IF NOT EXISTS reason text NOT NULL DEFAULT 'policy';
DO $taint$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_capability_summaries'::regclass
                    AND conname = 'agent_run_capability_summaries_taint_source_check') THEN
    ALTER TABLE agent_run_capability_summaries ADD CONSTRAINT agent_run_capability_summaries_taint_source_check
      CHECK (char_length(taint_source) BETWEEN 1 AND 64) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_approvals'::regclass
                    AND conname = 'agent_run_approvals_reason_check') THEN
    ALTER TABLE agent_run_approvals ADD CONSTRAINT agent_run_approvals_reason_check
      CHECK (reason IN ('policy', 'taint')) NOT VALID;
  END IF;
END
$taint$;
COMMENT ON COLUMN agent_run_capability_summaries.taint_source IS
    'ADR-20261027090016 amendment 5: the tool whose result first tainted the run; null while no result has.';
COMMENT ON COLUMN agent_runs.input_untrusted IS
    'ADR-20261027090016 amendment 5: the seller marked the run''s input untrusted, so the run starts tainted.';
COMMENT ON COLUMN agent_run_approvals.reason IS
    'ADR-20261027090016 amendment 5: why the call waits: the tool is in approve mode (policy), or the run is tainted (taint).';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_run_approvals DROP COLUMN IF EXISTS reason;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS input_untrusted;
ALTER TABLE agent_run_capability_summaries DROP COLUMN IF EXISTS taint_source;
ALTER TABLE agent_run_capability_summaries DROP COLUMN IF EXISTS tainted_at;
-- +goose StatementEnd
