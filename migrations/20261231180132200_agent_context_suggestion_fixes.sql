-- filename: 20261231180132200_agent_context_suggestion_fixes.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 15: the proposals a request for fixes led to.
-- Apart from the requests' table, so one transaction locks few live tables.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_context_suggestion_fixes (
    suggestion_id uuid NOT NULL REFERENCES agent_context_suggestions(id) ON DELETE CASCADE,
    n             integer NOT NULL CHECK (n >= 1),
    proposal_id   uuid NOT NULL REFERENCES agent_context_proposals(id) ON DELETE CASCADE,
    reason        text NOT NULL DEFAULT '' CHECK (octet_length(reason) <= 1024),
    run_keys      text[] NOT NULL DEFAULT '{}',
    topics        text[] NOT NULL DEFAULT '{}',
    evaluation_id uuid REFERENCES agent_context_evaluations(id) ON DELETE SET NULL,
    test_state    text NOT NULL DEFAULT 'waiting' CHECK (test_state IN ('waiting', 'started', 'skipped')),
    test_error    text NOT NULL DEFAULT '' CHECK (octet_length(test_error) <= 64),
    PRIMARY KEY (suggestion_id, n)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_context_suggestion_fixes_proposal_idx ON agent_context_suggestion_fixes (proposal_id);
CREATE INDEX IF NOT EXISTS agent_context_suggestion_fixes_evaluation_idx ON agent_context_suggestion_fixes (evaluation_id);
CREATE INDEX IF NOT EXISTS agent_context_suggestion_fixes_waiting_idx ON agent_context_suggestion_fixes (suggestion_id) WHERE test_state = 'waiting';
COMMENT ON TABLE agent_context_suggestion_fixes IS 'ADR-20261218233807 amendment 15: the proposals a request led to, the runs and need topics each is about, and its test; apid only.';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_suggestion_fixes;
