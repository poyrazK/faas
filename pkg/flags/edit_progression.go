package flags

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RolloutPlan is a staged everyone-percent rollout as the CLI states it
// (`gregale flag rollout set KEY PCT --stages ...`). Zero thresholds take the
// api.FlagsDefaultProgressive* defaults.
type RolloutPlan struct {
	// Stages are basis points; a plan that stops short of 100% gets 10000
	// appended.
	Stages []int
	// Every is the observation window before a stage advances on its own.
	// Zero keeps the plan manual: `gregale flag promote` advances it.
	Every           time.Duration
	MinRequests     int64
	MaxHTTP5xxBP    int
	MaxP95LatencyMS int
	Metric          *RolloutMetric
	maxHTTP5xxSet   bool
}

// SetMaxHTTP5xxBP sets the 5xx threshold, including an explicit 0.
func (p *RolloutPlan) SetMaxHTTP5xxBP(bp int) {
	p.MaxHTTP5xxBP = bp
	p.maxHTTP5xxSet = true
}

// ParseStages accepts "5,25,50,100" (percent, two decimals at most) and
// returns basis points.
func ParseStages(raw string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(raw, ",") {
		bp, err := ParsePercent(part)
		if err != nil {
			return nil, err
		}
		out = append(out, bp)
	}
	return out, nil
}

// EditProgression replaces the everyone-percent rule of a boolean flag with
// a staged rollout serving true to bp now. bp must be one of the stages.
func EditProgression(key string, bp int, plan RolloutPlan) Edit {
	return func(cfg *Config) (string, error) {
		f, err := FindFlag(cfg, key)
		if err != nil {
			return "", err
		}
		if IsVariant(f) {
			return "", fmt.Errorf("staged rollouts are for boolean flags; run an experiment to compare variants")
		}
		stages := slices.Clone(plan.Stages)
		if len(stages) > 0 && stages[len(stages)-1] < 10000 {
			stages = append(stages, 10000)
		}
		if len(stages) < 2 || len(stages) > api.FlagsMaxProgressiveStages {
			return "", fmt.Errorf("--stages takes 2 to %d increasing percentages", api.FlagsMaxProgressiveStages)
		}
		for i, s := range stages {
			if s < 1 || i > 0 && s <= stages[i-1] {
				return "", fmt.Errorf("--stages must increase from above 0 to 100")
			}
		}
		current := slices.Index(stages, bp)
		if current < 0 {
			return "", fmt.Errorf("%s%% is not one of the stages %s", FormatBasisPoints(bp), stagesText(stages))
		}
		p := &ProgressiveRollout{
			Stages: stages, CurrentStage: current, AutoAdvance: plan.Every > 0,
			MinimumUsedRequests:           orDefault(plan.MinRequests, api.FlagsDefaultProgressiveMinimumRequests),
			MaximumHTTP5xxRateBasisPoints: api.FlagsDefaultProgressiveHTTP5xxBP,
			MaximumP95LatencyMS:           int(orDefault(int64(plan.MaxP95LatencyMS), api.FlagsDefaultProgressiveP95LatencyMS)),
			WindowSeconds:                 api.FlagsDefaultProgressiveWindowSeconds,
			Metric:                        plan.Metric,
		}
		if plan.maxHTTP5xxSet || plan.MaxHTTP5xxBP > 0 {
			p.MaximumHTTP5xxRateBasisPoints = plan.MaxHTTP5xxBP
		}
		if plan.Every > 0 {
			p.WindowSeconds = int(plan.Every / time.Second)
			if p.WindowSeconds < api.FlagsMinProgressiveWindowSeconds || p.WindowSeconds > api.FlagsMaxProgressiveWindowSeconds {
				return "", fmt.Errorf("--every must be from %s to %s", time.Duration(api.FlagsMinProgressiveWindowSeconds)*time.Second, time.Duration(api.FlagsMaxProgressiveWindowSeconds)*time.Second)
			}
		}
		rollout := bp
		rule := Rule{ID: EveryonePercentRule, Rollout: &rollout, Value: true, Progression: p}
		if at := slices.IndexFunc(f.Rules, func(r Rule) bool { return r.ID == EveryonePercentRule }); at >= 0 {
			f.Rules = slices.Delete(f.Rules, at, at+1)
		}
		f.Rules = append(f.Rules, rule)
		return progressionSummary(key, bp, p), nil
	}
}

// EditClearProgression drops the everyone-percent rule's stage plan and
// keeps serving its current percentage.
func EditClearProgression(key string) Edit {
	return func(cfg *Config) (string, error) {
		f, err := FindFlag(cfg, key)
		if err != nil {
			return "", err
		}
		at := slices.IndexFunc(f.Rules, func(r Rule) bool { return r.ID == EveryonePercentRule })
		if at < 0 || f.Rules[at].Progression == nil {
			return fmt.Sprintf("%s has no staged rollout", key), nil
		}
		f.Rules[at].Progression = nil
		bp := 10000
		if f.Rules[at].Rollout != nil {
			bp = *f.Rules[at].Rollout
		}
		return fmt.Sprintf("%s keeps serving true to %s%% of customers; its stage plan is removed", key, FormatBasisPoints(bp)), nil
	}
}

func progressionSummary(key string, bp int, p *ProgressiveRollout) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s now serves true to %s%% of customers; stages %s", key, FormatBasisPoints(bp), stagesText(p.Stages))
	if p.AutoAdvance {
		fmt.Fprintf(&b, ", advancing every %s while healthy", time.Duration(p.WindowSeconds)*time.Second)
	} else {
		b.WriteString(", advanced by `gregale flag promote`")
	}
	if m := p.Metric; m != nil {
		maxDecrease, minUnits := m.Limits()
		fmt.Fprintf(&b, "; %s may drop at most %.4g points (%d customers per group first)", m.Event, maxDecrease*100, minUnits)
	}
	return b.String()
}

func stagesText(stages []int) string {
	parts := make([]string, len(stages))
	for i, s := range stages {
		parts[i] = FormatBasisPoints(s) + "%"
	}
	return strings.Join(parts, "→")
}

func orDefault(v, def int64) int64 {
	if v > 0 {
		return v
	}
	return def
}
