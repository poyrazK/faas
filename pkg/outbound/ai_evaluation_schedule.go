package outbound

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// AIEvaluationScheduleStore starts the runs of evaluation schedules.
type AIEvaluationScheduleStore interface {
	// RunDueAIEvaluationSchedule handles one due schedule and reports
	// whether there was one.
	RunDueAIEvaluationSchedule(ctx context.Context) (AIEvaluationScheduleRun, bool, error)
}

// AIEvaluationScheduleRun is what a due schedule did: started an evaluation,
// skipped the run, or paused.
type AIEvaluationScheduleRun struct {
	RouteID      string
	Position     int
	EvaluationID string
	SkipReason   string
	PausedReason string
}

// AIEvaluationScheduler starts due evaluations (ADR-20261223220000);
// AIEvaluationWorker runs them like any other.
type AIEvaluationScheduler struct {
	Store    AIEvaluationScheduleStore
	Interval time.Duration
	Log      *slog.Logger
}

// Run handles due schedules until ctx ends.
func (s *AIEvaluationScheduler) Run(ctx context.Context) {
	interval := s.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	for {
		for {
			run, ok, err := s.Store.RunDueAIEvaluationSchedule(ctx)
			if err != nil && ctx.Err() == nil && s.Log != nil {
				s.Log.Warn("outboundd: AI evaluation schedule", "err", err)
			}
			if err != nil || !ok {
				break
			}
			if s.Log != nil {
				s.Log.Info("outboundd: AI evaluation schedule due", "route_id", run.RouteID, "position", run.Position,
					"evaluation_id", run.EvaluationID, "skipped", run.SkipReason, "paused", run.PausedReason)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// RunDueAIEvaluationSchedule locks the route before its schedule, as apid
// does, then decides the run.
func (b *PostgresBackend) RunDueAIEvaluationSchedule(ctx context.Context) (AIEvaluationScheduleRun, bool, error) {
	var routeID uuid.UUID
	var run AIEvaluationScheduleRun
	err := b.pool.QueryRow(ctx, `
		SELECT route_id, position FROM outbound_ai_evaluation_schedules
		 WHERE paused_reason IS NULL AND next_run_at <= now() ORDER BY next_run_at LIMIT 1`).Scan(&routeID, &run.Position)
	if errors.Is(err, pgx.ErrNoRows) {
		return run, false, nil
	}
	if err != nil {
		return run, false, err
	}
	run.RouteID = routeID.String()
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return run, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM outbound_ai_routes WHERE id = $1 FOR UPDATE`, routeID); err != nil {
		return run, false, err
	}
	schedule, err := lockDueAIEvaluationSchedule(ctx, tx, routeID, run.Position)
	if errors.Is(err, pgx.ErrNoRows) {
		return run, true, nil // another outboundd, or apid, was first.
	}
	if err != nil {
		return run, false, err
	}
	run.PausedReason, run.SkipReason = schedule.decide()
	if run.PausedReason == "" && run.SkipReason == "" {
		id := uuid.New()
		if _, err := tx.Exec(ctx, `
			INSERT INTO outbound_ai_evaluations
			    (id, account_id, route_id, position, judge_integration_id, judge_model, sample_size, max_loss_rate,
			     scheduled, samples_after, candidate_integration_id, candidate_model)
			SELECT $3, account_id, route_id, position, judge_integration_id, judge_model, sample_size, max_loss_rate,
			       true, judged_until, candidate_integration_id, candidate_model
			  FROM outbound_ai_evaluation_schedules WHERE route_id = $1 AND position = $2`, routeID, run.Position, id); err != nil {
			return run, false, err
		}
		run.EvaluationID = id.String()
	}
	if _, err := tx.Exec(ctx, `
		UPDATE outbound_ai_evaluation_schedules
		   SET paused_reason = NULLIF($3, ''), skip_reason = NULLIF($4, ''), next_run_at = now() + make_interval(hours => every_hours::int),
		       last_evaluation_id = COALESCE(NULLIF($5, '')::uuid, last_evaluation_id),
		       last_run_at = CASE WHEN $5 = '' THEN last_run_at ELSE now() END
		 WHERE route_id = $1 AND position = $2`, routeID, run.Position, run.PausedReason, run.SkipReason, run.EvaluationID); err != nil {
		return run, false, err
	}
	return run, true, tx.Commit(ctx)
}

// dueAIEvaluationSchedule is what decides a due run.
type dueAIEvaluationSchedule struct {
	sameTarget, judgeUsable, accountActive, running, newCalls bool
	plan                                                      string
	today                                                     int
}

func (s dueAIEvaluationSchedule) decide() (paused, skipped string) {
	switch {
	case !s.sameTarget:
		return api.OutboundAIEvaluationPausedTargetChanged, ""
	case !s.judgeUsable:
		return api.OutboundAIEvaluationPausedJudgeUnavailable, ""
	case !s.accountActive || !AIGatewayEntitled(api.Plan(s.plan)):
		return "", api.OutboundAIEvaluationSkipUnavailable
	case s.running:
		return "", api.OutboundAIEvaluationSkipRunning
	case s.today >= api.OutboundAIEvaluationsPerDay:
		return "", api.OutboundAIEvaluationSkipDailyLimit
	case !s.newCalls:
		return "", api.OutboundAIEvaluationSkipNoNewCalls
	}
	return "", ""
}

func lockDueAIEvaluationSchedule(ctx context.Context, tx pgx.Tx, routeID uuid.UUID, position int) (dueAIEvaluationSchedule, error) {
	var due dueAIEvaluationSchedule
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM outbound_ai_route_targets target
		                WHERE target.route_id = schedule.route_id AND target.position = schedule.position
		                  AND target.integration_id = schedule.candidate_integration_id
		                  AND COALESCE(target.model, '') = schedule.candidate_model),
		       EXISTS (SELECT 1 FROM outbound_integrations judge
		                WHERE judge.id = schedule.judge_integration_id AND judge.account_id = schedule.account_id AND judge.enabled
		                  AND judge.ai_provider IS NOT NULL AND judge.owner_kind = 'customer'),
		       account.status IN ('active', 'past_due') AND account.abuse_hold_at IS NULL, account.plan,
		       EXISTS (SELECT 1 FROM outbound_ai_evaluations running
		                WHERE running.id = schedule.last_evaluation_id AND running.state IN ('pending', 'running')),
		       (SELECT count(*) FROM outbound_ai_evaluations today WHERE today.route_id = schedule.route_id
		           AND today.created_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
		       EXISTS (SELECT 1 `+aiEvaluationCaptures+`
		           AND log.integration_id = (SELECT first.integration_id FROM outbound_ai_route_targets first
		                                      WHERE first.route_id = schedule.route_id AND first.position = 1)
		           AND (schedule.judged_until IS NULL OR log.created_at > schedule.judged_until))
		  FROM outbound_ai_evaluation_schedules schedule JOIN accounts account ON account.id = schedule.account_id
		 WHERE schedule.route_id = $1 AND schedule.position = $2 AND schedule.paused_reason IS NULL AND schedule.next_run_at <= now()
		   FOR UPDATE OF schedule`, routeID, position).
		Scan(&due.sameTarget, &due.judgeUsable, &due.accountActive, &due.plan, &due.running, &due.today, &due.newCalls)
	return due, err
}
