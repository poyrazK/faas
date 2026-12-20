package aitasks

import (
	"testing"
	"time"
)

// Same spend, pass count and call-level fallback rate. Only the assignment
// of the twenty fallback calls to tickets changes.
func TestFallbackDistribution(t *testing.T) {
	for _, spread := range []bool{false, true} {
		var r FallbackReview
		now := time.Now()
		for ticket := 0; ticket < 100; ticket++ {
			falls := 0
			for round := 0; round < 5; round++ {
				offset := 0
				if spread {
					offset = round
				}
				if ticket%25 == offset {
					falls++
				}
			}
			r.addTask(Task{Candidate: true, Reported: &now, Completed: true, Quality: ticket < 95, Calls: int64(5 + falls), Cost: int64(30000 + 40000*falls)}, 5, falls, 0)
		}
		r.addTarget(Served{Arm: "candidate", Position: 1, Spend: 3000000}, 0, 0)
		r.addTarget(Served{Arm: "candidate", Position: 2, Spend: 800000}, 0, 0)
		got := r.Candidate
		affected := 4
		if spread {
			affected = 20
		}
		if got.Calls != 500 || got.FallbackCalls != 20 || got.Primary.Tasks+got.Fallback.Tasks != 100 ||
			got.Fallback.Tasks != affected || got.Primary.Passed != 95-affected || got.Fallback.Passed != affected ||
			got.Incomplete != 0 || got.Primary.Spend+got.Fallback.Spend != 3800000 || got.BackupSpend != 800000 ||
			got.Fallback.Spend != 800000+int64(affected)*30000 || r.Control != (FallbackArm{}) {
			t.Fatal(got)
		}
	}
}

func TestFallbackEvidence(t *testing.T) {
	now := time.Now()
	var r FallbackReview
	r.addTask(Task{Calls: 2, Cost: 42, Reported: &now, Completed: true, Quality: true}, 2, 0, 0)
	r.addTask(Task{Calls: 1, Cost: 3}, 1, 0, 0)
	r.addTask(Task{Calls: 3, Cost: 7, Reported: &now, Completed: true}, 1, 1, 0)
	r.addTask(Task{Calls: 1, Cost: 8, Uncertain: true}, 2, 1, 1)
	r.addTask(Task{Reported: &now, Completed: true, Quality: true}, 0, 0, 0)
	r.addTask(Task{Calls: 1, Uncertain: true, Cost: 5}, 2, 0, 0)
	r.addTask(Task{Calls: 1, Cost: 4, Reported: &now}, 1, 0, 1)
	a := r.Control
	if a.Primary != (FallbackGroup{Tasks: 2, Passed: 1, Unreported: 1, Spend: 45}) ||
		a.Fallback != (FallbackGroup{Tasks: 2, Unreported: 1, Spend: 15}) ||
		a.Unverified != (FallbackGroup{Tasks: 3, Passed: 1, Unreported: 1, Spend: 9}) ||
		a.Incomplete != 4 || a.Calls != 9 || a.FallbackCalls != 2 {
		t.Fatal(a)
	}
}
