package aitasks

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/agentcheck"
	"github.com/onebox-faas/faas/pkg/api"
)

type Dispatch struct {
	ID, Route, Trace, Arm string
	Rollout               Rollout
}

// BeginCall records one logical call of an enrolled task. Only measured
// arms lock the rollout row (they bump its revision) and ordinary tasks skip
// the pin check, so an app's normal traffic through a rollout is not
// serialized. A task without a row (past the enrollment cap, or after the
// rollout expired) is served on its untracked route without a call row; its
// charges write nothing.
func (s *Store) BeginCall(ctx context.Context, k Scope, task string) (Dispatch, error) {
	var d Dispatch
	if !ValidID(task) {
		return d, ErrInvalid
	}
	arm, err := s.taskArm(ctx, k, task)
	if err != nil {
		return d, err
	}
	err = s.withRollout(ctx, k, measured(arm), func(tx pgx.Tx, r Rollout) error {
		if arm == "" {
			if !r.untracked() {
				// The task must enroll first.
				return ErrConflict
			}
			d.Arm, d.Trace, d.ID, d.Rollout = untrackedArm(r), "g4_"+uuid.NewString(), uuid.NewString(), r
			d.Route = routeFor(r, d.Arm)
			return nil
		}
		if arm != "normal" {
			if err := r.current(ctx, tx, k.Account, k.App); err != nil {
				return err
			}
		}
		// Cap retries and require an open logical task. A stop changes new
		// assignments only. Calls already enrolled keep their original arm.
		err := tx.QueryRow(ctx, `SELECT arm,trace_id FROM outbound_ai_rollout_tasks t WHERE t.rollout_id=$1 AND t.task_id=$2 AND t.reported_at IS NULL
 AND (SELECT count(*) FROM outbound_ai_rollout_calls c WHERE c.rollout_id=t.rollout_id AND c.task_id=t.task_id)<$3`, k.ID, task, api.AITaskMaxCallsPerTask).Scan(&d.Arm, &d.Trace)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		d.ID, d.Route, d.Rollout = uuid.NewString(), routeFor(r, d.Arm), r
		if _, err = tx.Exec(ctx, `INSERT INTO outbound_ai_rollout_calls(id,rollout_id,task_id) VALUES($1,$2,$3)`, d.ID, k.ID, task); err != nil {
			return err
		}
		if measured(d.Arm) {
			return changed(ctx, tx, k.ID)
		}
		return nil
	})
	return d, err
}

// Record completion separately from provider charges. A crash between
// admission and settlement leaves an explicit blocker, never free traffic,
// until CloseLostCalls closes the call with its spend marked uncertain.
// charges is how many attempts must have settled; status 599 says that they
// did not. A finished call without charges therefore cost nothing: it was
// refused before a provider saw it.
func (s *Store) FinishCall(ctx context.Context, k Scope, d Dispatch, status, charges int) error {
	return s.withRollout(ctx, k, measured(d.Arm), func(tx pgx.Tx, r Rollout) error {
		cmd, err := tx.Exec(ctx, `UPDATE outbound_ai_rollout_calls SET status=CASE WHEN $4::int<>(SELECT count(*) FROM outbound_ai_rollout_charges WHERE call_id=$2) THEN 599 ELSE $3::int END,finished_at=clock_timestamp()
 WHERE rollout_id=$1 AND id=$2 AND (finished_at IS NULL OR status=$5)`, k.ID, d.ID, status, charges, statusHostLost)
		if err != nil || cmd.RowsAffected() == 0 {
			return err
		}
		if measured(d.Arm) {
			if err = changed(ctx, tx, k.ID); err != nil {
				return err
			}
		}
		if r.State == "stopped" || d.Arm != "candidate" && d.Arm != "promoted" {
			return nil
		}
		// Three failures, uncertain charges or slow calls in the last ten
		// candidate calls stop further exposure without waiting for outcomes.
		var bad int
		err = tx.QueryRow(ctx, `SELECT count(*) FROM (
 SELECT c.status,c.finished_at-c.started_at AS elapsed, c.id FROM outbound_ai_rollout_calls c
 JOIN outbound_ai_rollout_tasks t USING(rollout_id,task_id)
 WHERE c.rollout_id=$1 AND t.arm=$2 AND c.finished_at IS NOT NULL AND c.status<>$4 ORDER BY c.finished_at DESC LIMIT 10
 ) z WHERE status NOT BETWEEN 200 AND 299 OR elapsed > ($3::bigint * interval '1 millisecond')
 OR EXISTS(SELECT FROM outbound_ai_rollout_charges b WHERE b.call_id=z.id AND (b.uncertain OR b.failed))
 OR NOT EXISTS(SELECT FROM outbound_ai_rollout_charges b WHERE b.call_id=z.id)`, k.ID, d.Arm, r.Config.MaxP95MS, statusHostLost).Scan(&bad)
		if err != nil || bad < 3 {
			return err
		}
		// Promoted calls finish without the rollout lock; the state guard
		// keeps concurrent stops from writing twice.
		_, err = tx.Exec(ctx, `UPDATE outbound_ai_rollouts SET state='stopped',reason='operational_regression',decided_at=now(),revision=revision+1 WHERE id=$1 AND state<>'stopped'`, k.ID)
		return err
	})
}

