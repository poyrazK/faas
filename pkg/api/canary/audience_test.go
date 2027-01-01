package canary

import (
	"testing"
	"time"
)

// adr: 20261224150000 — the customer stage goes in front of the chosen
// ladder, which keeps its own pacing.
func TestWithAudienceKeepsTheLadderBehindTheCustomerStage(t *testing.T) {
	adaptive, _ := LookupPreset("adaptive")
	audience := Audience{Customers: []string{"t1"}, Plans: []string{"pro"}}
	stages := WithAudience(adaptive, audience, time.Hour)
	got, err := LookupCustomPreset(stages)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Stages) != len(adaptive.Stages)+1 {
		t.Fatalf("stages = %d, want the customer stage plus %d", len(got.Stages), len(adaptive.Stages))
	}
	first := got.Stages[0]
	if first.Percent != 0 || first.Duration != time.Hour || first.Audience == nil || first.Audience.Plans[0] != "pro" {
		t.Fatalf("customer stage = %+v", first)
	}
	for i, want := range adaptive.Stages {
		stage := got.Stages[i+1]
		if stage.Percent != want.Percent || stage.Duration != want.Duration || stage.MinDuration != want.MinDuration || stage.Audience != nil {
			t.Fatalf("stage %d = %+v, want %+v", i+1, stage, want)
		}
	}
	if !ReservedStage(stages) || ReservedStage([]CustomStage{{Percent: 100, Duration: "0s"}}) {
		t.Fatal("ReservedStage must see the fields only apid writes, and no others")
	}
}

func TestCustomLadderRefusesAMisplacedAudience(t *testing.T) {
	who := &Audience{Plans: []string{"pro"}}
	for name, stages := range map[string][]CustomStage{
		"later stage":   {{Percent: 1, Duration: "1m"}, {Percent: 50, Duration: "1m", Audience: who}, {Percent: 100, Duration: "0s"}},
		"with a share":  {{Percent: 5, Duration: "1m", Audience: who}, {Percent: 100, Duration: "0s"}},
		"empty":         {{Percent: 0, Duration: "1m", Audience: &Audience{}}, {Percent: 100, Duration: "0s"}},
		"min over time": {{Percent: 1, Duration: "1m", MinDuration: "2m"}, {Percent: 100, Duration: "0s"}},
	} {
		if _, err := LookupCustomPreset(stages); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
