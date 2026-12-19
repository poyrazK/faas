-- filename: 20261219085024700_platform_tenant_self_serve_plans_validate.sql
-- migration-compat: expand
-- ADR-20261219084814: validates the checks 20261219085017052 added NOT
-- VALID and builds the unique self-serve rank index. Each step is its own
-- transaction, so nothing blocks writes for long.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE platform_tenant_plans VALIDATE CONSTRAINT platform_tenant_plans_self_serve_rank_chk;

ALTER TABLE platform_tenant_plan_assignments VALIDATE CONSTRAINT platform_tenant_plan_assignments_source_chk;

-- Ranks order an account's offered plans, so each is used once.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'platform_tenant_plans_self_serve_rank_uniq' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX platform_tenant_plans_self_serve_rank_uniq';
 END IF;
END $$;
-- +goose StatementEnd

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS platform_tenant_plans_self_serve_rank_uniq
    ON platform_tenant_plans (account_id, self_serve_rank) WHERE self_serve_rank IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS platform_tenant_plans_self_serve_rank_uniq;
