-- filename: 20261128210916609_org_owned_api_keys.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- Organization-owned API keys (ADR-20261129100000). A shared organization's
-- key belongs to the organization: while its minter is a member it acts with
-- the narrower of org_role and the minter's role; after the minter leaves it
-- keeps working with org_role. account_id still names the minter. NULL is a
-- personal key, an agent's sign-in key (mcp-login), or a key that died with
-- its minter before this migration.
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS org_role text;
-- The minter picked org_role when minting: it then only narrows with the
-- minter. Otherwise the key follows the minter's role while they are a member.
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS org_role_chosen boolean NOT NULL DEFAULT false;
ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_org_role_check;
ALTER TABLE api_keys ADD CONSTRAINT api_keys_org_role_check
    CHECK (org_role IS NULL OR org_role IN ('owner', 'admin', 'developer', 'viewer', 'billing')) NOT VALID;
ALTER TABLE api_keys VALIDATE CONSTRAINT api_keys_org_role_check;

-- The narrower of two organization roles: owner > admin > the rest, and two
-- different other roles narrow to viewer.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.org_role_narrower(a text, b text) RETURNS text
    LANGUAGE sql IMMUTABLE
    AS $$
    SELECT CASE
        WHEN a IS NULL OR a = b THEN b
        WHEN b IS NULL THEN a
        WHEN a = 'owner' THEN b
        WHEN b = 'owner' THEN a
        WHEN a = 'admin' THEN b
        WHEN b = 'admin' THEN a
        ELSE 'viewer'
    END
$$;
-- +goose StatementEnd

-- A new key in a shared organization takes its minter's role; a rotation
-- keeps its predecessor's. An agent's sign-in key (mcp-login) stays the
-- person's. Runs before org_api_key_membership (triggers fire in name
-- order), which then skips the membership check for a rotation.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.default_api_key_org_role() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.org_role IS NOT NULL THEN RETURN NEW; END IF;
    IF NEW.rotated_from_id IS NOT NULL THEN
        SELECT k.org_role, k.org_role_chosen INTO NEW.org_role, NEW.org_role_chosen
        FROM api_keys k WHERE k.id = NEW.rotated_from_id;
        RETURN NEW;
    END IF;
    IF NEW.label IS NOT DISTINCT FROM 'mcp-login' THEN RETURN NEW; END IF;
    SELECT m.role INTO NEW.org_role
    FROM org_memberships m JOIN orgs o ON o.id = m.org_id
    WHERE m.org_id = NEW.org_id AND m.account_id = NEW.account_id
      AND m.removed_at IS NULL AND o.personal_org IS FALSE;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS api_keys_default_org_role ON api_keys;
CREATE TRIGGER api_keys_default_org_role
BEFORE INSERT ON api_keys
FOR EACH ROW EXECUTE FUNCTION default_api_key_org_role();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.check_org_credential_membership() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    target_org uuid;
    is_personal boolean;
BEGIN
    IF NEW.status = 'revoked' THEN RETURN NEW; END IF;
    -- An organization-owned key outlives its minter: it may rotate (insert
    -- with rotated_from_id) and change status without the minter being a
    -- member. A new key still needs one (ADR-20261129100000). Nested for the
    -- same reason as created_by_account_id below.
    IF TG_TABLE_NAME = 'api_keys' THEN
        IF NEW.org_role IS NOT NULL AND (TG_OP = 'UPDATE' OR NEW.rotated_from_id IS NOT NULL) THEN
            RETURN NEW;
        END IF;
    END IF;
    IF TG_TABLE_NAME = 'deploy_tokens' THEN
        SELECT a.org_id INTO target_org FROM apps a WHERE a.id = NEW.app_id;
    ELSE
        target_org := NEW.org_id;
    END IF;
    SELECT o.personal_org INTO is_personal FROM orgs o WHERE o.id = target_org;
    IF is_personal IS FALSE THEN
        PERFORM 1 FROM org_memberships
        WHERE org_id = target_org AND account_id = NEW.account_id AND removed_at IS NULL
        FOR SHARE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'organization access revoked' USING ERRCODE = '42501';
        END IF;
        -- Nested: plpgsql resolves NEW.created_by_account_id even when an
        -- AND's first operand is false, and api_keys has no such column.
        IF TG_TABLE_NAME = 'deploy_tokens' THEN
            IF NEW.created_by_account_id IS NOT NULL THEN
                PERFORM 1 FROM org_memberships
                WHERE org_id = target_org AND account_id = NEW.created_by_account_id AND removed_at IS NULL
                FOR SHARE;
                IF NOT FOUND THEN
                    RAISE EXCEPTION 'organization access revoked' USING ERRCODE = '42501';
                END IF;
            END IF;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.revoke_removed_org_member_credentials() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.removed_at IS NOT NULL AND OLD.removed_at IS NULL THEN
        UPDATE api_keys SET status = 'revoked', revoked_at = coalesce(revoked_at, now())
        WHERE org_id = NEW.org_id AND account_id = NEW.account_id AND org_role IS NULL AND status <> 'revoked';
        -- The organization's keys outlive the member, never as an owner.
        UPDATE api_keys SET org_role = org_role_narrower(org_role, 'admin')
        WHERE org_id = NEW.org_id AND account_id = NEW.account_id AND org_role IS NOT NULL;
        UPDATE deploy_tokens t SET status = 'revoked', revoked_at = coalesce(t.revoked_at, now())
        FROM apps a WHERE t.app_id = a.id AND a.org_id = NEW.org_id
          AND (t.account_id = NEW.account_id OR t.created_by_account_id = NEW.account_id)
          AND t.status <> 'revoked';
        UPDATE org_invitations SET revoked_at = coalesce(revoked_at, now())
        WHERE org_id = NEW.org_id AND consumed_at IS NULL AND revoked_at IS NULL
          AND lower(email::text) = (SELECT lower(email::text) FROM accounts WHERE id = NEW.account_id);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- A member's keys follow their role: a key with the minter's role takes the
