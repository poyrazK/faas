package outbound

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentcontext"
)

// PostgresAgentRuns authorizes agent run calls against agentd's live lease
// and keeps their spend ledger (ADR-20261027090010 §7). Like the Runs authorizer it
// checks the database on every request, so a cancel, a finished run or a
// lost lease takes effect at once.
type PostgresAgentRuns struct{ pool *pgxpool.Pool }

func NewPostgresAgentRuns(pool *pgxpool.Pool) (*PostgresAgentRuns, error) {
	if pool == nil {
		return nil, errors.New("outbound agent run authorizer requires a database pool")
	}
	return &PostgresAgentRuns{pool: pool}, nil
}

// AuthorizeAgentRun allows the call when the run is running under the
// identity's lease, its tenant and version match, its tenant (if any) is
// active, and its version names the integration for the integration's
// provider. A suspended customer's run is refused at its next call. A suite
// evaluation's trial run gets its arm's package only: the agent's own would
// reach both arms.
func (a *PostgresAgentRuns) AuthorizeAgentRun(ctx context.Context, identity AgentRunIdentity, integrationID string) (AgentRunGrant, bool, error) {
	if !validAgentRunIDs(identity, integrationID) {
		return AgentRunGrant{}, false, nil
	}
	var grant AgentRunGrant
	var contextPackage *string
	var contextVersion *int
	err := a.pool.QueryRow(ctx, `
		SELECT coalesce(run.tenant_id::text, ''), run.ai_budget_millicents, coalesce(offer.model_key = 'customer', false), version.record_content,
		       context.package, context.version, coalesce(left(message.content, 1000), ''),
		       coalesce(version.loop_limit, 0),
		       EXISTS (SELECT 1 FROM agent_run_loops loop WHERE loop.run_id = run.id AND loop.stopped_at IS NOT NULL)
		  FROM agent_runs run
		  JOIN agent_versions version
		    ON version.agent_id = run.agent_id AND version.version = run.agent_version
		  JOIN outbound_integrations integration
		    ON integration.id = $5::uuid AND integration.account_id = run.account_id
		  LEFT JOIN agent_conversation_messages message
		    ON message.run_id = run.id AND message.role = 'user'
		  LEFT JOIN agent_offer_revisions offer
		    ON offer.agent_id = run.agent_id AND offer.revision = run.offer_revision
		  LEFT JOIN agent_context_agent_bindings context
		    ON context.agent_id = run.agent_id AND context.account_id = run.account_id
		   AND NOT EXISTS (SELECT 1 FROM agent_run_contexts trial JOIN agent_contexts arm ON arm.id = trial.context_id
		                    WHERE trial.run_id = run.id AND starts_with(arm.name, $8))
		 WHERE run.id = $1::uuid
		   AND run.account_id = $2::uuid
		   AND run.lease_token = $3
		   AND run.agent_id = $4::uuid
		   AND run.agent_version = $6
		   AND coalesce(run.tenant_id::text, '') = $7
		   AND (run.tenant_id IS NULL OR EXISTS (
		       SELECT 1 FROM platform_tenants tenant
		        WHERE tenant.id = run.tenant_id AND tenant.account_id = run.account_id AND tenant.status = 'active'))
		   AND run.state = 'running'
		   AND run.lease_expires_at > clock_timestamp()
		   AND run.cancel_requested_at IS NULL
		   AND run.ai_budget_millicents IS NOT NULL
		   AND integration.enabled
		   AND integration.owner_kind = 'customer'
		   AND integration.ai_provider IS NOT NULL
		   AND version.model_integrations ->> integration.ai_provider = integration.id::text
		   AND NOT EXISTS (SELECT 1 FROM agent_run_overrides o WHERE o.run_id = run.id AND o.test_command IS NOT NULL)`,
		identity.RunID, identity.AccountID, identity.LeaseToken, identity.AgentID, integrationID, identity.AgentVersion, identity.TenantID, agentcontext.SuiteContextPrefix,
	).Scan(&grant.TenantID, &grant.AIBudgetMillicents, &grant.CustomerKey, &grant.RecordContent, &contextPackage, &contextVersion, &grant.TurnMessage,
		&grant.LoopLimit, &grant.LoopStopped)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentRunGrant{}, false, nil
	}
	if err != nil {
		return AgentRunGrant{}, false, fmt.Errorf("authorize agent run: %w", err)
	}
	if contextPackage != nil && contextVersion != nil {
		grant.Context = &BindingContext{Package: *contextPackage, Version: *contextVersion}
	}
	return grant, true, nil
}

