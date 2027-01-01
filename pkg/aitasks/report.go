package aitasks

import (
	"math"
	"slices"
	"time"
)

// All money is AI spend in USD millicents. A nil ratio means that no
// denominator was observed. Attribution follows the first attempted call.
type Metrics struct {
	Tasks         int      `json:"tasks"`
	Completed     int      `json:"completed"`
	Failed        int      `json:"failed"`
	Missing       int      `json:"missing"`
	Pending       int      `json:"pending"`
	Passed        int      `json:"quality_passed"`
	Calls         int64    `json:"gateway_calls"`
	Attempts      int64    `json:"provider_attempts"`
	FailedCalls   int64    `json:"failed_calls"`
	Unobserved    int      `json:"without_calls"`
	Uncertain     int      `json:"uncertain_spend_tasks"`
	OffRoute      int      `json:"off_route_tasks"`
	Spend         int64    `json:"ai_spend_millicents"`
	PerCompletion *int64   `json:"ai_millicents_per_completion"`
	Completion    float64  `json:"completion_percent"`
	Coverage      float64  `json:"outcome_coverage_percent"`
	Quality       *float64 `json:"quality_percent"`
	P50           *int64   `json:"p50_completion_ms"`
	P95           *int64   `json:"p95_completion_ms"`
}

type Group struct {
	Arm       string `json:"arm"`
	Dimension string `json:"dimension"`
	Value     string `json:"value"`
	Metrics
}
type Recommendation struct {
	Action  string   `json:"action"`
	Reasons []string `json:"reasons"`
	Savings *int64   `json:"estimated_savings_millicents_per_completion"`
	Low     *int64   `json:"lower_95_millicents"`
	High    *int64   `json:"upper_95_millicents"`
}
type Report struct {
	Study          Study          `json:"study"`
	AsOf           time.Time      `json:"as_of"`
	Control        Metrics        `json:"control"`
	Candidate      Metrics        `json:"candidate"`
	Groups         []Group        `json:"groups"`
	Recommendation Recommendation `json:"recommendation"`
}

type sample struct {
	Metrics
	times                       []int64
	first, last                 time.Time
	sumSquares, successfulSpend float64
}

func (s *sample) add(t Task, cutoff time.Time) {
	s.Tasks++
	if s.first.IsZero() || t.Started.Before(s.first) {
		s.first = t.Started
	}
	if t.Started.After(s.last) {
		s.last = t.Started
	}
	s.Spend += t.Cost
	s.sumSquares += float64(t.Cost) * float64(t.Cost)
	s.Calls += t.Calls
	s.Attempts += t.Attempts
	s.FailedCalls += t.FailedCalls
	// A refused task that did not complete cost nothing. One the app still
	// completed was served by something the gateway did not see.
	if t.Calls == 0 && (!t.Refused || t.Completed) {
		s.Unobserved++
	}
	if t.Uncertain {
		s.Uncertain++
	}
	if t.OffRoute {
		s.OffRoute++
	}
	switch {
	case t.Reported == nil:
		if t.Started.After(cutoff) {
			s.Pending++
		} else {
			s.Missing++
		}
	case !t.Completed:
		s.Failed++
	default:
		s.Completed++
		if t.Quality {
			s.Passed++
		}
		s.times = append(s.times, max(0, t.Reported.Sub(t.Started).Milliseconds()))
		s.successfulSpend += float64(t.Cost)
	}
}
func (s *sample) finish() Metrics {
	if s.Tasks > 0 {
		s.Completion = 100 * float64(s.Completed) / float64(s.Tasks)
		s.Coverage = 100 * float64(s.Completed+s.Failed) / float64(s.Tasks)
	}
	if s.Completed > 0 {
		perCompletion := perUnit(s.Spend, s.Completed)
		quality := 100 * float64(s.Passed) / float64(s.Completed)
		s.PerCompletion = &perCompletion
		s.Quality = &quality
		slices.Sort(s.times)
		s.P50 = &s.times[(len(s.times)-1)/2]
		s.P95 = &s.times[(95*len(s.times)-1)/100]
	}
	return s.Metrics
}

