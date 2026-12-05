-- Offline projection of migration-owned objects for moving a project or a
-- standalone app into another organization (ADR-20261129140000).
CREATE TABLE apps (
    id uuid PRIMARY KEY, account_id uuid NOT NULL, org_id uuid, project_id uuid,
    slug text NOT NULL, ram_mb integer NOT NULL, status text NOT NULL,
    preview_of_slug text, preview_pr_number integer, preview_pr_state text,
    sandbox_template boolean NOT NULL DEFAULT false
);
CREATE TABLE projects (id uuid PRIMARY KEY, account_id uuid NOT NULL, org_id uuid, slug text NOT NULL);
CREATE TABLE org_resource_moves (
    id uuid PRIMARY KEY, kind text NOT NULL, subject_id uuid NOT NULL,
    from_org_id uuid NOT NULL, to_org_id uuid NOT NULL, actor_account_id uuid NOT NULL,
    app_ids uuid[] NOT NULL DEFAULT '{}', database_ids uuid[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE managed_postgres_databases (
    id uuid PRIMARY KEY, account_id uuid NOT NULL, org_id uuid NOT NULL, name text NOT NULL,
    service_class text NOT NULL, state text NOT NULL
);
CREATE FUNCTION org_resource_move_databases(p_apps uuid[], p_from uuid)
    RETURNS uuid[] LANGUAGE sql STABLE AS $$ SELECT '{}'::uuid[] $$;
CREATE FUNCTION org_resource_move_blockers(p_from uuid, p_to uuid, p_project uuid, p_apps uuid[])
    RETURNS TABLE (kind text, name text) LANGUAGE sql STABLE AS $$ SELECT ''::text, ''::text $$;
CREATE FUNCTION org_resource_move_apply(p_move_id uuid, p_kind text, p_subject uuid, p_from uuid, p_to uuid, p_actor uuid)
    RETURNS uuid[] LANGUAGE sql AS $$ SELECT '{}'::uuid[] $$;
CREATE TABLE resource_namespaces (id uuid PRIMARY KEY);
CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL);
CREATE TABLE orgs (id uuid PRIMARY KEY, personal_org boolean NOT NULL, resource_ownership_enabled boolean NOT NULL, plan text NOT NULL,
    personal_owner_account_id uuid);
CREATE TABLE org_memberships (org_id uuid NOT NULL, account_id uuid NOT NULL, role text NOT NULL, removed_at timestamptz);
CREATE TABLE crons (id uuid PRIMARY KEY, app_id uuid NOT NULL, schedule text NOT NULL, org_id uuid);
CREATE TABLE alert_rules (id uuid PRIMARY KEY, account_id uuid NOT NULL, app_id uuid, org_id uuid);
CREATE TABLE object_buckets (id uuid PRIMARY KEY, org_id uuid, name text NOT NULL, state text NOT NULL);
CREATE TABLE api_keys (id uuid PRIMARY KEY, account_id uuid NOT NULL, org_id uuid, label text, status text NOT NULL, revoked_at timestamptz);
CREATE TABLE org_invitations (id uuid PRIMARY KEY, org_id uuid NOT NULL, consumed_at timestamptz, revoked_at timestamptz);