// NoteAgentRunLoop keeps the run's longest loop on tool. The note is written
// once per run, however many calls the loop's harness retries.
func (a *PostgresAgentRuns) NoteAgentRunLoop(ctx context.Context, run AgentRunIdentity, tool string, repeats, calls int, stop bool) (AgentRunLoopNote, error) {
	var note AgentRunLoopNote
	err := a.pool.QueryRow(ctx, `
		WITH before AS (
			SELECT stopped_at IS NOT NULL AS stopped FROM agent_run_loops WHERE run_id = $1::uuid AND tool = $3
		), noted AS (
			INSERT INTO agent_run_loops AS l (run_id, account_id, tool, repeats, calls, stopped_at)
			SELECT id, account_id, $3, $4, $5, CASE WHEN $6 THEN now() END FROM agent_runs WHERE id = $1::uuid AND account_id = $2::uuid
			ON CONFLICT (run_id, tool) DO UPDATE SET repeats = greatest(l.repeats, excluded.repeats),
			       calls = CASE WHEN excluded.repeats > l.repeats THEN excluded.calls ELSE l.calls END,
			       last_at = now(), stopped_at = coalesce(l.stopped_at, excluded.stopped_at)
			RETURNING l.stopped_at IS NOT NULL AS stopped
		)
		SELECT NOT EXISTS (SELECT 1 FROM before), noted.stopped AND NOT coalesce((SELECT stopped FROM before), false) FROM noted`,
		run.RunID, run.AccountID, tool, repeats, calls, stop).Scan(&note.First, &note.Stopped)
	if err != nil {
		return AgentRunLoopNote{}, fmt.Errorf("record agent run loop: %w", err)
	}
	return note, nil
}

var _ AgentRunLoopStore = (*PostgresAgentRuns)(nil)

// noteAgentRunRefusal keeps whether the run's latest call was refused by its
// cap, which explains a run that then fails (ADR-20261224190100). A call that
// fits clears it: an earlier one may only have waited for reservations. Either
// way the call before is no longer the latest, so its error goes too, unless
// this call is free: counting tokens or listing models asks no model.
func noteAgentRunRefusal(ctx context.Context, tx pgx.Tx, runID string, refused, free bool) error {
	if _, err := tx.Exec(ctx, `
		UPDATE agent_run_ai_spend SET refused_at = CASE WHEN $2 THEN now() END, mission_refusal = NULL,
		       model_error_outcome = CASE WHEN $3 THEN model_error_outcome END, model_error_message = CASE WHEN $3 THEN model_error_message END
		 WHERE run_id = $1::uuid AND (refused_at IS NOT NULL OR (model_error_outcome IS NOT NULL AND NOT $3) OR $2)`, runID, refused, free && !refused); err != nil {
		return fmt.Errorf("record agent run refusal: %w", err)
	}
	return nil
}

// NoteAgentRunModelError keeps why the run's latest model call failed
// (ADR-20261224190100 amendment 1). It replaces a refusal by the run's cap or
// mission only when the call began after it. A lost attempt's late answer finds
// no live lease.
func (a *PostgresAgentRuns) NoteAgentRunModelError(ctx context.Context, run AgentRunIdentity, took time.Duration, outcome, message string) error {
	if _, err := a.pool.Exec(ctx, `
		WITH live AS (`+lockLiveRun+`)
		INSERT INTO agent_run_ai_spend AS s (run_id, account_id, model_error_outcome, model_error_message)
		SELECT id, account_id, $4, $5 FROM live
		ON CONFLICT (run_id) DO UPDATE SET model_error_outcome = excluded.model_error_outcome, model_error_message = excluded.model_error_message,
		       refused_at = NULL, mission_refusal = NULL
		 WHERE s.refused_at IS NULL OR s.refused_at < clock_timestamp() - make_interval(secs => $6)`,
		run.RunID, run.AccountID, run.LeaseToken, outcome, message, took.Seconds()); err != nil {
		return fmt.Errorf("record the run's failed model call: %w", err)
	}
	return nil
}