func Analyze(study Study, tasks []Task, now time.Time) Report {
	r := Report{Study: study, AsOf: now, Groups: []Group{}}
	cutoff := now.Add(-time.Duration(study.DeadlineMinutes) * time.Minute)
	var control, trial sample
	buckets := map[[3]string]*sample{}
	for _, t := range tasks {
		arm, side := "control", &control
		if t.Candidate {
			arm, side = "candidate", &trial
		}
		side.add(t, cutoff)
		for _, pair := range [][2]string{{"model", t.Model}, {"prompt_version", t.Prompt}, {"deployment", t.Deployment}} {
			if pair[1] == "" {
				pair[1] = "unattributed"
			}
			key := [3]string{arm, pair[0], pair[1]}
			if buckets[key] == nil {
				buckets[key] = &sample{}
			}
			buckets[key].add(t, cutoff)
		}
	}
	r.Control, r.Candidate = control.finish(), trial.finish()
	for k, s := range buckets {
		r.Groups = append(r.Groups, Group{Arm: k[0], Dimension: k[1], Value: k[2], Metrics: s.finish()})
	}
	slices.SortFunc(r.Groups, func(a, b Group) int {
		return slices.Compare([]string{a.Dimension, a.Value, a.Arm}, []string{b.Dimension, b.Value, b.Arm})
	})
	r.Recommendation = decide(study, control, trial)
	return r
}

// Delta-method variance of sum(cost)/sum(completed). The residual is
// cost - ratio*completed, so a failed task still contributes its full cost.
// It is statistics, not money: it only sizes the interval radius, which is
// rounded up to whole millicents (radiusMillicents).
func (s sample) variance() float64 {
	r := float64(s.Spend) / float64(s.Completed)
	ss := s.sumSquares - 2*r*s.successfulSpend + float64(s.Completed)*r*r
	return max(0, ss) * float64(s.Tasks) / float64(s.Tasks-1) / float64(s.Completed*s.Completed)
}

func lowerRate(success, n int) float64 {
	const z = 1.96
	count := float64(n)
	p := float64(success) / count
	return 100 * (p + z*z/(2*count) - z*math.Sqrt((p*(1-p)+z*z/(4*count))/count)) / (1 + z*z/count)
}

const minCompletions = 10

func decide(study Study, a, b sample) Recommendation {
	d := Recommendation{Action: "keep_control", Reasons: []string{}}
	block := func(reason string) { d.Reasons = append(d.Reasons, reason) }
	if !study.RoutesCurrent || a.OffRoute+b.OffRoute > 0 {
		block("route_mismatch")
	}
	if a.Tasks < MinSample || b.Tasks < MinSample || a.Completed < minCompletions || b.Completed < minCompletions {
		block("insufficient_sample")
	}
	if a.Pending+b.Pending > 0 {
		block("pending_tasks")
	}
	if a.Coverage < 95 || b.Coverage < 95 {
		block("low_coverage")
	}
	if a.Unobserved+b.Unobserved > 0 || a.Uncertain+b.Uncertain > 0 {
		block("incomplete_spend")
	}
	if a.last.Before(b.first) || b.last.Before(a.first) || math.Abs(float64(a.Tasks-b.Tasks)) > 3*math.Sqrt(float64(a.Tasks+b.Tasks)) {
		block("unbalanced_traffic")
	}
	if len(d.Reasons) > 0 {
		return d
	}
	if lowerRate(b.Completed, b.Tasks) < float64(study.MinCompletion) {
		block("completion_threshold")
	}
	if lowerRate(b.Passed, b.Completed) < float64(study.MinQuality) {
		block("quality_threshold")
	}
	if *b.P95 > study.MaxP95MS {
		block("latency_threshold")
	}
	delta := meanDifference(a.Spend, a.Completed, b.Spend, b.Completed)
	radius := radiusMillicents(a.variance() + b.variance())
	low, high := delta-radius, delta+radius
	d.Savings, d.Low, d.High = &delta, &low, &high
	if low <= 0 {
		block("savings_not_established")
	}
	if len(d.Reasons) == 0 {
		d.Action = "suggest_candidate"
	}
	return d
}
