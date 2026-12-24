-- Offline projection of the migration-owned docs_feedback table
-- (migrations/20261224165210100_docs_feedback.sql).
CREATE TABLE docs_feedback (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 page text NOT NULL,
 section text NOT NULL DEFAULT '',
 message text NOT NULL,
 created_at timestamptz NOT NULL
);
