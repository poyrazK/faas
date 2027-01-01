package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// RequestCallerTool writes a call of a caller tool and queues the
// agent_run.tool_call_requested webhook in one transaction
// (ADR-20261227160000 §2). The run's capability summary row serializes its
// calls, so concurrent ones cannot pass the pending cap together. A call
// expires at the tool's timeout or a margin before the run's deadline,
// whichever is sooner. The deadline has only the credit that approvals have
// earned so far: a caller tool's wait earns none.
func (a *PostgresAgentRuns) RequestCallerTool(ctx context.Context, run AgentRunIdentity, req CallerToolRequest) (CallerToolCall, error) {
	if !validAgentRunIDs(run, run.RunID) {
		return CallerToolCall{}, ErrCallerToolRefused
	}
	var out CallerToolCall
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		var tainted bool
		if err := tx.QueryRow(ctx, `
			INSERT INTO agent_run_capability_summaries AS s (run_id, account_id) VALUES ($1::uuid, $2::uuid)
			ON CONFLICT (run_id) DO UPDATE SET last_call_at = now()
			RETURNING s.taint_source IS NOT NULL
			       OR (SELECT r.input_untrusted OR r.github_repository IS NOT NULL FROM agent_runs r WHERE r.id = s.run_id)`,
			run.RunID, run.AccountID).Scan(&tainted); err != nil {
			return fmt.Errorf("lock agent run tool calls: %w", err)
		}
		err := tx.QueryRow(ctx, `
			WITH waits AS (
				SELECT p.created_at, least(coalesce(p.released_at, now()), p.expires_at, coalesce(d.decided_at, 'infinity')) AS ended_at
				  FROM agent_run_approvals p JOIN agent_runs r ON r.id = p.run_id
				  LEFT JOIN agent_run_approval_decisions d ON d.approval_id = p.id
				 WHERE p.run_id = $1::uuid AND r.deadline_credit_max_sec > 0 AND p.created_at >= r.running_at
			), credit AS (
				SELECT coalesce(floor(sum(extract(epoch FROM upper(w) - lower(w)))), 0)::int AS secs
				  FROM unnest((SELECT range_agg(tstzrange(created_at, ended_at)) FROM waits WHERE ended_at > created_at)) AS w
			), bound AS (
				SELECT least(now() + make_interval(secs => $5::int),
				             run.running_at + make_interval(secs => least(run.timeout_sec + least(credit.secs, run.deadline_credit_max_sec), $10::int) - $6::int)) AS expires_at
				  FROM agent_runs run CROSS JOIN credit
				 WHERE run.id = $1::uuid AND run.account_id = $2::uuid AND run.lease_token = $7
				   AND run.lease_expires_at > clock_timestamp()
				   AND run.state = 'running' AND run.cancel_requested_at IS NULL AND run.running_at IS NOT NULL
				   AND (SELECT count(*) FROM agent_run_caller_calls p
				         WHERE p.run_id = run.id AND p.closed_at IS NULL AND p.expires_at > now()) < $8::int
			)
			INSERT INTO agent_run_caller_calls (run_id, account_id, tool, arguments, tainted, expires_at)
			SELECT $1::uuid, $2::uuid, $3, $4, $9, bound.expires_at FROM bound
			 WHERE bound.expires_at > now() + interval '1 second'
			RETURNING id::text, expires_at`,
			run.RunID, run.AccountID, req.Tool, string(req.Arguments), int(req.Timeout.Seconds()),
			api.AgentRunApprovalDeadlineMarginSec, run.LeaseToken, api.AgentCallerToolCallsPendingMax, tainted,
			agentrunproto.MaxTimeoutSec,
		).Scan(&out.ID, &out.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCallerToolRefused
		}
		if err != nil {
			return fmt.Errorf("write agent run tool call: %w", err)
		}
		event := api.AgentRunToolCallRequestedWebhookPayload{CallID: out.ID, RunID: run.RunID, AgentID: run.AgentID,
			Tenant: run.TenantID, Tool: req.Tool, Arguments: req.Arguments, Tainted: tainted, ExpiresAt: out.ExpiresAt.UTC()}
		if len(req.Arguments) > api.AgentCallerToolWebhookArgumentsMaxBytes {
			event.Arguments, event.ArgumentsOmitted = nil, true
		}
		payload, err := json.Marshal(event)
		if err != nil {
			return fmt.Errorf("encode tool call webhook: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
			SELECT w.id, NULL, w.account_id, $3, $2::jsonb, $4::uuid
			  FROM app_webhooks w
			 WHERE w.account_id = $1::uuid AND w.scope = 'account' AND w.enabled AND $3 = ANY(w.event_filter)`,
			run.AccountID, payload, api.AgentRunToolCallRequestedWebhookEvent, out.ID); err != nil {
			return fmt.Errorf("queue tool call webhook: %w", err)
		}
		return nil
	})
	if err != nil {
		return CallerToolCall{}, err
	}
	return out, nil
}

// TakeCallerToolAnswer removes the call's answer and returns it. The call
// keeps that it was answered, and drops its arguments.
func (a *PostgresAgentRuns) TakeCallerToolAnswer(ctx context.Context, run AgentRunIdentity, callID string) (*CallerToolAnswer, error) {
	if _, err := uuid.Parse(callID); err != nil {
		return nil, errors.New("take tool call answer: invalid call id")
	}
	var answer CallerToolAnswer
	err := a.pool.QueryRow(ctx, `
		WITH taken AS (
			DELETE FROM agent_run_caller_answers d USING agent_run_caller_calls c
			 WHERE d.call_id = $1::uuid AND c.id = d.call_id AND c.run_id = $2::uuid AND c.account_id = $3::uuid
			RETURNING d.call_id, d.content, d.is_error
		), closed AS (
			UPDATE agent_run_caller_calls c SET answered = true, arguments = '', closed_at = coalesce(c.closed_at, now())
			  FROM taken WHERE c.id = taken.call_id
		)
		SELECT content, is_error FROM taken`, callID, run.RunID, run.AccountID).Scan(&answer.Content, &answer.IsError)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take tool call answer: %w", err)
	}
	return &answer, nil
}

// CloseCallerTool ends a call nobody waits for any more. The first end stands.
// A trigger then removes an unread answer and the webhook's copy of the
// arguments; it runs with the call's row locked, so an answer that arrives
// now is removed too or finds the call closed.
func (a *PostgresAgentRuns) CloseCallerTool(ctx context.Context, run AgentRunIdentity, callID string) error {
	if _, err := uuid.Parse(callID); err != nil {
		return errors.New("close tool call: invalid call id")
	}
	if _, err := a.pool.Exec(ctx, `
		UPDATE agent_run_caller_calls SET arguments = '', closed_at = coalesce(closed_at, now())
		 WHERE id = $1::uuid AND run_id = $2::uuid AND account_id = $3::uuid`, callID, run.RunID, run.AccountID); err != nil {
		return fmt.Errorf("close tool call: %w", err)
	}
	return nil
}

var _ AgentCallerToolStore = (*PostgresAgentRuns)(nil)
