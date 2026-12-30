-- name: TryLockAgentRunCharges :one
-- One replica charges at a time, so included runs are counted once
-- (ADR-20261222164500 §3).
SELECT pg_try_advisory_xact_lock(hashtextextended('agent-run-charges', 0));

-- name: ListChargeableAgentRuns :many
-- Finished runs admitted under an offer without a charge, oldest finish
-- first. A run whose delivery failed did its work and kept its result, so it
-- is charged like a succeeded one. A run charged for what it used waits until none of its
-- model calls can still settle, a lost gateway host's from its lease included
-- (ADR-20261223121730 amendment 2); one on the customer's own model key costs the
-- seller nothing. A per-run price charges usage only when the outcome checks
-- failed and the offer charges that (ADR-20261230092924).
SELECT r.id AS run_id, r.account_id, r.tenant_id::uuid AS tenant_id, r.agent_id, r.offer_revision::integer AS offer_revision,
       o.pricing_model, o.price_millicents, o.ai_markup_basis_points, o.compute_millicents_per_gb_hour, o.charge_failed_runs, COALESCE(o.charge_failed_checks, o.charge_failed_runs)::boolean AS charge_failed_checks, q.max_millicents, q.trial, q.conversation_id,
       COALESCE(r.outcome_code, '')::text AS outcome_code, (r.exit_code IS NOT NULL)::boolean AS reported,
       (CASE WHEN o.model_key = 'customer' THEN 0 ELSE COALESCE(s.spent_millicents, 0) END)::bigint AS ai_cost_millicents,
       COALESCE(u.billable_mb_ms, 0)::bigint AS compute_mb_ms, r.finished_at::timestamptz AS finished_at,
       (r.state = 'succeeded' OR (r.state = 'failed' AND COALESCE(r.outcome_code, '') IN ('delivery_failed', 'delivery_outcome_unknown')))::boolean AS completed
FROM agent_run_charge_queue q
JOIN agent_runs r ON r.id = q.run_id
JOIN agent_offer_revisions o ON o.agent_id = r.agent_id AND o.revision = r.offer_revision
LEFT JOIN agent_run_ai_spend s ON s.run_id = r.id
LEFT JOIN agent_run_usage u ON u.run_id = r.id
WHERE r.finished_at IS NOT NULL AND r.tenant_id IS NOT NULL
  AND (NOT (o.pricing_model = 'usage' OR (COALESCE(o.charge_failed_checks, false) AND COALESCE(r.outcome_code, '') = 'outcome_check_failed')) OR NOT EXISTS (
       SELECT 1 FROM agent_run_ai_reservations a WHERE a.run_id = r.id AND (a.expires_at > now()
       OR EXISTS (SELECT 1 FROM outbound_admission_leases l WHERE l.lease_id::text = a.lease_id AND l.ai_call IS NOT NULL))))
ORDER BY r.finished_at, r.id
LIMIT sqlc.arg(max_rows);

-- name: AgentConversationCharged :one
-- Whether an earlier message paid for a conversation that is charged once.
SELECT EXISTS (SELECT 1 FROM agent_run_charges c WHERE c.conversation_id = sqlc.arg(conversation_id)::uuid
  AND c.reason IN ('succeeded', 'included', 'trial'))::boolean AS charged;

-- name: AgentRunsIncludedAt :one
-- The runs of the agent the tenant's plan in effect at the given time
-- includes per UTC month, and how many of that month's runs used them.
SELECT COALESCE((
         SELECT pa.included_runs_per_month FROM (
           SELECT a.plan_id FROM platform_tenant_plan_assignments a
           WHERE a.tenant_id = sqlc.arg(tenant_id)::uuid AND a.effective_from <= sqlc.arg(at)::timestamptz
           ORDER BY a.effective_from DESC, a.created_at DESC LIMIT 1
         ) current_plan
         JOIN platform_tenant_plan_agents pa ON pa.plan_id = current_plan.plan_id AND pa.agent_id = sqlc.arg(agent_id)::uuid
       ), 0)::bigint AS included,
       (SELECT count(*) FROM agent_run_charges c
        WHERE c.tenant_id = sqlc.arg(tenant_id)::uuid AND c.agent_id = sqlc.arg(agent_id)::uuid AND c.reason = 'included'
          AND c.finished_at >= date_trunc('month', sqlc.arg(at)::timestamptz, 'UTC')
          AND c.finished_at < date_trunc('month', sqlc.arg(at)::timestamptz, 'UTC') + interval '1 month')::bigint AS used;