type Served struct {
	Arm         string `json:"arm"`
	Integration string `json:"integration_id"`
	Model       string `json:"model"`
	Position    int    `json:"position"`
	Calls       int    `json:"calls"`
	Failures    int    `json:"failures"`
	Spend       int64  `json:"ai_spend_millicents"`
}
type Review struct {
	FallbackAnalysis  *FallbackReview `json:"fallback_analysis,omitempty"`
	QualityCost       *QualityReview  `json:"quality_cost,omitempty"`
	Rollout           Rollout         `json:"rollout"`
	Report            Report          `json:"report"`
	Matures           time.Time       `json:"matures_at"`
	Eligible          int             `json:"eligible_tasks"`
	OpenCalls         int             `json:"open_calls"`
	FallbackControl   float64         `json:"control_fallback_percent"`
	FallbackCandidate float64         `json:"candidate_fallback_percent"`
	LostControl       int             `json:"control_lost_tasks"`
	LostCandidate     int             `json:"candidate_lost_tasks"`
	Targets           []Served        `json:"targets"`
}

func measuredTasks(ctx context.Context, tx pgx.Tx, id string, out *Review) ([]Task, error) {
	// First aggregate per logical call, then per task. Each fallback has a
	// different lease and spend, but counts once in the fallback percentage.
	rows, err := tx.Query(ctx, `WITH calls AS (
 SELECT c.id,c.task_id, c.finished_at IS NULL AS pending,count(b.lease_id) AS charges,
 coalesce(sum(b.attempts),0) AS attempts,count(*) FILTER(WHERE b.failed) AS failed,
 coalesce(sum(b.cost_millicents),0) AS spend, coalesce(c.status=$2,false) AS lost,
 (coalesce(bool_or(b.uncertain),c.finished_at IS NULL) OR c.status=599) AS uncertain,
 bool_or(b.target_position>1) AS fallback
 FROM outbound_ai_rollout_calls c LEFT JOIN outbound_ai_rollout_charges b ON b.call_id=c.id
 WHERE c.rollout_id=$1 GROUP BY c.id)
 SELECT t.arm='candidate',t.started_at,t.reported_at,coalesce(t.completed,false),coalesce(t.quality_passed,false),
 coalesce(sum(c.charges),0)::bigint,coalesce(sum(c.attempts),0)::bigint,coalesce(sum(c.failed),0)::bigint,coalesce(sum(c.spend),0)::bigint,
 coalesce(bool_or(c.uncertain OR c.lost),false),coalesce(bool_or(c.lost) AND NOT bool_or(c.uncertain AND NOT c.lost),false),count(*) FILTER(WHERE c.pending),count(c.id),count(*) FILTER(WHERE c.fallback)
 FROM outbound_ai_rollout_tasks t LEFT JOIN calls c ON c.task_id=t.task_id
 WHERE t.rollout_id=$1 AND t.arm IN ('control','candidate') GROUP BY t.rollout_id,t.task_id ORDER BY t.started_at,t.task_id`, id, statusHostLost)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []Task{}
	var calls, falls [2]int
	for rows.Next() {
		var t Task
		var pending, n, f int
		err = rows.Scan(&t.Candidate, &t.Started, &t.Reported, &t.Completed, &t.Quality, &t.Calls, &t.Attempts, &t.FailedCalls, &t.Cost, &t.Uncertain, &t.Lost, &pending, &n, &f)
		if err != nil {
			return nil, err
		}
		t.Refused = n > 0 && pending == 0 && t.Calls == 0 && !t.Uncertain
		idx := 0
		if t.Candidate {
			idx = 1
		}
		calls[idx] += n
		falls[idx] += f
		if out.FallbackAnalysis != nil {
			out.FallbackAnalysis.addTask(t, n, f, pending)
		}
		out.OpenCalls += pending
		tasks = append(tasks, t)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out.FallbackControl = 100 * float64(falls[0]) / float64(max(1, calls[0]))
	out.FallbackCandidate = 100 * float64(falls[1]) / float64(max(1, calls[1]))
	return tasks, nil
}

func (s *Store) readReview(ctx context.Context, tx pgx.Tx, k Scope, r Rollout) (Review, error) {
	out := Review{Rollout: r, Targets: []Served{}, Matures: r.Close.Add(time.Duration(r.Config.DeadlineMinutes) * time.Minute)}
	var extra string
	if k.FallbackAnalysis {
		out.FallbackAnalysis = &FallbackReview{}
		extra = `, sum(greatest(b.attempts-1,0))::bigint, count(*) FILTER (WHERE b.attempts=0)`
	}
	err := r.current(ctx, tx, k.Account, k.App)
	if err != nil && !errors.Is(err, ErrConflict) {
		return out, err
	}
	st := Study{Config: r.Config.Config, ID: k.ID, Created: r.Start, RoutesCurrent: err == nil}
	var now time.Time
	err = tx.QueryRow(ctx, `SELECT clock_timestamp(),count(*) FROM outbound_ai_rollout_tasks WHERE rollout_id=$1 AND started_at<$2`, k.ID, r.Close).Scan(&now, &out.Eligible)
	if err != nil {
		return out, err
	}
	tasks, err := measuredTasks(ctx, tx, k.ID, &out)
	if err != nil {
		return out, err
	}
	tasks = out.leaveOutLost(tasks)
	out.Report = Analyze(st, tasks, now)
	// Actual targets across all attempts replace the observational study's
	// first-call dimensions. Deployment and prompt are fixed by this rollout.
	out.Report.Groups = []Group{}
	rows, err := tx.Query(ctx, `SELECT t.arm,b.integration_id::text,b.model,b.target_position,count(*),count(*) FILTER(WHERE b.failed),sum(b.cost_millicents)::bigint`+extra+`
 FROM outbound_ai_rollout_tasks t JOIN outbound_ai_rollout_calls c USING(rollout_id,task_id)
 JOIN outbound_ai_rollout_charges b ON b.call_id=c.id
 WHERE t.rollout_id=$1 AND t.arm IN('control','candidate') GROUP BY 1,2,3,4 ORDER BY 1,4,2,3`, k.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v Served
		dest := []any{&v.Arm, &v.Integration, &v.Model, &v.Position, &v.Calls, &v.Failures, &v.Spend}
		var retries, hits int64
		if k.FallbackAnalysis {
			dest = append(dest, &retries, &hits)
		}
		if err = rows.Scan(dest...); err != nil {
			return out, err
		}
		if k.FallbackAnalysis {
			out.FallbackAnalysis.addTarget(v, retries, hits)
		}
		out.Targets = append(out.Targets, v)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	out.guard(now)
	if r.receipt != "" && r.State == "running" {
		if !k.AgentChecks {
			out.Report.Recommendation.Action = "keep_control"
			out.Report.Recommendation.Reasons = append(out.Report.Recommendation.Reasons, "evidence_unavailable")
		} else if _, err := s.verifyAgent(ctx, tx, k.Account, k.App, r.Config, r, r.receipt, agentcheck.PromotionAge); err != nil {
			out.Report.Recommendation.Action = "keep_control"
			out.Report.Recommendation.Reasons = append(out.Report.Recommendation.Reasons, "agent_evidence_changed")
		}
	}
	if k.QualityCost {
		out.addQualityReview(tasks)
	}
	return out, nil
}

// leaveOutLost counts the tasks whose gateway host died and returns the ones
// to compare. Up to api.AITaskMaxLostPercent of each arm is left out: the real
// spend of such a task is unknown, and losing a host says nothing about its
// route. Past that in either arm every task stays, so the review is blocked
// by incomplete_spend: long tasks are likelier to lose their host, and leaving
// many out would favor the arm that has them.
func (v *Review) leaveOutLost(tasks []Task) []Task {
	var total, lost [2]int
	for _, t := range tasks {
		arm := 0
		if t.Candidate {
			arm = 1
		}
		total[arm]++
		if t.Lost {
			lost[arm]++
		}
	}
	v.LostControl, v.LostCandidate = lost[0], lost[1]
	for arm := range lost {
		if 100*lost[arm] > api.AITaskMaxLostPercent*total[arm] {
			return tasks
		}
	}
	return slices.DeleteFunc(tasks, func(t Task) bool { return t.Lost })
}

func (v *Review) guard(now time.Time) {
	d := &v.Report.Recommendation
	block := func(reason string) { d.Action = "keep_control"; d.Reasons = append(d.Reasons, reason) }
	if now.Before(v.Rollout.Close) {
		block("enrollment_open")
	} else if now.Before(v.Matures) {
		block("awaiting_outcomes")
	}
	if v.OpenCalls > 0 {
		block("unsettled_calls")
	}
	if v.Rollout.State == "stopped" {
		block(v.Rollout.Reason)
	}
}
func (s *Store) Review(ctx context.Context, k Scope) (Review, error) {
	var out Review
	err := s.locked(ctx, k, func(tx pgx.Tx, r Rollout) error {
		if r.hidden() {
			return ErrNotFound
		}
		var err error
		out, err = s.readReview(ctx, tx, k, r)
		return err
	})
	return out, err
}

type Decision struct {
	Action   string `json:"action"`
	Revision int64  `json:"revision"`
}

func (s *Store) Decide(ctx context.Context, k Scope, d Decision) (Rollout, error) {
	var out Rollout
	// A promotion recomputes only the live rule, without advisory reports.
	k.QualityCost, k.FallbackAnalysis = false, false
	if d.Action != "stop" && d.Action != "promote" {
		return out, ErrInvalid
	}
	err := s.locked(ctx, k, func(tx pgx.Tx, r Rollout) error {
		if r.hidden() {
			return ErrNotFound
		}
		if r.State == "stopped" {
			return refuse("The task canary is already stopped.")
		}
		state, reason := "stopped", "operator_stop"
		if d.Action == "promote" {
			if r.State != "running" {
				return refuse("The task canary is already promoted.")
			}
			if d.Revision != r.Revision {
				return refuse("The task canary changed since that review. Review it again and use its current revision.")
			}
			v, err := s.readReview(ctx, tx, k, r)
			if err != nil {
				return err
			}
			if v.Report.Recommendation.Action != "suggest_candidate" {
				return refuse("The review does not suggest the candidate.")
			}
			state, reason = "promoted", "operator_approval"
		}
		var err error
		out, err = scanRollout(tx.QueryRow(ctx, `UPDATE outbound_ai_rollouts SET state=$2,reason=$3,revision=revision+1,decided_at=now()
 WHERE id=$1 RETURNING `+rolloutFields, k.ID, state, reason))
		return err
	})
	return out, err
}

func (s *Store) VerifyPins(ctx context.Context, account, app string, r Rollout) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return r.current(ctx, tx, account, app)
}
