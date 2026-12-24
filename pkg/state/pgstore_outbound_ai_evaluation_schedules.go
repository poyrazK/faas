package state

import (
	"context"

	"github.com/jackc/pgx/v5"
)

var _ OutboundAIEvaluationScheduleStore = (*PgStore)(nil)

const outboundAIEvaluationScheduleColumns = `account_id::text, route_id::text, position, candidate_integration_id::text, candidate_model,
       judge_integration_id::text, judge_model, sample_size, max_loss_rate, every_hours, COALESCE(paused_reason, ''),
       COALESCE(skip_reason, ''), COALESCE(last_evaluation_id::text, ''), last_run_at, next_run_at, created_at, updated_at`

func scanOutboundAIEvaluationSchedule(row pgx.Row) (OutboundAIEvaluationSchedule, error) {
	var s OutboundAIEvaluationSchedule
	err := row.Scan(&s.AccountID, &s.RouteID, &s.Position, &s.Candidate.IntegrationID, &s.Candidate.Model, &s.JudgeIntegrationID,
		&s.JudgeModel, &s.SampleSize, &s.MaxLossRate, &s.EveryHours, &s.PausedReason, &s.SkipReason, &s.LastEvaluationID,
		&s.LastRunAt, &s.NextRunAt, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

// outboundAIJudgeUsable reports whether an integration is one of the
// account's enabled AI integrations.
func outboundAIJudgeUsable(ctx context.Context, tx pgx.Tx, accountID, integrationID string) (bool, error) {
	var usable bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM outbound_integrations
		                WHERE account_id = $1 AND id = $2 AND enabled AND ai_provider IS NOT NULL AND owner_kind = 'customer')`,
		mustPgUUID(accountID), mustPgUUID(integrationID)).Scan(&usable)
	return usable, mapErr(err)
}

// PutOutboundAIEvaluationSchedule creates or replaces a target's schedule.
func (s *PgStore) PutOutboundAIEvaluationSchedule(ctx context.Context, schedule OutboundAIEvaluationSchedule) (OutboundAIEvaluationSchedule, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OutboundAIEvaluationSchedule{}, mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	targets, err := lockOutboundAIRoute(ctx, tx, schedule.AccountID, schedule.RouteID)
	if err != nil {
		return OutboundAIEvaluationSchedule{}, err
	}
	if schedule.Position < 2 || schedule.Position > targets {
		return OutboundAIEvaluationSchedule{}, ErrInvalidArgument
	}
	judge, err := outboundAIJudgeUsable(ctx, tx, schedule.AccountID, schedule.JudgeIntegrationID)
	if err != nil {
		return OutboundAIEvaluationSchedule{}, err
	}
	if !judge {
		return OutboundAIEvaluationSchedule{}, ErrInvalidArgument
	}
	saved, err := scanOutboundAIEvaluationSchedule(tx.QueryRow(ctx, `
		INSERT INTO outbound_ai_evaluation_schedules AS old
		    (account_id, route_id, position, candidate_integration_id, candidate_model, judge_integration_id, judge_model,
		     sample_size, max_loss_rate, every_hours)
		SELECT $1, target.route_id, target.position, target.integration_id, COALESCE(target.model, ''), $4, $5, $6, $7, $8
		  FROM outbound_ai_route_targets target WHERE target.route_id = $2 AND target.position = $3
		ON CONFLICT (route_id, position) DO UPDATE
		   SET candidate_integration_id = excluded.candidate_integration_id, candidate_model = excluded.candidate_model,
		       judge_integration_id = excluded.judge_integration_id, judge_model = excluded.judge_model,
		       sample_size = excluded.sample_size, max_loss_rate = excluded.max_loss_rate, every_hours = excluded.every_hours,
		       paused_reason = NULL, skip_reason = NULL, updated_at = now(),
		       last_run_at = CASE WHEN (old.candidate_integration_id, old.candidate_model)
		                                = (excluded.candidate_integration_id, excluded.candidate_model) THEN old.last_run_at END,
		       judged_until = CASE WHEN (old.candidate_integration_id, old.candidate_model)
		                                 = (excluded.candidate_integration_id, excluded.candidate_model) THEN old.judged_until END,
		       next_run_at = CASE WHEN old.paused_reason IS NULL AND (old.candidate_integration_id, old.candidate_model)
		                                = (excluded.candidate_integration_id, excluded.candidate_model)
		                          THEN LEAST(old.next_run_at, now() + make_interval(hours => excluded.every_hours::int))
		                          ELSE now() END
		RETURNING `+outboundAIEvaluationScheduleColumns, mustPgUUID(schedule.AccountID), mustPgUUID(schedule.RouteID), schedule.Position,
		mustPgUUID(schedule.JudgeIntegrationID), schedule.JudgeModel, schedule.SampleSize, schedule.MaxLossRate, schedule.EveryHours))
	if err != nil {
		return OutboundAIEvaluationSchedule{}, mapErr(err)
	}
	return saved, mapErr(tx.Commit(ctx))
}

// ListOutboundAIEvaluationSchedules lists a route's schedules.
func (s *PgStore) ListOutboundAIEvaluationSchedules(ctx context.Context, accountID, routeID string) ([]OutboundAIEvaluationSchedule, error) {
	var found bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM outbound_ai_routes WHERE account_id = $1 AND id = $2)`,
		mustPgUUID(accountID), mustPgUUID(routeID)).Scan(&found); err != nil {
		return nil, mapErr(err)
	}
	if !found {
		return nil, ErrNotFound
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+outboundAIEvaluationScheduleColumns+`
		  FROM outbound_ai_evaluation_schedules WHERE account_id = $1 AND route_id = $2 ORDER BY position`,
		mustPgUUID(accountID), mustPgUUID(routeID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]OutboundAIEvaluationSchedule, 0)
	for rows.Next() {
		schedule, err := scanOutboundAIEvaluationSchedule(rows)
		if err != nil {
			return nil, mapErr(err)
		}
		out = append(out, schedule)
	}
	return out, mapErr(rows.Err())
}

// DeleteOutboundAIEvaluationSchedule stops a target's schedule.
func (s *PgStore) DeleteOutboundAIEvaluationSchedule(ctx context.Context, accountID, routeID string, position int) error {
	command, err := s.pool.Exec(ctx, `
		DELETE FROM outbound_ai_evaluation_schedules WHERE account_id = $1 AND route_id = $2 AND position = $3`,
		mustPgUUID(accountID), mustPgUUID(routeID), position)
	if err != nil {
		return mapErr(err)
	}
	if command.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
