package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentRunCapabilities reads the run's version policy and plan in the same
// query that checks the run's lease, so a cancelled or finished run loses
// its tools on the next request (ADR-20261027090016 amendment 1).
func (a *PostgresAgentRuns) AgentRunCapabilities(ctx context.Context, run AgentRunIdentity) (AgentRunCapabilities, bool, error) {
	if !validAgentRunIDs(run, run.RunID) {
		return AgentRunCapabilities{}, false, nil
	}
	var policy []byte
	var plan, taint string
	var recordContent, memory, conversation, person bool
	err := a.pool.QueryRow(ctx, `
		SELECT CASE WHEN EXISTS (SELECT 1 FROM agent_run_overrides o WHERE o.run_id = run.id AND (o.models_only OR o.test_command IS NOT NULL))
		            THEN NULL ELSE version.capability_policy END, account.plan,
		       CASE WHEN run.input_untrusted THEN '`+api.AgentRunTaintInput+`'
		            WHEN run.github_repository IS NOT NULL THEN '`+api.AgentRunTaintGitHub+`'
		            ELSE coalesce(summary.taint_source, '') END,
		       version.record_content, version.memory IS NOT NULL,
		       EXISTS (SELECT 1 FROM agent_conversation_messages turn WHERE turn.run_id = run.id AND turn.role = 'user'),
		       EXISTS (SELECT 1 FROM agent_conversation_messages turn JOIN agent_conversations chat ON chat.id = turn.conversation_id AND chat.customer_started
		                WHERE turn.run_id = run.id AND turn.role = 'user' AND `+personReachable+`)
		  FROM agent_runs run
		  JOIN agent_versions version
		    ON version.agent_id = run.agent_id AND version.version = run.agent_version
		  JOIN accounts account ON account.id = run.account_id
		  LEFT JOIN agent_run_capability_summaries summary ON summary.run_id = run.id
		 WHERE run.id = $1::uuid
		   AND run.account_id = $2::uuid
		   AND run.lease_token = $3
		   AND run.agent_id = $4::uuid
		   AND run.agent_version = $5
		   AND coalesce(run.tenant_id::text, '') = $6
		   AND run.state = 'running'
		   AND run.lease_expires_at > clock_timestamp()
		   AND run.cancel_requested_at IS NULL`,
		run.RunID, run.AccountID, run.LeaseToken, run.AgentID, run.AgentVersion, run.TenantID,
	).Scan(&policy, &plan, &taint, &recordContent, &memory, &conversation, &person)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentRunCapabilities{}, false, nil
	}
	if err != nil {
		return AgentRunCapabilities{}, false, fmt.Errorf("read agent run capabilities: %w", err)
	}
	caps := AgentRunCapabilities{Plan: api.Plan(plan), Taint: taint, RecordContent: recordContent, Memory: memory,
		Conversation: conversation, Person: person}
	if len(policy) > 0 {
		caps.Policy = &api.AgentCapabilityPolicy{}
		if err := json.Unmarshal(policy, caps.Policy); err != nil {
			return AgentRunCapabilities{}, false, fmt.Errorf("decode capability policy: %w", err)
		}
	}
	return caps, true, nil
}

