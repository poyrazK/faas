package main_test

import (
	"strings"
	"testing"
)

func TestFlagsRolloutSetStages(t *testing.T) {
	api := &fakeFlagsAPI{}
	if code, _ := runFlagsCLI(t, api, "create", "new-export"); code != 0 {
		t.Fatal("create")
	}
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  string
		check    func(t *testing.T)
	}{
		{name: "plan flag without stages", args: []string{"percent", "new-export", "5", "--every", "1h"}, wantCode: 1},
		{name: "max-decrease without metric", args: []string{"percent", "new-export", "5", "--stages", "5,100", "--max-decrease", "2"}, wantCode: 1},
		{name: "percent not a stage", args: []string{"percent", "new-export", "10", "--stages", "5,25,100"}, wantCode: 1},
		{name: "staged auto plan with metric", args: []string{"percent", "new-export", "5", "--stages", "5,25,50", "--every", "2h", "--metric", "checkout", "--max-decrease", "2", "--max-error-rate", "0.5", "--max-p95", "1500ms"},
			wantOut: "5%→25%→50%→100%", check: func(t *testing.T) {
				r := api.flag(t, "new-export").Rules[0]
				p := r.Progression
				if p == nil || !p.AutoAdvance || p.WindowSeconds != 7200 || p.MaximumHTTP5xxRateBasisPoints != 50 || p.MaximumP95LatencyMS != 1500 ||
					p.Metric == nil || p.Metric.Event != "checkout" || p.Metric.MaxDecrease != 0.02 || *r.Rollout != 500 {
					t.Fatalf("rule = %+v, progression = %+v", r, p)
				}
			}},
		{name: "plain percent refused while staged", args: []string{"percent", "new-export", "50"}, wantCode: 1},
		{name: "stages none keeps percent", args: []string{"percent", "new-export", "30", "--stages", "none"}, wantOut: "30%", check: func(t *testing.T) {
			r := api.flag(t, "new-export").Rules[0]
			if r.Progression != nil || *r.Rollout != 3000 {
				t.Fatalf("rule = %+v", r)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out := runFlagsCLI(t, api, tt.args...)
			if code != tt.wantCode || !strings.Contains(out, tt.wantOut) {
				t.Fatalf("code %d out %q", code, out)
			}
			if tt.check != nil {
				tt.check(t)
			}
		})
	}
}
