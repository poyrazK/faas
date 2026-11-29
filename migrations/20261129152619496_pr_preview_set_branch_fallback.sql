-- filename: 20261129152619496_pr_preview_set_branch_fallback.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261113121342 amendment 2026-11-29: why a pull request of a project on
-- branch previews got an app preview instead, so the PR's check can say it.
-- NULL when the head is previewed as a branch, or the project uses app
-- previews. A new head replaces it.
ALTER TABLE pr_preview_sets ADD COLUMN IF NOT EXISTS branch_fallback text;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='pr_preview_sets'::regclass AND conname='pr_preview_sets_branch_fallback_check') THEN
    -- NOT VALID: every existing row is NULL, so there is nothing to scan.
    ALTER TABLE pr_preview_sets ADD CONSTRAINT pr_preview_sets_branch_fallback_check
      CHECK (branch_fallback IS NULL OR length(branch_fallback) BETWEEN 1 AND 1000) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE pr_preview_sets DROP CONSTRAINT IF EXISTS pr_preview_sets_branch_fallback_check;
ALTER TABLE pr_preview_sets DROP COLUMN IF EXISTS branch_fallback;
-- +goose StatementEnd