-- name: InsertAgentRunCharge :exec
INSERT INTO agent_run_charges (run_id, account_id, tenant_id, agent_id, offer_revision, pricing_model, amount_millicents,
                               ai_cost_millicents, compute_mb_ms, capped, reason, finished_at, conversation_id)
VALUES (sqlc.arg(run_id), sqlc.arg(account_id), sqlc.arg(tenant_id), sqlc.arg(agent_id), sqlc.arg(offer_revision),
        sqlc.arg(pricing_model), sqlc.arg(amount_millicents), sqlc.arg(ai_cost_millicents), sqlc.arg(compute_mb_ms), sqlc.arg(capped), sqlc.arg(reason), sqlc.arg(finished_at), sqlc.narg(conversation_id));

-- name: DeleteAgentRunChargeQueue :exec
DELETE FROM agent_run_charge_queue WHERE run_id = sqlc.arg(run_id);

-- name: PlanTenantAgentRunCharges :many
-- The tenant's charges in the period that no finalized statement bills,
-- waived ones left out, per agent, offer revision and price. Runs charged for
-- what they used have no unit price: theirs is 0.
SELECT c.agent_id, c.offer_revision, (CASE WHEN c.pricing_model = 'per_run' AND c.reason <> 'unsuccessful' THEN c.amount_millicents ELSE 0 END)::bigint AS price_millicents,
       count(*)::bigint AS runs, sum(c.amount_millicents)::bigint AS amount_millicents,
       min(c.finished_at)::timestamptz AS first_finished_at, max(c.finished_at)::timestamptz AS last_finished_at
FROM agent_run_charges c
WHERE c.account_id = sqlc.arg(account_id) AND c.tenant_id = sqlc.arg(tenant_id)
  AND c.finished_at >= sqlc.arg(since)::timestamptz AND c.finished_at < sqlc.arg(until)::timestamptz
  AND c.amount_millicents > 0
  AND NOT EXISTS (SELECT 1 FROM agent_run_charge_waivers w WHERE w.run_id = c.run_id)
  AND NOT EXISTS (SELECT 1 FROM platform_tenant_statement_agent_runs l JOIN platform_tenant_statements s ON s.id = l.statement_id
                  WHERE l.run_id = c.run_id AND s.status = 'finalized')
GROUP BY 1, 2, 3
ORDER BY 1, 2, 3;

-- name: LinkStatementAgentRuns :exec
-- Lists on a new draft the runs PlanTenantAgentRunCharges counts.
INSERT INTO platform_tenant_statement_agent_runs (statement_id, run_id)
SELECT sqlc.arg(statement_id)::uuid, c.run_id
FROM agent_run_charges c
WHERE c.account_id = sqlc.arg(account_id) AND c.tenant_id = sqlc.arg(tenant_id)
  AND c.finished_at >= sqlc.arg(since)::timestamptz AND c.finished_at < sqlc.arg(until)::timestamptz
  AND c.amount_millicents > 0
  AND NOT EXISTS (SELECT 1 FROM agent_run_charge_waivers w WHERE w.run_id = c.run_id)
  AND NOT EXISTS (SELECT 1 FROM platform_tenant_statement_agent_runs l JOIN platform_tenant_statements s ON s.id = l.statement_id
                  WHERE l.run_id = c.run_id AND s.status = 'finalized');

-- name: SumStatementAgentRuns :many
SELECT c.agent_id, c.offer_revision, (CASE WHEN c.pricing_model = 'per_run' AND c.reason <> 'unsuccessful' THEN c.amount_millicents ELSE 0 END)::bigint AS price_millicents,
       count(*)::bigint AS runs, sum(c.amount_millicents)::bigint AS amount_millicents
FROM platform_tenant_statement_agent_runs l
JOIN agent_run_charges c ON c.run_id = l.run_id
WHERE l.statement_id = sqlc.arg(statement_id)
GROUP BY 1, 2, 3;

