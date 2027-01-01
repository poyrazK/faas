package aitasks

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestRolloutSampling(t *testing.T) {
	counts := map[string]int{}
	for i := 0; i < 100000; i++ {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		a := armFor("scope", id)
		if a != armFor("scope", id) {
			t.Fatal("rerolled task")
		}
		counts[a]++
	}
	if counts["normal"] < 89000 || counts["normal"] > 91000 || counts["candidate"] < 4600 || counts["candidate"] > 5400 || counts["control"] < 4600 || counts["control"] > 5400 {
		t.Fatal(counts)
	}
	t.Log(counts)
}
func TestRolloutEvidence(t *testing.T) {
	now := time.Now()
	good := Review{Report: Analyze(sampleStudy(), exampleTasks(now, 90, 95), now), Rollout: Rollout{State: "running", Close: now}, Matures: now}
	if good.Report.Recommendation.Action != "suggest_candidate" {
		t.Fatal(good)
	}
	for _, f := range []func(*Review){
		func(v *Review) { v.Rollout.Close = now.Add(time.Hour) },
		func(v *Review) { v.Matures = now.Add(time.Hour) },
		func(v *Review) { v.OpenCalls++ },
		func(v *Review) { v.Rollout.State = "stopped"; v.Rollout.Reason = "operational_regression" },
	} {
		v := good
		f(&v)
		v.guard(now)
		if v.Report.Recommendation.Action != "keep_control" || len(v.Report.Recommendation.Reasons) != 1 {
			t.Fatal(v)
		}
	}
}

// adr: 20261223121730 amendment 3 — each arm may leave out up to 2% of its
// tasks for a gateway that died; one more in either arm blocks the promotion.
func TestRolloutLeavesOutLostTasks(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		control, candidate int // lost tasks of the 100 in each arm
		uncertain          bool
		compared           int
		suggested          bool
	}{
		"none":                            {0, 0, false, 200, true},
		"at the cap in both arms":         {2, 2, false, 196, true},
		"one arm only":                    {0, 2, false, 198, true},
		"over the cap in one arm":         {3, 0, false, 200, false},
		"over the cap in the other":       {1, 3, false, 200, false},
		"another task's spend is unknown": {1, 1, true, 198, false},
	} {
		t.Run(name, func(t *testing.T) {
			tasks := exampleTasks(now, 90, 95)
			for i := range tc.control {
				tasks[2*i].Uncertain, tasks[2*i].Lost = true, true
			}
			for i := range tc.candidate {
				tasks[2*i+1].Uncertain, tasks[2*i+1].Lost = true, true
			}
			if tc.uncertain {
				tasks[50].Uncertain = true
			}
			var v Review
			kept := v.leaveOutLost(tasks)
			d := Analyze(sampleStudy(), kept, now).Recommendation
			if len(kept) != tc.compared || v.LostControl != tc.control || v.LostCandidate != tc.candidate {
				t.Errorf("compared %d, lost %d and %d", len(kept), v.LostControl, v.LostCandidate)
			}
			if suggested := d.Action == "suggest_candidate"; suggested != tc.suggested || slices.Contains(d.Reasons, "incomplete_spend") == tc.suggested {
				t.Errorf("recommendation %+v", d)
			}
		})
	}
	// Leaving tasks out must not go below the sample a promotion needs.
	var v Review
	small := exampleTasks(now, 90, 95)[:2*MinSample]
	small[0].Uncertain, small[0].Lost = true, true
	if d := Analyze(sampleStudy(), v.leaveOutLost(small), now).Recommendation; !slices.Contains(d.Reasons, "insufficient_sample") {
		t.Errorf("a short sample: %+v", d)
	}
}
