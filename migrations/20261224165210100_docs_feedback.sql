-- migration-compat: expand
-- +goose Up
-- The foreign key locks accounts briefly.
SET LOCAL lock_timeout = '5s';
-- ADR-20261223190000: what agents and people report about a docs page that is
-- wrong, missing something or unclear. The message is untrusted free text.
-- Deleted with the account, and by meterd after api.DocsFeedbackRetention.
CREATE TABLE IF NOT EXISTS docs_feedback (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 page text NOT NULL CHECK (char_length(page) BETWEEN 1 AND 200),
 section text NOT NULL DEFAULT '' CHECK (char_length(section) <= 200),
 message text NOT NULL CHECK (char_length(message) BETWEEN 1 AND 2000),
 created_at timestamptz NOT NULL CHECK (isfinite(created_at))
);
CREATE INDEX IF NOT EXISTS docs_feedback_account_idx ON docs_feedback (account_id, created_at);
CREATE INDEX IF NOT EXISTS docs_feedback_created_idx ON docs_feedback (created_at DESC, id DESC);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS docs_feedback;
