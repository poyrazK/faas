package aitasks

import (
	"fmt"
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