-- name: UnlinkSupersededStatementAgentRuns :exec
DELETE FROM platform_tenant_statement_agent_runs l USING platform_tenant_statements s
WHERE s.id = l.statement_id AND s.status = 'superseded' AND s.account_id = sqlc.arg(account_id)
  AND s.platform_tenant_id = sqlc.arg(tenant_id);

-- name: StatementAgentRunsBilled :one
-- Whether a draft bills agent runs, and whether one of them was waived or is
-- on another finalized statement. Both are false once it is finalized, so
-- finalizing again returns it as it is.
SELECT EXISTS (SELECT 1 FROM platform_tenant_statement_agent_runs l JOIN platform_tenant_statements d ON d.id = l.statement_id
               WHERE l.statement_id = sqlc.arg(statement_id) AND d.status = 'draft')::boolean AS has_runs,
       EXISTS (SELECT 1 FROM platform_tenant_statement_agent_runs l JOIN platform_tenant_statements d ON d.id = l.statement_id
               WHERE l.statement_id = sqlc.arg(statement_id) AND d.status = 'draft'
                 AND (EXISTS (SELECT 1 FROM agent_run_charge_waivers w WHERE w.run_id = l.run_id)
                      OR EXISTS (SELECT 1 FROM platform_tenant_statement_agent_runs other
                                 JOIN platform_tenant_statements s ON s.id = other.statement_id
                                 WHERE other.run_id = l.run_id AND other.statement_id <> l.statement_id AND s.status = 'finalized')))::boolean AS stale;

-- name: LockAccountForAgentCharges :exec
-- The same account row lock that drafting a statement takes.
SELECT id FROM accounts WHERE id = sqlc.arg(account_id) FOR UPDATE;

-- name: GetTenantAgentRunCharge :one
SELECT c.run_id, c.agent_id, a.name AS agent_name, c.offer_revision, c.pricing_model, c.amount_millicents, c.ai_cost_millicents, c.compute_mb_ms, c.capped, c.reason, c.finished_at,
       (w.run_id IS NOT NULL)::boolean AS waived, COALESCE(w.reason, '')::text AS waiver_reason, w.created_at AS waived_at, w.credit_grant_id,
       COALESCE(d.state, '')::text AS dispute_state, COALESCE(d.reason, '')::text AS dispute_reason, COALESCE(d.reply, '')::text AS dispute_reply, d.created_at AS disputed_at, d.decided_at AS dispute_decided_at,
       (SELECT l.statement_id FROM platform_tenant_statement_agent_runs l JOIN platform_tenant_statements s ON s.id = l.statement_id
        WHERE l.run_id = c.run_id AND s.status = 'finalized' LIMIT 1)::uuid AS statement_id
FROM agent_run_charges c
JOIN agents a ON a.id = c.agent_id
LEFT JOIN agent_run_charge_waivers w ON w.run_id = c.run_id
LEFT JOIN agent_run_charge_disputes d ON d.run_id = c.run_id
WHERE c.account_id = sqlc.arg(account_id) AND c.tenant_id = sqlc.arg(tenant_id) AND c.run_id = sqlc.arg(run_id);

-- name: ListTenantAgentRunCharges :many
-- Newest finish first, keyset-paged on (finished_at, run_id).
SELECT c.run_id, c.agent_id, a.name AS agent_name, c.offer_revision, c.pricing_model, c.amount_millicents, c.ai_cost_millicents, c.compute_mb_ms, c.capped, c.reason, c.finished_at,
       (w.run_id IS NOT NULL)::boolean AS waived, COALESCE(w.reason, '')::text AS waiver_reason, w.created_at AS waived_at, w.credit_grant_id,
       COALESCE(d.state, '')::text AS dispute_state, COALESCE(d.reason, '')::text AS dispute_reason, COALESCE(d.reply, '')::text AS dispute_reply, d.created_at AS disputed_at, d.decided_at AS dispute_decided_at,
       (SELECT l.statement_id FROM platform_tenant_statement_agent_runs l JOIN platform_tenant_statements s ON s.id = l.statement_id
        WHERE l.run_id = c.run_id AND s.status = 'finalized' LIMIT 1)::uuid AS statement_id