-- new one, a chosen role only narrows. A key never keeps more than its
-- minter last had (an ownership transfer leaves the old owner's keys admin).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.narrow_org_member_keys() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.role IS DISTINCT FROM OLD.role THEN
        UPDATE api_keys
        SET org_role = CASE WHEN org_role_chosen THEN org_role_narrower(org_role, NEW.role) ELSE NEW.role END
        WHERE org_id = NEW.org_id AND account_id = NEW.account_id AND org_role IS NOT NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS org_member_keys_narrowed ON org_memberships;
CREATE TRIGGER org_member_keys_narrowed
AFTER UPDATE OF role ON org_memberships
FOR EACH ROW EXECUTE FUNCTION narrow_org_member_keys();

-- Live keys of shared organizations become the organization's, with their
-- minter's current role. Keys already revoked with a departed member, and
-- agents' sign-in keys, stay as they are.
UPDATE api_keys k
SET org_role = m.role
FROM org_memberships m JOIN orgs o ON o.id = m.org_id
WHERE m.org_id = k.org_id AND m.account_id = k.account_id
  AND m.removed_at IS NULL AND o.personal_org IS FALSE
  AND k.org_role IS NULL AND k.status <> 'revoked'
  AND k.label IS DISTINCT FROM 'mcp-login';

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.revoke_removed_org_member_credentials() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.removed_at IS NOT NULL AND OLD.removed_at IS NULL THEN
        UPDATE api_keys SET status = 'revoked', revoked_at = coalesce(revoked_at, now())
        WHERE org_id = NEW.org_id AND account_id = NEW.account_id AND status <> 'revoked';
        UPDATE deploy_tokens t SET status = 'revoked', revoked_at = coalesce(t.revoked_at, now())
        FROM apps a WHERE t.app_id = a.id AND a.org_id = NEW.org_id
          AND (t.account_id = NEW.account_id OR t.created_by_account_id = NEW.account_id)
          AND t.status <> 'revoked';
        UPDATE org_invitations SET revoked_at = coalesce(revoked_at, now())
        WHERE org_id = NEW.org_id AND consumed_at IS NULL AND revoked_at IS NULL
          AND lower(email::text) = (SELECT lower(email::text) FROM accounts WHERE id = NEW.account_id);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.check_org_credential_membership() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    target_org uuid;
    is_personal boolean;
BEGIN
    IF NEW.status = 'revoked' THEN RETURN NEW; END IF;
    IF TG_TABLE_NAME = 'deploy_tokens' THEN
        SELECT a.org_id INTO target_org FROM apps a WHERE a.id = NEW.app_id;
    ELSE
        target_org := NEW.org_id;
    END IF;
    SELECT o.personal_org INTO is_personal FROM orgs o WHERE o.id = target_org;
    IF is_personal IS FALSE THEN
        PERFORM 1 FROM org_memberships
        WHERE org_id = target_org AND account_id = NEW.account_id AND removed_at IS NULL
        FOR SHARE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'organization access revoked' USING ERRCODE = '42501';
        END IF;
        -- Nested: plpgsql resolves NEW.created_by_account_id even when an
        -- AND's first operand is false, and api_keys has no such column.
        IF TG_TABLE_NAME = 'deploy_tokens' THEN
            IF NEW.created_by_account_id IS NOT NULL THEN
                PERFORM 1 FROM org_memberships
                WHERE org_id = target_org AND account_id = NEW.created_by_account_id AND removed_at IS NULL
                FOR SHARE;
                IF NOT FOUND THEN
                    RAISE EXCEPTION 'organization access revoked' USING ERRCODE = '42501';
                END IF;
            END IF;
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS org_member_keys_narrowed ON org_memberships;
DROP FUNCTION IF EXISTS public.narrow_org_member_keys();
DROP TRIGGER IF EXISTS api_keys_default_org_role ON api_keys;
DROP FUNCTION IF EXISTS public.default_api_key_org_role();
DROP FUNCTION IF EXISTS public.org_role_narrower(text, text);
ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_org_role_check;
ALTER TABLE api_keys DROP COLUMN IF EXISTS org_role_chosen;
ALTER TABLE api_keys DROP COLUMN IF EXISTS org_role;
