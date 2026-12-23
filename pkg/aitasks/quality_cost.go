package aitasks

import (
	"math"
	"math/big"
)

// Quality costs are observational. They are never consumed by Decide.
// A pass is a completed task with a positive app-reported quality verdict.
type QualityArm struct {
	Tasks  int      `json:"tasks"`
	Passed int      `json:"passed"`
	Rate   *float64 `json:"pass_percent"`
	Cost   *int64   `json:"millicents_per_pass"`
	// spend is the arm's measured spend behind Cost, kept for the exact
	// savings and the variance estimator.
	spend int64
}

type QualityProjection struct {
	Control         QualityArm `json:"control"`
	Candidate       QualityArm `json:"candidate"`
	BreakEven       *int64     `json:"passes_to_beat_control"`
	Additional      *int64     `json:"additional_passes"`
	BreakEvenStatus string     `json:"break_even_status"`
	Gap             *float64   `json:"pass_gap_pp"`
}

type QualityReview struct {
	QualityProjection
	GapLow    *float64 `json:"pass_gap_lower_95_pp"`
	GapHigh   *float64 `json:"pass_gap_upper_95_pp"`
	Savings   *int64   `json:"savings_millicents_per_pass"`
	Low       *int64   `json:"lower_95_millicents"`
	High      *int64   `json:"upper_95_millicents"`
	Action    string   `json:"action"`
	Reasons   []string `json:"reasons"`
	Disagrees bool     `json:"disagrees"`
}

func qualityArm(m Metrics, spend *int64) QualityArm {
	a := QualityArm{Tasks: m.Tasks, Passed: m.Passed}
	if m.Tasks > 0 {
		rate := 100 * float64(m.Passed) / float64(m.Tasks)
		a.Rate = &rate
	}
	if spend != nil && *spend >= 0 && m.Passed > 0 {
		cost := perUnit(*spend, m.Passed)
		a.Cost, a.spend = &cost, *spend
	}
	return a
}

// Break-even is the first whole number of passes that strictly beats
// control at the observed total spend. A tie is not a saving.
func projectQuality(a, b Metrics, spendA, spendB *int64) QualityProjection {
	v := QualityProjection{Control: qualityArm(a, spendA), Candidate: qualityArm(b, spendB), BreakEvenStatus: "unknown"}
	if v.Control.Rate != nil && v.Candidate.Rate != nil {
		gap := *v.Candidate.Rate - *v.Control.Rate
		v.Gap = &gap
	}
	if v.Control.Cost == nil || v.Candidate.Cost == nil {
		return v
	}
	if *spendA == 0 {
		v.BreakEvenStatus = "free_control"
		return v
	}
	// Avoid overflowing the integer product or rounding a tie down.
	product := new(big.Int).Mul(big.NewInt(*spendB), big.NewInt(int64(a.Passed)))
	product.Quo(product, big.NewInt(*spendA))
	product.Add(product, big.NewInt(1))
	v.BreakEvenStatus = "above_completions"
	if !product.IsInt64() || product.Int64() > 1<<53-1 {
		return v
	}
	target := product.Int64()
	more := max(int64(0), target-int64(b.Passed))
	v.BreakEven, v.Additional = &target, &more
	if more == 0 {
		v.BreakEvenStatus = "already_cheaper"
	} else if target <= int64(b.Completed) {
		v.BreakEvenStatus = "more_passes"
	}
	return v
}

// Newcombe's unpooled Wilson interval for candidate minus control.
// Both denominators include all assignments, including failed tasks.
func passGapInterval(v QualityProjection) (float64, float64) {
	a, b := v.Control, v.Candidate
	ca, cb := *a.Rate, *b.Rate
	la, ua := lowerRate(a.Passed, a.Tasks), 100-lowerRate(a.Tasks-a.Passed, a.Tasks)
	lb, ub := lowerRate(b.Passed, b.Tasks), 100-lowerRate(b.Tasks-b.Passed, b.Tasks)
	return *v.Gap - math.Hypot(cb-lb, ua-ca), *v.Gap + math.Hypot(ub-cb, ca-la)
}

