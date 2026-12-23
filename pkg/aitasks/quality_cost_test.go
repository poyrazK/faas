package aitasks

import (
	"math"
	"reflect"
	"slices"
	"testing"
	"time"
)

func ticketSample(passes int) (Study, []Task, time.Time) {
	st := sampleStudy()
	st.MinCompletion, st.MinQuality, st.MaxP95MS, st.DeadlineMinutes = 80, 90, 30000, 60
	now := time.Unix(1800000000, 0)
	tasks := make([]Task, 0, 2000)
	for i := range 1000 {
		end := now.Add(-time.Duration(1000-i) * time.Second)
		a := Task{Started: end.Add(-time.Second), Reported: &end, Completed: i < 900, Quality: i < 891, Calls: 1, Attempts: 1, Cost: 9000}
		b := a
		b.Candidate, b.Quality, b.Cost = true, i < passes, 8640
		tasks = append(tasks, a, b)
	}
	return st, tasks, now
}
func TestQualityCostDecisionBoundaries(t *testing.T) {
	margin := 4.0
	for _, tc := range []struct {
		passes       int
		live, shadow string
		more         int64
	}{
		{827, "keep_control", "keep_control", 29},
		{828, "suggest_candidate", "keep_control", 28},
		{855, "suggest_candidate", "keep_control", 1},
		{856, "suggest_candidate", "keep_control", 0},
		{891, "suggest_candidate", "suggest_candidate", 0},
	} {
		st, tasks, now := ticketSample(tc.passes)
		v := Review{Report: Analyze(st, tasks, now)}
		v.Rollout.Config.MaxPassLossPP = &margin
		before := Analyze(st, tasks, now).Recommendation
		v.addQualityReview(tasks)
		q := v.QualityCost
		if !reflect.DeepEqual(before, v.Report.Recommendation) || before.Action != tc.live || q.Action != tc.shadow || q.Disagrees != (tc.live != tc.shadow) {
			t.Fatalf("passes %d live %+v shadow %+v", tc.passes, before, q)
		}
		if *q.BreakEven != 856 || *q.Additional != tc.more || *q.Candidate.Cost != int64(math.Round(8640000/float64(tc.passes))) || *q.Control.Cost != 10101 || *q.Candidate.Rate != float64(tc.passes)/10 {
			t.Fatal(q)
		}
		if *q.GapLow >= *q.Gap || *q.Gap >= *q.GapHigh || *q.Low >= *q.Savings || *q.High <= *q.Savings {
			t.Fatal("bad intervals", q)
		}
		if tc.passes == 828 && (!slices.Contains(q.Reasons, "pass_loss_not_ruled_out") || math.Abs(*q.Gap+6.3) > 1e-8 || *q.Savings >= 0) {
			t.Fatal(q)
		}
		// At constant cost per task the variance simplifies to
		// costPerPass² * (1-passRate) / (passRate * (tasks-1)). Money is whole
		// millicents: savings -333.77 rounds to -334 and the radius 367.39 is
		// rounded up to 368, so the exact interval [-701.16, 33.62] widens to
		// [-702, 34].
		if tc.passes == 828 && (math.Abs(*q.GapLow+9.341595) > 0.00001 || math.Abs(*q.GapHigh+3.261118) > 0.00001 ||
			*q.Low != -702 || *q.High != 34) {
			t.Fatalf("wrong intervals gap [%v, %v] savings [%v, %v]", *q.GapLow, *q.GapHigh, *q.Low, *q.High)
		}
		if tc.passes == 856 && (*q.Savings <= 0 || *q.Low >= 0 || !slices.Contains(q.Reasons, "pass_savings_not_established")) {
			t.Fatal("break-even conflated with confidence")
		}
		if tc.passes == 891 && (*q.Low <= 0 || *q.GapLow < -margin) {
			t.Fatal(q)
		}
	}
}
func TestQualityCostRetainsGuards(t *testing.T) {
	st, tasks, now := ticketSample(891)
	v := Review{Report: Analyze(st, tasks, now)}
	v.addQualityReview(tasks)
	if v.QualityCost.Action != "inconclusive" || v.QualityCost.Savings == nil || !slices.Contains(v.QualityCost.Reasons, "pass_margin_unset") {
		t.Fatal("legacy")
	}
	margin := 0.0
	v.Rollout.Config.MaxPassLossPP = &margin
	v.addQualityReview(tasks)
	if !slices.Contains(v.QualityCost.Reasons, "pass_loss_not_ruled_out") {
		t.Fatal("zero tolerance cannot assume zero uncertainty")
	}
	margin = 4
	v.Report.Recommendation = Recommendation{Action: "keep_control", Reasons: []string{"agent_evidence_changed", "latency_threshold", "savings_not_established"}}
	v.addQualityReview(tasks)
	if !slices.Equal(v.QualityCost.Reasons, []string{"agent_evidence_changed", "latency_threshold"}) || v.QualityCost.Action != "keep_control" {
		t.Fatal(v.QualityCost)
	}
	// Removing only the completion-based cost guard can reverse the suggested decision.
	v.Report.Recommendation.Reasons = []string{"savings_not_established"}
	v.addQualityReview(tasks)
	if !v.QualityCost.Disagrees || v.QualityCost.Action != "suggest_candidate" || v.Report.Recommendation.Action != "keep_control" {
		t.Fatal(v.QualityCost)
	}
	v.OpenCalls = 1
	v.addQualityReview(tasks)
	if v.QualityCost.Savings != nil || v.QualityCost.Candidate.Cost != nil || v.QualityCost.BreakEven != nil {
		t.Fatal("open spend")
	}
	for _, corrupt := range []func(*Task){
		func(t *Task) { t.Uncertain = true },
		func(t *Task) { t.Calls = 0 },
		func(t *Task) { t.Reported = nil },
	} {
		copyTasks := slices.Clone(tasks)
		corrupt(&copyTasks[1])
		v = Review{Report: Analyze(st, copyTasks, now)}
		v.Rollout.Config.MaxPassLossPP = &margin
		v.addQualityReview(copyTasks)
		if v.QualityCost.Low != nil || v.QualityCost.Action != "inconclusive" {
			t.Fatal(v.QualityCost)
		}
		if copyTasks[1].Reported != nil && v.QualityCost.Candidate.Cost != nil {
			t.Fatal("incomplete spend treated as free")
		}
	}
}
func TestQualityCostExactBreakEven(t *testing.T) {
	a := Metrics{Tasks: 100, Passed: 80, Completed: 90}
	b := Metrics{Tasks: 100, Passed: 40, Completed: 90}
	costA, costB := int64(1<<60), int64(1<<59)
	q := projectQuality(a, b, &costA, &costB)
	if *q.BreakEven != 41 || *q.Additional != 1 || q.BreakEvenStatus != "more_passes" {
		t.Fatal(q)
	}
	costB--
	if q = projectQuality(a, b, &costA, &costB); *q.BreakEven != 40 || q.BreakEvenStatus != "already_cheaper" {
		t.Fatal(q)
	}
	costA = 0
	if q = projectQuality(a, b, &costA, &costB); q.BreakEven != nil || q.BreakEvenStatus != "free_control" {
		t.Fatal(q)
	}
	costA = 100
	costB = 150
	if q = projectQuality(a, b, &costA, &costB); q.BreakEvenStatus != "above_completions" || *q.BreakEven != 121 {
		t.Fatal(q)
	}
	b.Passed = 0
	if q = projectQuality(a, b, &costA, &costB); q.Candidate.Cost != nil || q.BreakEven != nil || *q.Candidate.Rate != 0 {
		t.Fatal(q)
	}
}
func TestQualityPlan(t *testing.T) {
	p := testPlan()
	p.Daily = 20000
	p.Config.MinQuality = 90 // Match the ticket regression fixture.
	p.Misses = 72
	a, b, misses, margin := int64(9000), int64(8640), 9, 4.0
	p.ControlCost, p.CandidateCost = &a, &b
	if forecast(p).QualityCost != nil {
		t.Fatal("unrequested projection")
	}
	p.ControlMisses = &misses
	if p.Valid() {
		t.Fatal("no threshold")
	}
	p.Config.MaxPassLossPP = &margin
	if !p.Valid() {
		t.Fatal(p)
	}
	q := forecast(p).QualityCost
	if q == nil || *q.BreakEven != 856 || *q.Additional != 28 || q.Control.Passed != 891 || q.Candidate.Passed != 828 {
		t.Fatal(q)
	}
	p.ControlCost = nil
	if forecast(p).QualityCost.BreakEven != nil {
		t.Fatal("missing cost")
	}
	_, history, _ := ticketSample(828)
	sim, err := simulate(t.Context(), p, 20000, history)
	if err != nil || sim.QualityClear == nil || *sim.QualityClear >= sim.Clear {
		t.Fatal(sim, err)
	}
	p.ControlMisses = nil
	p.Config.MaxPassLossPP = nil
	off, err := simulate(t.Context(), p, 20000, history)
	if err != nil || off.QualityClear != nil || off.Clear != sim.Clear {
		t.Fatal(off, err)
	}
	for _, x := range []float64{-1, 100.1, math.NaN()} {
		p.Config.MaxPassLossPP = &x
		if p.Valid() {
			t.Fatal("invalid tolerance accepted", x)
		}
	}
}