func (a *PostgresAgentRuns) ForgetAgentRunModelError(ctx context.Context, run AgentRunIdentity) error {
	if _, err := a.pool.Exec(ctx, `
		UPDATE agent_run_ai_spend s SET model_error_outcome = NULL, model_error_message = NULL
		 WHERE s.run_id = $1::uuid AND s.model_error_outcome IS NOT NULL
		   AND EXISTS (SELECT 1 FROM agent_runs r WHERE r.id = s.run_id AND r.account_id = $2::uuid AND r.lease_token = $3)`,
		run.RunID, run.AccountID, run.LeaseToken); err != nil {
		return fmt.Errorf("drop the run's failed model call: %w", err)
	}
	return nil
}

var _ AgentRunModelErrors = (*PostgresAgentRuns)(nil)

// unsettledRunReservation is true for a reservation whose call is still to be
// settled from its lease because its host died (ADR-20261223121730
// amendment 2).
const unsettledRunReservation = `EXISTS (SELECT 1 FROM outbound_admission_leases lease
				 WHERE lease.lease_id::text = agent_run_ai_reservations.lease_id AND lease.ai_call IS NOT NULL)`

// ReserveAgentRunSpend serializes the run's calls on its spend row, drops
// reservations that lapsed, and holds reserve if it fits under budget. A
// refusal says what is left and how much of it is held.
func (a *PostgresAgentRuns) ReserveAgentRunSpend(ctx context.Context, runID, accountID, leaseID string, budget, reserve int64, expires time.Time) (AgentRunSpendDecision, error) {
	if _, err := uuid.Parse(runID); err != nil || leaseID == "" || budget < 1 || reserve < 0 {
		return AgentRunSpendDecision{}, errors.New("reserve agent run spend: invalid run, lease or amounts")
	}
	var decision AgentRunSpendDecision
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		shared, inFanout, err := fanoutRoom(ctx, tx, runID)
		if err != nil {
			return err
		}
		var spent int64
		if err := tx.QueryRow(ctx, `
			INSERT INTO agent_run_ai_spend (run_id, account_id) VALUES ($1::uuid, $2::uuid)
			ON CONFLICT (run_id) DO UPDATE SET updated_at = now()
			RETURNING spent_millicents`, runID, accountID).Scan(&spent); err != nil {
			return fmt.Errorf("lock agent run spend: %w", err)
		}
		var held int64
		if err := tx.QueryRow(ctx, `
			WITH lapsed AS (
				DELETE FROM agent_run_ai_reservations WHERE run_id = $1::uuid AND expires_at <= clock_timestamp() AND NOT `+unsettledRunReservation+`
			)
			SELECT coalesce(sum(reserved_millicents), 0)::bigint FROM agent_run_ai_reservations
			 WHERE run_id = $1::uuid AND (expires_at > clock_timestamp() OR `+unsettledRunReservation+`)`, runID).Scan(&held); err != nil {
			return fmt.Errorf("read agent run reservations: %w", err)
		}
		left, room := budget-spent, budget-spent-held
		if inFanout {
			// Both limits bind the call, so it is told the tighter room.
			left, room = min(left, shared.left), min(room, shared.room)
		}
		fits := left > 0 && reserve <= room
		if err := noteAgentRunRefusal(ctx, tx, runID, !fits, reserve == 0); err != nil {
			return err
		}
		if !fits {
			decision = AgentRunSpendDecision{LeftMillicents: max(left, 0), HeldMillicents: left - room}
			return nil
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_run_ai_reservations (lease_id, run_id, reserved_millicents, expires_at)
			VALUES ($1, $2::uuid, $3, $4)`, leaseID, runID, reserve, expires); err != nil {
			return fmt.Errorf("reserve agent run spend: %w", err)
		}
		decision.Granted = true
		return nil
	})
	if err != nil {
		return AgentRunSpendDecision{}, err
	}
	return decision, nil
}

// budgetRoom is a budget less settled spend (left), and less the
// reservations in flight too (room).
type budgetRoom struct{ left, room int64 }

// fanoutRoom reads what is left of the budget the members of a fan-out share;
// ok is false when there is none (ADR-20261224162000). It locks the fan-out,
// before the caller locks the run, so its members' calls are admitted one at
// a time. A settlement moves a hold to spend in one statement, and one
// statement reads both here.
func fanoutRoom(ctx context.Context, tx pgx.Tx, runID string) (room budgetRoom, ok bool, err error) {
	var fanout string
	var budget int64
	err = tx.QueryRow(ctx, `
		SELECT f.run_id::text, f.ai_budget_millicents
		  FROM agent_run_fanout_members m JOIN agent_run_fanouts f ON f.run_id = m.fanout_run_id
		 WHERE m.run_id = $1::uuid AND f.ai_budget_millicents IS NOT NULL
		   FOR UPDATE OF f`, runID).Scan(&fanout, &budget)
	if errors.Is(err, pgx.ErrNoRows) {
		return budgetRoom{}, false, nil
	}
	if err != nil {
		return budgetRoom{}, false, fmt.Errorf("lock fan-out budget: %w", err)
	}
	var spent, held int64
	if err := tx.QueryRow(ctx, `
		SELECT coalesce((SELECT sum(s.spent_millicents) FROM agent_run_ai_spend s
		                    JOIN agent_run_fanout_members m ON m.run_id = s.run_id WHERE m.fanout_run_id = $1::uuid), 0)::bigint,
		       coalesce((SELECT sum(r.reserved_millicents) FROM agent_run_ai_reservations r
		                    JOIN agent_run_fanout_members m ON m.run_id = r.run_id
		                   WHERE m.fanout_run_id = $1::uuid AND r.expires_at > clock_timestamp()), 0)::bigint`, fanout).Scan(&spent, &held); err != nil {
		return budgetRoom{}, false, fmt.Errorf("read fan-out spend: %w", err)
	}
	return budgetRoom{left: budget - spent, room: budget - spent - held}, true, nil
}

// SettleAgentRunSpend drops the call's reservation and adds its cost. The
// handler settles each call once, before its usage; a call the lost call
// sweep already settled is not added again. The reservation goes first: the
// sweep holds it until it commits, so the second statement, which has its own
// snapshot, sees that settlement.
func (a *PostgresAgentRuns) SettleAgentRunSpend(ctx context.Context, runID, leaseID string, cost int64) error {
	if _, err := uuid.Parse(runID); err != nil || cost < 0 {
		return fmt.Errorf("settle agent run spend: invalid run or cost")
	}
	batch := &pgx.Batch{} // one implicit transaction
	batch.Queue(`DELETE FROM agent_run_ai_reservations WHERE lease_id = $1`, leaseID)
	batch.Queue(`
		UPDATE agent_run_ai_spend
		   SET spent_millicents = spent_millicents + $2, calls = calls + 1, updated_at = now()
		 WHERE run_id = $1::uuid AND NOT EXISTS (SELECT 1 FROM outbound_ai_settlements WHERE lease_id = $3::uuid)`,
		runID, cost, taskUUID(leaseID))
	if err := a.pool.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("settle agent run spend: %w", err)
	}
	return nil
}

// ReleaseAgentRunSpend drops a reservation; a settled one is already gone.
func (a *PostgresAgentRuns) ReleaseAgentRunSpend(ctx context.Context, leaseID string) error {
	if _, err := a.pool.Exec(ctx, `DELETE FROM agent_run_ai_reservations WHERE lease_id = $1`, leaseID); err != nil {
		return fmt.Errorf("release agent run spend: %w", err)
	}
	return nil
}

func validAgentRunIDs(identity AgentRunIdentity, integrationID string) bool {
	for _, id := range []string{identity.AccountID, identity.RunID, identity.LeaseToken, identity.AgentID, integrationID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	if identity.TenantID != "" {
		if _, err := uuid.Parse(identity.TenantID); err != nil {
			return false
		}
	}
	return identity.AgentVersion >= 1
}

var (
	_ AgentRunAuthorizer  = (*PostgresAgentRuns)(nil)
	_ AgentRunSpendLedger = (*PostgresAgentRuns)(nil)
)
