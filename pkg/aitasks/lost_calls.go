package aitasks

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// statusHostLost closes a call whose gateway host died before finishing it
// (ADR-20261223121730 amendment 2). It is the platform's failure, so it does
// not count toward the automatic stop, and it is no HTTP status, so no
// provider answer can look like it. Its spend may be incomplete, so a review
// leaves its task out of the comparison (leaveOutLost). A host that was only
// slow overwrites it when it finishes the call.
const statusHostLost = -1

// CloseLostCalls closes the open calls that started at least grace ago and
// have no provider attempt left to settle: an attempt's lease lives as long
// as the attempt does, and names its call.
func (s *Store) CloseLostCalls(ctx context.Context, grace time.Duration) (int64, error) {
	const lost = `c.finished_at IS NULL AND c.started_at<=now()-make_interval(secs=>$1)
 AND NOT EXISTS(SELECT FROM outbound_admission_leases l WHERE l.ai_call->'rollout'->>'call'=c.id::text)`
	var closed int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The rollout comes first, as in FinishCall.
		rows, err := tx.Query(ctx, `SELECT r.id::text FROM outbound_ai_rollouts r
 WHERE r.id IN (SELECT c.rollout_id FROM outbound_ai_rollout_calls c WHERE `+lost+`) ORDER BY r.id FOR NO KEY UPDATE`, grace.Seconds())
		if err != nil {
			return err
		}
		rollouts, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || len(rollouts) == 0 {
			return err
		}
		for _, id := range rollouts {
			var calls, measured int64
			if err := tx.QueryRow(ctx, `WITH closed AS (
 UPDATE outbound_ai_rollout_calls c SET status=$3,finished_at=clock_timestamp() WHERE c.rollout_id=$2 AND `+lost+` RETURNING c.task_id)
 SELECT count(*),count(*) FILTER(WHERE t.arm IN('control','candidate')) FROM closed JOIN outbound_ai_rollout_tasks t ON t.rollout_id=$2 AND t.task_id=closed.task_id`,
				grace.Seconds(), id, statusHostLost).Scan(&calls, &measured); err != nil {
				return err
			}
			closed += calls
			if measured > 0 {
				if err := changed(ctx, tx, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return closed, nil
}