// Retain only cost moments for the quality-pass ratio. Failed work and
// completed tasks that failed quality contribute their full cost.
type qualityMoments struct{ squares, passSpend float64 }

func (m *qualityMoments) add(t Task) {
	cost := float64(t.Cost)
	m.squares += cost * cost
	if t.Reported != nil && t.Completed && t.Quality {
		m.passSpend += cost
	}
}

// variance is statistics, not money: it only sizes the interval radius,
// which is rounded up to whole millicents (radiusMillicents).
func (m qualityMoments) variance(a QualityArm) float64 {
	r, n, p := float64(a.spend)/float64(a.Passed), float64(a.Tasks), float64(a.Passed)
	residual := m.squares - 2*r*m.passSpend + p*r*r
	return max(0, residual) * n / (n - 1) / (p * p)
}

func observedSpend(m Metrics, open bool) *int64 {
	if open || m.Unobserved > 0 || m.Uncertain > 0 || m.Spend < 0 {
		return nil
	}
	return &m.Spend
}

// Inherit every live guard except the cost-per-completion comparison,
// which is replaced by savings per quality pass. Never mutate live reasons.
func compareQuality(a, b Metrics, moments [2]qualityMoments, live Recommendation, margin *float64, open bool) QualityReview {
	v := QualityReview{QualityProjection: projectQuality(a, b, observedSpend(a, open), observedSpend(b, open)), Reasons: []string{}, Action: "inconclusive"}
	block := func(reason string) { v.Reasons = append(v.Reasons, reason) }
	for _, reason := range live.Reasons {
		if reason != "savings_not_established" {
			block(reason)
		}
	}
	if margin == nil {
		block("pass_margin_unset")
	}
	if a.Missing+b.Missing > 0 {
		block("missing_outcomes")
	}
	if a.Passed == 0 || b.Passed == 0 {
		block("no_quality_passes")
	}
	if v.Control.Cost != nil && v.Candidate.Cost != nil {
		savings := meanDifference(v.Control.spend, a.Passed, v.Candidate.spend, b.Passed)
		v.Savings = &savings
	}
	if a.Passed < minCompletions || b.Passed < minCompletions {
		block("insufficient_passes")
	}
	// Do not claim precision while outcomes or charges are incomplete.
	if a.Tasks < MinSample || b.Tasks < MinSample || a.Passed < minCompletions || b.Passed < minCompletions ||
		a.Pending+b.Pending+a.Missing+b.Missing > 0 || v.Savings == nil {
		return v
	}
	lowGap, highGap := passGapInterval(v.QualityProjection)
	v.GapLow, v.GapHigh = &lowGap, &highGap
	radius := radiusMillicents(moments[0].variance(v.Control) + moments[1].variance(v.Candidate))
	low, high := *v.Savings-radius, *v.Savings+radius
	v.Low, v.High = &low, &high
	if margin == nil {
		return v
	}
	if lowGap < -*margin {
		block("pass_loss_not_ruled_out")
	}
	if low <= 0 {
		block("pass_savings_not_established")
	}
	v.Action = "keep_control"
	if len(v.Reasons) == 0 {
		v.Action = "suggest_candidate"
	}
	v.Disagrees = v.Action != live.Action
	return v
}

func (v *Review) addQualityReview(tasks []Task) {
	var moments [2]qualityMoments
	for _, t := range tasks {
		if t.Candidate {
			moments[1].add(t)
		} else {
			moments[0].add(t)
		}
	}
	r := compareQuality(v.Report.Control, v.Report.Candidate, moments, v.Report.Recommendation, v.Rollout.Config.MaxPassLossPP, v.OpenCalls > 0)
	v.QualityCost = &r
}