// ReserveToolCall admits one call when the run has made fewer than budget.
// The conditional upsert serializes a run's calls on its summary row, so
// concurrent calls cannot pass the budget together. The run's row lock
// orders the count with a restart (ADR-20261224110000): the restart either
// sees this call, or has already taken the lease it needs.
func (a *PostgresAgentRuns) ReserveToolCall(ctx context.Context, run AgentRunIdentity, budget int, readsOnly bool) (bool, error) {
	return reserveToolCall(ctx, a.pool, run, budget, readsOnly)
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func reserveToolCall(ctx context.Context, db rowQuerier, run AgentRunIdentity, budget int, readsOnly bool) (bool, error) {
	if budget < 1 {
		return false, nil
	}
	safe := 0
	if readsOnly {
		safe = 1
	}
	var live, counted bool
	err := db.QueryRow(ctx, `
		WITH live AS (`+lockLiveRun+`), counted AS (
			INSERT INTO agent_run_capability_summaries AS s (run_id, account_id, tool_calls, safe_tool_calls)
			SELECT id, account_id, 1, $5::int FROM live
			ON CONFLICT (run_id) DO UPDATE SET tool_calls = s.tool_calls + 1,
			       safe_tool_calls = s.safe_tool_calls + excluded.safe_tool_calls, last_call_at = now()
			 WHERE s.tool_calls < $4
			RETURNING 1
		)
		SELECT EXISTS (SELECT 1 FROM live), EXISTS (SELECT 1 FROM counted)`,
		run.RunID, run.AccountID, run.LeaseToken, budget, safe).Scan(&live, &counted)
	if err != nil {
		return false, fmt.Errorf("reserve agent run tool call: %w", err)
	}
	if !live {
		return false, fmt.Errorf("reserve agent run tool call: %w", errAgentRunNotRunning)
	}
	return counted, nil
}

// lockLiveRun selects run $1 of account $2 while it runs under lease $3, and
// holds it there until the statement's transaction ends.
const lockLiveRun = `SELECT id, account_id FROM agent_runs
	 WHERE id = $1::uuid AND account_id = $2::uuid AND lease_token = $3 AND state = 'running'
	   AND lease_expires_at > clock_timestamp() AND cancel_requested_at IS NULL
	   FOR SHARE`

var errAgentRunNotRunning = errors.New("the run no longer runs under this lease")

// MarkAgentRunActed records that the run is about to make a model call that
// can act at the provider, so it never starts again on its own
// (ADR-20261224110000). live is false when the run no longer runs under the
// identity's lease.
func (a *PostgresAgentRuns) MarkAgentRunActed(ctx context.Context, run AgentRunIdentity) (live bool, err error) {
	tag, err := a.pool.Exec(ctx, `
		WITH live AS (`+lockLiveRun+`)
		INSERT INTO agent_run_capability_summaries AS s (run_id, account_id, acted_at)
		SELECT id, account_id, now() FROM live
		ON CONFLICT (run_id) DO UPDATE SET acted_at = coalesce(s.acted_at, now())`, run.RunID, run.AccountID, run.LeaseToken)
	if err != nil {
		return false, fmt.Errorf("mark agent run acted: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// RecordDecision counts a refused call on the run's summary and writes its
// decision row, together.
func (a *PostgresAgentRuns) RecordDecision(ctx context.Context, run AgentRunIdentity, tool, decision string) error {
	if !slices.Contains([]string{CapabilityDenied, CapabilityBudget, CapabilityDisabled}, decision) {
		return fmt.Errorf("record capability decision: unknown decision %q", decision)
	}
	return pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_run_capability_summaries AS s (run_id, account_id, refused_calls)
			VALUES ($1::uuid, $2::uuid, 1)
			ON CONFLICT (run_id) DO UPDATE SET refused_calls = s.refused_calls + 1, last_call_at = now()`,
			run.RunID, run.AccountID); err != nil {
			return fmt.Errorf("count refused capability call: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_run_capability_decisions (run_id, account_id, tool, decision)
			VALUES ($1::uuid, $2::uuid, $3, $4)`, run.RunID, run.AccountID, tool, decision); err != nil {
			return fmt.Errorf("record capability decision: %w", err)
		}
		return nil
	})
}

// MarkTainted records that a result of tool may have put content an outsider
// wrote in front of the run. The first source stands; first reports that
// this call set it.
func (a *PostgresAgentRuns) MarkTainted(ctx context.Context, run AgentRunIdentity, tool string) (first bool, err error) {
	err = a.pool.QueryRow(ctx, `
		INSERT INTO agent_run_capability_summaries AS s (run_id, account_id, tainted_at, taint_source)
		VALUES ($1::uuid, $2::uuid, now(), $3)
		ON CONFLICT (run_id) DO UPDATE SET tainted_at = now(), taint_source = excluded.taint_source
		 WHERE s.taint_source IS NULL
		RETURNING true`, run.RunID, run.AccountID, tool).Scan(&first)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("mark agent run tainted: %w", err)
	}
	return first, nil
}

var _ AgentCapabilityStore = (*PostgresAgentRuns)(nil)
