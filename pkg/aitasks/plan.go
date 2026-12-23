package aitasks

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
)

const maxEnrollment = MaxTasks * 10

// A PlanRequest never authorizes enrollment. Costs include all attempts per
// assigned task. Missing inputs deliberately leave spend unknown.
type PlanRequest struct {
	ControlMisses *int          `json:"control_quality_failures,omitempty"`
	Config        RolloutConfig `json:"config"`
	Daily         int           `json:"eligible_per_day"`
	Completion    int           `json:"expected_completion_percent"`
	Misses        int           `json:"quality_failures"`
	ControlCost   *int64        `json:"control_millicents"`
	CandidateCost *int64        `json:"candidate_millicents"`
	History       string        `json:"history_id,omitempty"`
}

type Plan struct {
	QualityCost     *QualityProjection `json:"quality_cost,omitempty"`
	Status          string             `json:"status"`
	Eligible        int                `json:"eligible_tasks"`
	Capped          bool               `json:"capped"`
	Assignments     int                `json:"assignments_per_arm"`
	Completed       int                `json:"completions_per_arm"`
	QualityMinimum  *int               `json:"quality_minimum"`
	OneMore         *int               `json:"quality_minimum_one_more"`
	MinimumMinutes  *int               `json:"minimum_enrollment_minutes"`
	ReviewMinutes   int                `json:"review_after_minutes"`
	CompletionLower *float64           `json:"completion_lower_percent"`
	QualityLower    *float64           `json:"quality_lower_percent"`
	ControlSpend    *int64             `json:"control_spend_millicents"`
	CandidateSpend  *int64             `json:"candidate_spend_millicents"`
	Simulation      *Simulation        `json:"simulation,omitempty"`
}
type Simulation struct {
	QualityClear *int `json:"quality_cost_clear,omitempty"`
	Trials       int  `json:"trials"`
	Clear        int  `json:"clear"`
	Control      int  `json:"control_tasks"`
	Candidate    int  `json:"candidate_tasks"`
}

func (p PlanRequest) Valid() bool {
	costOK := func(c *int64) bool { return c == nil || (*c >= 0 && *c <= 100000000) }
	if p.ControlMisses != nil && (p.Config.MaxPassLossPP == nil || *p.ControlMisses < 0 || *p.ControlMisses > 100) {
		return false
	}
	return p.Config.Valid() && p.Config.CI == nil && p.Config.Comparison == "" &&
		p.Daily >= 1 && p.Daily <= 10000000 && p.Completion >= 1 && p.Completion <= 100 &&
		p.Misses >= 0 && p.Misses <= 100 && costOK(p.ControlCost) && costOK(p.CandidateCost) &&
		(p.History == "" || ValidID(p.History))
}

// Find the first integer sample passing the actual comparison, including
// the minimum number of completed tasks. No finite Wilson bound reaches 100%.
func qualityMinimum(threshold, misses int) *int {
	if threshold == 100 {
		return nil
	}
	for n := max(minCompletions, misses); n <= maxEnrollment; n++ {
		if lowerRate(n-misses, n) >= float64(threshold) {
			return &n
		}
	}
	return nil
}
func projectedSpend(eligible int, unit *int64) *int64 {
	if unit == nil {
		return nil
	}
	// A fractional expected assignment still has an expected cost. Round
	// to the nearest millicent only after applying the 5% allocation.
	v := (int64(eligible)**unit + 10) / 20
	return &v
}
func forecast(p PlanRequest) Plan {
	c := p.Config
	traffic := int64(p.Daily) * int64(c.Window) / 1440
	eligible := int(min(traffic, int64(maxEnrollment)))
	n := eligible / 20
	done := n * p.Completion / 100
	v := Plan{Eligible: eligible, Capped: traffic >= maxEnrollment, Assignments: n, Completed: done,
		QualityMinimum: qualityMinimum(c.MinQuality, p.Misses), OneMore: qualityMinimum(c.MinQuality, p.Misses+1),
		ReviewMinutes: c.Window + c.DeadlineMinutes, ControlSpend: projectedSpend(eligible, p.ControlCost), CandidateSpend: projectedSpend(eligible, p.CandidateCost)}
	if p.ControlMisses != nil && done >= *p.ControlMisses && done >= p.Misses {
		control := Metrics{Tasks: n, Completed: done, Passed: done - *p.ControlMisses}
		candidate := Metrics{Tasks: n, Completed: done, Passed: done - p.Misses}
		q := projectQuality(control, candidate, v.ControlSpend, v.CandidateSpend)
		v.QualityCost = &q
	}
	if n > 0 {
		bound := lowerRate(done, n)
		v.CompletionLower = &bound
	}
	if done > 0 && done >= p.Misses {
		bound := lowerRate(done-p.Misses, done)
		v.QualityLower = &bound
	}
	switch {
	case c.MinQuality == 100 || c.MinCompletion == 100:
		v.Status = "impossible_threshold"
	case p.Completion <= c.MinCompletion:
		v.Status = "completion_assumption"
	default:
		v.Status = "above_cap"
		// Check each integer count. Rounding expected completions down can
		// temporarily put the bound back below threshold after the first pass.
		for i := MinSample; i <= maxEnrollment/20; i++ {
			completed := i * p.Completion / 100
			if v.QualityMinimum == nil || completed < *v.QualityMinimum || lowerRate(completed, i) < float64(c.MinCompletion) {
				continue
			}
			if v.MinimumMinutes == nil {
				minutes := (i*20*1440 + p.Daily - 1) / p.Daily
				// A busy app may skip this count entirely between two
				// integer minutes. Only advertise a window that passes
				// when entered back into the planner.
				actual := int(min(int64(minutes)*int64(p.Daily)/1440, int64(maxEnrollment))) / 20
				if actual != i {
					continue
				}
				v.MinimumMinutes = &minutes
				v.Status = "short_sample"
				if minutes > 10080 {
					v.Status = "beyond_window"
				}
			}
			if i == n {
				v.Status = "in_reach"
			}
		}
	}
	return v
}

