-- filename: 20270101072900100_agent_widgets.sql
-- migration-compat: expand
-- ADR-20261231165000: a seller puts the agents it sells on its own sites. apid
-- writes all of it. Every step is guarded, so a rerun converges.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- The row outlives a closed widget, so the key in the sites' script tags stays
-- good: a closed one has no sites. visitor_tenant_id is the tenant all visitors
-- without a sign-in share.
CREATE TABLE IF NOT EXISTS agent_widgets (
    account_id                uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    widget_key                text NOT NULL UNIQUE CHECK (widget_key ~ '^wgt_[a-z0-9]{24}$'),
    sites                     text[] NOT NULL CHECK (cardinality(sites) <= 10 AND array_position(sites, NULL) IS NULL),
    visitor_messages          integer NOT NULL DEFAULT 0 CHECK (visitor_messages BETWEEN 0 AND 3),
    visitor_messages_per_day  integer NOT NULL CHECK (visitor_messages_per_day BETWEEN 1 AND 1000),
    visitor_tenant_id         uuid UNIQUE,
    updated_at                timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_widgets_visitors_check CHECK (visitor_messages = 0 OR visitor_tenant_id IS NOT NULL),
    CONSTRAINT agent_widgets_visitor_tenant_fkey FOREIGN KEY (account_id, visitor_tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);
-- +goose StatementEnd

-- site is set on a session of the widget: the origin it was opened on. A
-- visitor's session reaches one conversation, the one named here. That one is
-- deleted on its own, so it has no foreign key.
ALTER TABLE agent_page_sessions ADD COLUMN IF NOT EXISTS site text;
ALTER TABLE agent_page_sessions ADD COLUMN IF NOT EXISTS visitor boolean NOT NULL DEFAULT false;
ALTER TABLE agent_page_sessions ADD COLUMN IF NOT EXISTS conversation_id uuid;
-- A visitor's conversation takes none of the places customers have.
ALTER TABLE agent_conversations ADD COLUMN IF NOT EXISTS visitor boolean NOT NULL DEFAULT false;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_page_sessions'::regclass AND conname = 'agent_page_sessions_widget_check') THEN
  ALTER TABLE agent_page_sessions ADD CONSTRAINT agent_page_sessions_widget_check
   CHECK ((site IS NULL OR (octet_length(site) <= 300 AND session_sha256 IS NOT NULL)) AND (NOT visitor OR site IS NOT NULL)
    AND (conversation_id IS NULL OR visitor)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- The columns stay: a session that uses them must not turn into one of the
-- full page.
SET LOCAL lock_timeout = '5s';
DELETE FROM agent_page_sessions WHERE site IS NOT NULL;
DROP TABLE IF EXISTS agent_widgets;
