-- filename: 20270101072900200_agent_widgets_validate.sql
-- migration-compat: expand
-- Validates the CHECK 20270101072900100 added, in a later transaction, so the
-- scan does not hold the ADD's lock.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_page_sessions VALIDATE CONSTRAINT agent_page_sessions_widget_check;

-- +goose Down
-- Validation leaves nothing to undo.
SELECT 1;
