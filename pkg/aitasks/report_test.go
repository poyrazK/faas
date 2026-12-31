package aitasks

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func sampleStudy() Study {
	return Study{Config: Config{TaskType: "support", Control: uuid.NewString(), Candidate: uuid.NewString(), MinQuality: 85, MinCompletion: 75, MaxP95MS: 2000, DeadlineMinutes: 10}, RoutesCurrent: true}
}

func exampleTasks(now time.Time, successA, successB int) []Task {
	var out []Task
	for i := 0; i < 100; i++ {
		end := now.Add(-time.Duration(i) * time.Second)
		a := Task{Started: end.Add(-time.Second), Reported: &end, Completed: i < successA, Quality: true, Calls: 2, Attempts: 3, FailedCalls: 1, Cost: 12000, Model: "primary", Deployment: "prod", Prompt: "help@1"}
		b := a
		b.Candidate, b.Completed, b.Cost, b.Model = true, i < successB, 10000, "candidate"
		out = append(out, a, b)
	}
	return out
}

func TestTaskEconomics(t *testing.T) {
	now := time.Now()
	st := sampleStudy()
	r := Analyze(st, exampleTasks(now, 80, 50), now)
	if r.Control.Spend != 1200000 || r.Candidate.Spend != 1000000 || *r.Control.PerCompletion != 15000 || *r.Candidate.PerCompletion != 20000 ||
		r.Control.Completion != 80 || r.Candidate.Completion != 50 || r.Control.Coverage != 100 || r.Control.Attempts != 300 || r.Control.FailedCalls != 100 ||
		*r.Control.P95 != 1000 || len(r.Groups) != 6 || r.Recommendation.Action != "keep_control" || *r.Recommendation.Savings != -5000 {
		t.Fatalf("incorrect cost per resolution %+v", r)
	}
	tasks := exampleTasks(now, 90, 95)
	r = Analyze(st, tasks, now)
	if r.Recommendation.Action != "suggest_candidate" || *r.Recommendation.Low <= 0 || *r.Recommendation.High <= *r.Recommendation.Low {
		t.Fatalf("savings %+v", r.Recommendation)
	}
	for _, tc := range []struct {
		reason string
		change func([]Task)
	}{
		{"pending_tasks", func(v []Task) { v[0].Reported = nil }},
		{"low_coverage", func(v []Task) {
			for i := 0; i < 12; i += 2 {
				v[i].Reported = nil
				v[i].Started = now.Add(-time.Hour)
			}
		}},
		{"quality_threshold", func(v []Task) {
			for i := 1; i < 50; i += 2 {
				v[i].Quality = false
			}
		}},
		{"completion_threshold", func(v []Task) {
			for i := 1; i < 70; i += 2 {
				v[i].Completed = false
			}
		}},
		{"latency_threshold", func(v []Task) {
			for i := 1; i < 40; i += 2 {
				v[i].Started = v[i].Started.Add(-time.Minute)
			}
		}},
		{"incomplete_spend", func(v []Task) { v[0].Uncertain = true }},
		{"route_mismatch", func(v []Task) { v[0].OffRoute = true }},
		{"unbalanced_traffic", func(v []Task) {
			for i := 1; i < len(v); i += 2 {
				v[i].Started = v[i].Started.Add(-time.Hour)
			}
		}},
		{"savings_not_established", func(v []Task) { v[1].Cost = 250000 }},
	} {
		v := slices.Clone(tasks)
		tc.change(v)
		d := Analyze(st, v, now).Recommendation
		if d.Action != "keep_control" || !slices.Contains(d.Reasons, tc.reason) {
			t.Errorf("want %s, got %+v", tc.reason, d)
		}
	}
}

// A task whose calls were all refused cost nothing, unless the app completed
// it without them: then something the gateway did not see did the work.
func TestRefusedTasks(t *testing.T) {
	now := time.Now()
	for _, completed := range []bool{false, true} {
		tasks := exampleTasks(now, 90, 95)
		tasks[0].Calls, tasks[0].Attempts, tasks[0].Cost, tasks[0].Refused, tasks[0].Completed = 0, 0, 0, true, completed
		r := Analyze(sampleStudy(), tasks, now)
		if blocked := slices.Contains(r.Recommendation.Reasons, "incomplete_spend"); blocked != completed || (r.Control.Unobserved == 1) != completed {
			t.Errorf("completed %v: %+v, %d without calls", completed, r.Recommendation, r.Control.Unobserved)
		}
	}
}

func TestTaskIncomplete(t *testing.T) {
	now := time.Now()
	r := Analyze(sampleStudy(), []Task{{Started: now, Cost: 7}, {Started: now.Add(-time.Hour), Cost: 2}}, now)
	if r.Control.Missing != 1 || r.Control.Pending != 1 || r.Control.Spend != 9 || r.Control.PerCompletion != nil || r.Control.P95 != nil || r.Recommendation.Savings != nil || r.Recommendation.Action != "keep_control" {
		t.Fatalf("missing evidence %+v", r)
	}
}