// Only bootstrap a mature, settled comparison of the exact same pinned
// workload. Use a read-only snapshot and release it before simulating.
func (s *Store) Plan(ctx context.Context, account, app string, p PlanRequest) (Plan, error) {
	if !p.Valid() {
		return Plan{}, ErrInvalid
	}
	v := forecast(p)
	if p.History == "" {
		return v, nil
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Plan{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	r, err := scanRollout(tx.QueryRow(ctx, `SELECT `+rolloutFields+` FROM outbound_ai_rollouts WHERE account_id=$1 AND app_id=$2 AND id=$3 AND starts_at>now()-interval '30 days'`, account, app, p.History))
	if err != nil {
		return Plan{}, err
	}
	a, b := r.Config, p.Config
	if a.TaskType != b.TaskType || a.Success != b.Success || a.Deployment != b.Deployment || a.PromptID != b.PromptID || a.Version != b.Version || a.Control != b.Control || a.Candidate != b.Candidate || a.DeadlineMinutes != b.DeadlineMinutes {
		return Plan{}, ErrConflict
	}
	if err = r.current(ctx, tx, account, app); err != nil {
		return Plan{}, err
	}
	if time.Now().Before(r.Close.Add(time.Duration(a.DeadlineMinutes)*time.Minute)) || r.Reason == "operational_regression" {
		return v, nil
	}
	var review Review
	tasks, err := measuredTasks(ctx, tx, r.ID, &review)
	if err != nil {
		return Plan{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Plan{}, err
	}
	if review.OpenCalls == 0 {
		v.Simulation, err = simulate(ctx, p, v.Eligible, tasks)
	}
	return v, err
}

// Resample whole tasks (cost, latency and verdict together) within each
// arm and redraw the traffic split. This is a sensitivity check, never a
// promotion decision. A fixed seed makes repeat requests reproducible.
func simulate(ctx context.Context, p PlanRequest, eligible int, tasks []Task) (*Simulation, error) {
	var arms [2][]Task
	for _, t := range tasks {
		if t.Reported == nil || t.Uncertain || t.Calls == 0 || t.OffRoute {
			return nil, nil
		}
		side := 0
		if t.Candidate {
			side = 1
		}
		arms[side] = append(arms[side], t)
	}
	if len(arms[0]) < MinSample || len(arms[1]) < MinSample {
		return nil, nil
	}
	v := &Simulation{Trials: 100, Control: len(arms[0]), Candidate: len(arms[1])}
	if p.Config.MaxPassLossPP != nil {
		v.QualityClear = new(int)
	}
	random := rand.New(rand.NewPCG(41, 5))
	study := Study{Config: p.Config.Config, RoutesCurrent: true}
	for range v.Trials {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var samples [2]sample
		var costs [2]qualityMoments
		for i := range eligible {
			side := random.IntN(20)
			if side > 1 {
				continue
			}
			group := arms[side]
			t := group[random.IntN(len(group))]
			delay := t.Reported.Sub(t.Started)
			t.Started = time.Unix(0, int64(i))
			end := t.Started.Add(delay)
			t.Reported = &end
			samples[side].add(t, time.Time{})
			if v.QualityClear != nil {
				costs[side].add(t)
			}
		}
		samples[0].finish()
		samples[1].finish()
		live := decide(study, samples[0], samples[1])
		if v.QualityClear != nil {
			q := compareQuality(samples[0].Metrics, samples[1].Metrics, costs, live, p.Config.MaxPassLossPP, false)
			if q.Action == "suggest_candidate" {
				(*v.QualityClear)++
			}
		}
		if live.Action == "suggest_candidate" {
			v.Clear++
		}
	}
	return v, nil
}