FROM agent_run_charges c
JOIN agents a ON a.id = c.agent_id
LEFT JOIN agent_run_charge_waivers w ON w.run_id = c.run_id
LEFT JOIN agent_run_charge_disputes d ON d.run_id = c.run_id
WHERE c.account_id = sqlc.arg(account_id) AND c.tenant_id = sqlc.arg(tenant_id)
  AND c.finished_at >= sqlc.arg(since)::timestamptz AND c.finished_at < sqlc.arg(until)::timestamptz
  AND (sqlc.narg(before_run)::uuid IS NULL OR (c.finished_at, c.run_id) <
       (SELECT b.finished_at, b.run_id FROM agent_run_charges b
        WHERE b.run_id = sqlc.narg(before_run)::uuid AND b.tenant_id = sqlc.arg(tenant_id)))
ORDER BY c.finished_at DESC, c.run_id DESC
LIMIT sqlc.arg(max_rows);

-- name: LockAgentRunStatements :many
-- The drafts and finalized statements that bill the run.
SELECT s.id, s.status FROM platform_tenant_statements s
WHERE s.id IN (SELECT l.statement_id FROM platform_tenant_statement_agent_runs l WHERE l.run_id = sqlc.arg(run_id))
  AND s.status IN ('draft', 'finalized')
ORDER BY s.id
FOR UPDATE;

-- name: SupersedeStatementDraft :exec
UPDATE platform_tenant_statements SET status = 'superseded' WHERE id = sqlc.arg(statement_id) AND status = 'draft';

-- name: InsertAgentRunChargeWaiver :exec
INSERT INTO agent_run_charge_waivers (run_id, account_id, reason, credit_grant_id)
VALUES (sqlc.arg(run_id), sqlc.arg(account_id), sqlc.arg(reason), sqlc.narg(credit_grant_id));

-- name: OpenAgentRunChargeDispute :execrows
INSERT INTO agent_run_charge_disputes (run_id, account_id, reason)
VALUES (sqlc.arg(run_id), sqlc.arg(account_id), sqlc.arg(reason))
ON CONFLICT (run_id) DO NOTHING;

-- name: DecideAgentRunChargeDispute :execrows
UPDATE agent_run_charge_disputes SET state = sqlc.arg(state)::text, reply = sqlc.arg(reply)::text, decided_at = now()
WHERE run_id = sqlc.arg(run_id) AND state = 'open';

-- name: ListAgentRunChargeDisputes :many
-- An account's disputes in one state, newest first, keyset-paged on
-- (created_at, run_id).
SELECT d.run_id, c.tenant_id, t.name AS tenant_name, a.name AS agent_name, c.amount_millicents, c.reason AS charge_reason, c.finished_at,
       d.state, d.reason, d.reply, d.created_at, d.decided_at
FROM agent_run_charge_disputes d
JOIN agent_run_charges c ON c.run_id = d.run_id
JOIN agents a ON a.id = c.agent_id
JOIN platform_tenants t ON t.id = c.tenant_id
WHERE d.account_id = sqlc.arg(account_id) AND d.state = sqlc.arg(state)::text
  AND (sqlc.narg(before_run)::uuid IS NULL OR (d.created_at, d.run_id) <
       (SELECT b.created_at, b.run_id FROM agent_run_charge_disputes b
        WHERE b.run_id = sqlc.narg(before_run)::uuid AND b.account_id = sqlc.arg(account_id)))
ORDER BY d.created_at DESC, d.run_id DESC
LIMIT sqlc.arg(max_rows);

-- name: QueueAgentChargeWebhooks :exec
-- One pending delivery per enabled receiver that names the event: the
-- account's own ones, or with a tenant that tenant's.
INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload)
SELECT w.id, NULL, w.account_id, sqlc.arg(event)::text, sqlc.arg(payload)::jsonb FROM app_webhooks w
WHERE w.account_id = sqlc.arg(account_id) AND w.enabled AND sqlc.arg(event)::text = ANY(w.event_filter)
  AND ((sqlc.narg(tenant_id)::uuid IS NULL AND w.scope = 'account')
       OR (w.scope = 'platform_tenant' AND w.platform_tenant_id = sqlc.narg(tenant_id)::uuid));
