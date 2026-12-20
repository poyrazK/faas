package aitasks

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testPlan() PlanRequest {
	c := RolloutConfig{Config: sampleStudy().Config, Deployment: uuid.NewString(), PromptID: uuid.NewString(), Version: 1, Window: 1440, Success: "resolved"}
	c.MinCompletion, c.MinQuality = 80, 95
	return PlanRequest{Config: c, Daily: 1000, Completion: 90}
}

func TestQualityBoundaryMatchesDecision(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct{ q, misses, want int }{{95, 0, 73}, {95, 1, 110}, {99, 0, 381}, {90, 0, 35}} {
		n := qualityMinimum(tc.q, tc.misses)
		if n == nil || *n != tc.want {
			t.Fatal(tc, n)
		}
		for _, count := range []int{*n - 1, *n} {
			st := sampleStudy()
			st.MinQuality = tc.q
			tasks := exampleTasks(now, 100, 100)[:2]
			var measured []Task
			for i := range max(count, MinSample) {
				a, b := tasks[0], tasks[1]
				b.Completed = i < count
				b.Quality = i >= tc.misses
				measured = append(measured, a, b)
			}
			decision := Analyze(st, measured, now).Recommendation
			if slices.Contains(decision.Reasons, "quality_threshold") != (count < *n) {
				t.Fatal(tc, count, decision)
			}
		}
	}
}
func TestPlanThresholds(t *testing.T) {
	p := testPlan()
	unit := int64(12000)
	p.CandidateCost = &unit
	v := forecast(p)
	if !p.Valid() || v.Status != "short_sample" || v.Completed != 45 || v.Assignments != 50 || *v.QualityMinimum != 73 || *v.OneMore != 110 || *v.CandidateSpend != 600000 || v.ControlSpend != nil || v.ReviewMinutes != 1450 || v.Simulation != nil {
		t.Fatal(v)
	}
	p.Config.Window = *v.MinimumMinutes
	if forecast(p).Status != "in_reach" {
		t.Fatal(forecast(p))
	}
	p.Config.Window--
	if forecast(p).Status == "in_reach" {
		t.Fatal("early")
	}
	p.Daily = 1
	if forecast(p).Status != "beyond_window" || forecast(p).QualityLower != nil {
		t.Fatal("low volume")
	}
	p.Daily = 100000
	if v = forecast(p); !v.Capped || v.Eligible != 50000 || v.Assignments != 2500 {
		t.Fatal(v)
	}
	p.Config.MinCompletion = 90
	if forecast(p).Status != "completion_assumption" {
		t.Fatal("expected rate cannot pass")
	}
	p.Config.MinCompletion = 89
	if forecast(p).Status != "above_cap" {
		t.Fatal("cap")
	}
	p.Config.MinQuality = 100
	if v = forecast(p); v.Status != "impossible_threshold" || v.QualityMinimum != nil {
		t.Fatal(v)
	}
	p.Config.MinQuality = 90
	p.Config.MinCompletion = 100
	if forecast(p).Status != "impossible_threshold" {
		t.Fatal("completion")
	}
	for _, bad := range []func(*PlanRequest){
		func(p *PlanRequest) { p.Daily = 0 }, func(p *PlanRequest) { p.Config.Window = 10081 }, func(p *PlanRequest) { p.Misses = -1 }, func(p *PlanRequest) { p.Completion = 101 }, func(p *PlanRequest) { p.History = "bad" }, func(p *PlanRequest) { v := int64(-1); p.ControlCost = &v },
	} {
		b := testPlan()
		bad(&b)
		if b.Valid() {
			t.Fatal(b)
		}
	}
}
func TestPlanRounding(t *testing.T) {
	p := testPlan()
	p.Daily = 10
	unit := int64(12000)
	p.CandidateCost = &unit
	if v := forecast(p); v.Assignments != 0 || *v.CandidateSpend != 6000 {
		t.Fatal(v)
	}
	for _, daily := range []int{1500, 45000, 98000, 910000, 10000000} {
		for _, completion := range []int{82, 85, 90, 99, 100} {
			p := testPlan()
			p.Daily, p.Completion = daily, completion
			v := forecast(p)
			if v.MinimumMinutes == nil || *v.MinimumMinutes > 10080 {
				continue
			}
			p.Config.Window = *v.MinimumMinutes
			if forecast(p).Status != "in_reach" {
				t.Fatal("unusable enrollment estimate", daily, completion, p.Config.Window)
			}
		}
	}
}

func TestPlanSimulation(t *testing.T) {
	p := testPlan()
	history := exampleTasks(time.Now(), 100, 100)
	run := func() *Simulation {
		v, err := simulate(t.Context(), p, 5000, history)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a, b := run(), run()
	if a == nil || *a != *b || a.Clear < 90 || a.Trials != 100 {
		t.Fatal(a, b)
	}
	for i := range history {
		history[i].Cost = 1000
	}
	if v := run(); v.Clear != 0 {
		t.Fatal("no savings", v)
	}
	history[0].Uncertain = true
	if run() != nil {
		t.Fatal("uncertain")
	}
	history[0].Uncertain = false
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := simulate(ctx, p, 5000, history); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	history = history[:99]
	if run() != nil {
		t.Fatal("short history")
	}
}
