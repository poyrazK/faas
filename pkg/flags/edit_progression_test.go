package flags

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func progressionConfig(variant bool) Config {
	f := Flag{Key: "export", Enabled: true, Default: false, Seed: "s", Rules: []Rule{}}
	if variant {
		f.Type = TypeVariant
		f.Default = "a"
		f.Variants = []FlagVariant{{Key: "a", Weight: 5000}, {Key: "b", Weight: 5000}}
	}
	return Config{Flags: []Flag{f}}
}

func TestEditProgression(t *testing.T) {
	metric := &RolloutMetric{Event: "checkout", MaxDecrease: 0.02}
	tests := []struct {
		name    string
		variant bool
		bp      int
		plan    RolloutPlan
		wantErr string
		check   func(t *testing.T, p *ProgressiveRollout, summary string)
	}{
		{name: "manual plan with defaults", bp: 500, plan: RolloutPlan{Stages: []int{500, 2500, 5000, 10000}},
			check: func(t *testing.T, p *ProgressiveRollout, summary string) {
				if p.AutoAdvance || p.CurrentStage != 0 || p.WindowSeconds != api.FlagsDefaultProgressiveWindowSeconds ||
					p.MinimumUsedRequests != api.FlagsDefaultProgressiveMinimumRequests || p.MaximumHTTP5xxRateBasisPoints != api.FlagsDefaultProgressiveHTTP5xxBP ||
					p.MaximumP95LatencyMS != api.FlagsDefaultProgressiveP95LatencyMS {
					t.Fatalf("plan = %+v", p)
				}
				if !strings.Contains(summary, "5%→25%→50%→100%") || !strings.Contains(summary, "flag promote") {
					t.Fatalf("summary = %q", summary)
				}
			}},
		{name: "auto with metric, 100 appended", bp: 2500, plan: RolloutPlan{Stages: []int{500, 2500}, Every: 2 * time.Hour, Metric: metric, MinRequests: 50, MaxP95LatencyMS: 900},
			check: func(t *testing.T, p *ProgressiveRollout, summary string) {
				if !p.AutoAdvance || p.WindowSeconds != 7200 || p.CurrentStage != 1 || len(p.Stages) != 3 || p.Stages[2] != 10000 ||
					p.MinimumUsedRequests != 50 || p.MaximumP95LatencyMS != 900 || p.Metric != metric {
					t.Fatalf("plan = %+v", p)
				}
				if !strings.Contains(summary, "every 2h0m0s") || !strings.Contains(summary, "checkout may drop at most 2 points") {
					t.Fatalf("summary = %q", summary)
				}
			}},
		{name: "explicit zero error rate", bp: 500, plan: func() RolloutPlan {
			p := RolloutPlan{Stages: []int{500, 10000}}
			p.SetMaxHTTP5xxBP(0)
			return p
		}(), check: func(t *testing.T, p *ProgressiveRollout, _ string) {
			if p.MaximumHTTP5xxRateBasisPoints != 0 {
				t.Fatalf("5xx = %d", p.MaximumHTTP5xxRateBasisPoints)
			}
		}},
		{name: "percent not a stage", bp: 1000, plan: RolloutPlan{Stages: []int{500, 10000}}, wantErr: "not one of the stages"},
		{name: "stages not increasing", bp: 500, plan: RolloutPlan{Stages: []int{500, 500, 10000}}, wantErr: "must increase"},
		{name: "one stage", bp: 10000, plan: RolloutPlan{Stages: []int{10000}}, wantErr: "2 to 8"},
		{name: "window too short", bp: 500, plan: RolloutPlan{Stages: []int{500, 10000}, Every: time.Second}, wantErr: "--every"},
		{name: "variant flag", variant: true, bp: 500, plan: RolloutPlan{Stages: []int{500, 10000}}, wantErr: "boolean flags"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := progressionConfig(tt.variant)
			summary, err := EditProgression("export", tt.bp, tt.plan)(&cfg)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := Validate(cfg); err != nil {
				t.Fatalf("edited config does not validate: %v", err)
			}
			rule := cfg.Flags[0].Rules[0]
			if *rule.Rollout != tt.bp || rule.Value != true {
				t.Fatalf("rule = %+v", rule)
			}
			tt.check(t, rule.Progression, summary)
		})
	}
}

func TestEditClearProgressionKeepsPercent(t *testing.T) {
	cfg := progressionConfig(false)
	if _, err := EditProgression("export", 2500, RolloutPlan{Stages: []int{500, 2500, 10000}})(&cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := EditPercent("export", 5000)(&cfg); err == nil {
		t.Fatal("EditPercent changed a staged rollout")
	}
	summary, err := EditClearProgression("export")(&cfg)
	if err != nil || !strings.Contains(summary, "25%") {
		t.Fatalf("summary = %q, err = %v", summary, err)
	}
	if _, err := EditPercent("export", 5000)(&cfg); err != nil {
		t.Fatal(err)
	}
	if r := cfg.Flags[0].Rules[0]; r.Progression != nil || *r.Rollout != 5000 {
		t.Fatalf("rule = %+v", r)
	}
}

func TestParseStages(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want []int
		err  bool
	}{
		{in: "5,25,50,100", want: []int{500, 2500, 5000, 10000}},
		{in: "0.5, 2.5%", want: []int{50, 250}},
		{in: "5,x", err: true},
	} {
		got, err := ParseStages(tt.in)
		if (err != nil) != tt.err || !slices.Equal(got, tt.want) {
			t.Fatalf("ParseStages(%q) = %v, %v", tt.in, got, err)
		}
	}
}
