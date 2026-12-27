package aitasks

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// A runtime receipt lets the owning app reconcile a ticket even when it
// belongs to ordinary traffic and does not contribute to the comparison.
type Receipt struct {
	TaskID    string `json:"task_id"`
	Arm       string `json:"arm"`
	Status    string `json:"status"`
	Quality   *bool  `json:"quality_passed,omitempty"`
	Calls     int    `json:"calls"`
	Open      int    `json:"open_calls"`
	Attempts  int    `json:"provider_attempts"`
	Spend     int64  `json:"ai_spend_millicents"`
	Uncertain bool   `json:"uncertain"`
}

func (s *Store) Receipt(ctx context.Context, k Scope, task string) (Receipt, error) {
	var v Receipt
	if !ValidID(task) {
		return v, ErrInvalid
	}
	err := s.pool.QueryRow(ctx, `SELECT t.task_id::text,t.arm,
 CASE WHEN t.completed THEN 'completed' WHEN t.completed IS FALSE THEN 'failed'
 WHEN t.started_at+make_interval(mins=>(r.config->>'deadline_minutes')::int)<=now() THEN 'missing' ELSE 'pending' END,
 t.quality_passed,count(distinct c.id),count(distinct c.id) FILTER(WHERE c.finished_at IS NULL),
 coalesce(sum(b.attempts),0),coalesce(sum(b.cost_millicents),0)::bigint,
 bool_or(b.lease_id IS NULL OR b.uncertain OR c.finished_at IS NULL OR c.status IN(599,-1))
 FROM outbound_ai_rollouts r JOIN outbound_ai_rollout_tasks t ON t.rollout_id=r.id
 LEFT JOIN outbound_ai_rollout_calls c ON c.rollout_id=t.rollout_id AND c.task_id=t.task_id
 LEFT JOIN outbound_ai_rollout_charges b ON b.call_id=c.id
 WHERE r.account_id=$1 AND r.app_id=$2 AND r.id=$3 AND t.task_id=$4 AND r.starts_at>now()-interval '30 days'
 GROUP BY r.id,t.rollout_id,t.task_id`, k.Account, k.App, k.ID, task).Scan(&v.TaskID, &v.Arm, &v.Status, &v.Quality, &v.Calls, &v.Open, &v.Attempts, &v.Spend, &v.Uncertain)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}
