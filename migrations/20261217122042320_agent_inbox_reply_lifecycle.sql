-- filename: 20261217122042320_agent_inbox_reply_lifecycle.sql
-- migration-compat: expand
-- Keep a terminal receipt beyond realtime history retention. Pending delivery
-- links are also the source of ownership for calls accepted before upgrades.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_inbox_calls ADD COLUMN IF NOT EXISTS answered_at timestamptz;

-- +goose StatementBegin
CREATE OR REPLACE VIEW agent_inbox_pending_callbacks AS
SELECT endpoint_id,thread_id,tool_call_id,'gregale_run'::text AS operation
  FROM agent_run_callbacks WHERE delivered_at IS NULL
UNION ALL
SELECT endpoint_id,thread_id,tool_call_id,'gregale_browse'
  FROM agent_sandbox_task_calls WHERE delivered_at IS NULL
UNION ALL
SELECT endpoint_id,thread_id,tool_call_id,kind
  FROM sandbox_actions WHERE endpoint_id IS NOT NULL AND delivered_at IS NULL
UNION ALL
SELECT e.id,t.callback->>'thread_id',t.callback->>'tool_call_id','gregale_task'
  FROM execution_task_invocations t
  JOIN managed_realtime_endpoints e ON e.account_id=t.account_id AND e.id::text=t.callback->>'endpoint_id'
 WHERE t.callback_key IS NOT NULL AND t.delivered_at IS NULL
UNION ALL
SELECT e.id,p.policy->'callback'->>'thread_id',p.policy->'callback'->>'tool_call_id','gregale_pipeline'
  FROM execution_workflow_pipelines p
  JOIN agent_execution_workflows w ON w.id=p.job_id
  JOIN managed_realtime_endpoints e ON e.account_id=w.account_id AND e.id::text=p.policy->'callback'->>'endpoint_id'
 WHERE p.policy ? 'callback' AND p.delivered_at IS NULL;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP VIEW IF EXISTS agent_inbox_pending_callbacks;
ALTER TABLE agent_inbox_calls DROP COLUMN IF EXISTS answered_at;
