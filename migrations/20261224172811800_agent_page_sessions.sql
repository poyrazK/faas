-- filename: 20261224172811800_agent_page_sessions.sql
-- migration-compat: expand
-- ADR-20261222164500 slice 5: the links a seller mints for one customer's
-- agents page, and the browser sessions they become. apid writes both.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- One row is a link until a browser uses it up, then that browser's session.
-- Only hashes are kept. An expired row is deleted, never revived.
CREATE TABLE IF NOT EXISTS agent_page_sessions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id       uuid NOT NULL,
    seller_name     text NOT NULL CHECK (char_length(seller_name) <= 100),
    scopes          text[] NOT NULL CHECK (scopes <@ ARRAY['platform_tenant:agents:read', 'platform_tenant:agents:run',
        'platform_tenant:agents:approve', 'platform_tenant:agents:keys'] AND 'platform_tenant:agents:read' = ANY (scopes)),
    link_sha256     text UNIQUE CHECK (link_sha256 ~ '^[0-9a-f]{64}$'),
    session_sha256  text UNIQUE CHECK (session_sha256 ~ '^[0-9a-f]{64}$'),
    expires_at      timestamptz NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_page_sessions_link_or_session CHECK ((link_sha256 IS NULL) <> (session_sha256 IS NULL)),
    CONSTRAINT agent_page_sessions_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_page_sessions_tenant_idx ON agent_page_sessions (account_id, tenant_id);
CREATE INDEX IF NOT EXISTS agent_page_sessions_expiry_idx ON agent_page_sessions (expires_at);

-- Suspending a tenant ends its links and sessions for good, whoever
-- suspends it: reactivating it does not bring them back.
CREATE OR REPLACE FUNCTION end_agent_page_sessions() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM agent_page_sessions WHERE account_id = NEW.account_id AND tenant_id = NEW.id;
    RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS platform_tenants_end_agent_page_sessions ON platform_tenants;
CREATE TRIGGER platform_tenants_end_agent_page_sessions AFTER UPDATE OF status ON platform_tenants
    FOR EACH ROW WHEN (NEW.status <> 'active' AND OLD.status = 'active') EXECUTE FUNCTION end_agent_page_sessions();
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DROP TRIGGER IF EXISTS platform_tenants_end_agent_page_sessions ON platform_tenants;
DROP FUNCTION IF EXISTS end_agent_page_sessions();
DROP TABLE IF EXISTS agent_page_sessions;
-- +goose StatementEnd
